// Package store persists sources, profiles and subscription tokens in SQLite.
//
// Entities are stored as JSON documents keyed by (kind, id); the schema stays
// trivial while the models evolve.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/cusconf/cusconf/internal/capability"
	"github.com/cusconf/cusconf/internal/node"
	"github.com/cusconf/cusconf/internal/profile"
)

var ErrNotFound = errors.New("not found")

type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS docs (
  kind TEXT NOT NULL, id TEXT NOT NULL, data TEXT NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY (kind, id)
);
CREATE TABLE IF NOT EXISTS node_cache (
  source_id TEXT PRIMARY KEY, nodes TEXT NOT NULL, fetched_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS access_log (
  id INTEGER PRIMARY KEY AUTOINCREMENT, token TEXT NOT NULL, at INTEGER NOT NULL,
  ip TEXT, user_agent TEXT, status INTEGER
);
CREATE INDEX IF NOT EXISTS access_log_token ON access_log(token, at);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS node_tests (key TEXT PRIMARY KEY, data TEXT NOT NULL, tested_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS rule_cache (
  id TEXT PRIMARY KEY, url TEXT NOT NULL, behavior TEXT NOT NULL,
  body BLOB, fetched_at INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '', used_at INTEGER NOT NULL DEFAULT 0
);
`

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	st := &Store{db: db}
	if err := st.addVIFLockdown(); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := st.includeAIAppChildren(); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := st.liftIncludeChildren(); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return st, nil
}

// addVIFLockdown adds Surge 6.13's vif-lockdown to the Surge Mac extra text of the
// profiles that existed before it became a default. It runs once, so a profile that
// later removes the line keeps it removed. Profiles that already set vif-lockdown or
// use compatibility-mode (VIF Lockdown cannot be used with mode 5) are left alone.
func (s *Store) addVIFLockdown() error {
	const key = "migration:surge-vif-lockdown"
	if done, err := s.Setting(key); err != nil || done != "" {
		return err
	}
	ps, err := s.ListProfiles()
	if err != nil {
		return err
	}
	for i := range ps {
		p := &ps[i]
		mac := p.General.Extra["surge-mac"]
		if strings.Contains(mac, "vif-lockdown") || strings.Contains(mac, "compatibility-mode") ||
			strings.Contains(p.General.Extra["surge"], "vif-lockdown") || strings.Contains(p.General.Extra["surge"], "compatibility-mode") {
			continue
		}
		if p.General.Extra == nil {
			p.General.Extra = map[string]string{}
		}
		// Prepended: the text starts in [General], and may go on with other sections.
		p.General.Extra["surge-mac"] = strings.TrimRight(profile.DefaultSurgeMacExtra+mac, "\n") + "\n"
		if err := s.PutProfile(p); err != nil {
			return err
		}
	}
	return s.SetSetting(key, "1")
}

func (s *Store) Close() error { return s.db.Close() }

func NewID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// NewToken returns a long random subscription token.
func NewToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// includeAIAppChildren turns on include-children (Surge Mac 6.13) for the default
// desktop AI app rules of the profiles that existed before it became a default. It
// runs once, so a rule unticked later stays unticked.
func (s *Store) includeAIAppChildren() error {
	const key = "migration:process-include-children"
	if done, err := s.Setting(key); err != nil || done != "" {
		return err
	}
	apps := []string{"/Applications/Claude.app/", "/Applications/ChatGPT.app", "/Applications/Gemini.app"}
	ps, err := s.ListProfiles()
	if err != nil {
		return err
	}
	for i := range ps {
		changed := false
		for j := range ps[i].Rules {
			r := &ps[i].Rules[j]
			if r.Type == "PROCESS-NAME" && !r.IncludeChildren && slices.Contains(apps, r.Value) {
				r.IncludeChildren, changed = true, true
			}
		}
		if changed {
			if err := s.PutProfile(&ps[i]); err != nil {
				return err
			}
		}
	}
	return s.SetSetting(key, "1")
}

// liftIncludeChildren moves include-children typed into PROCESS-NAME rule values
// to the rule's flag, as saving a profile now does.
func (s *Store) liftIncludeChildren() error {
	ps, err := s.ListProfiles()
	if err != nil {
		return err
	}
	for i := range ps {
		if ps[i].LiftIncludeChildren() {
			if err := s.PutProfile(&ps[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

// --- generic docs ---

func put[T any](s *Store, kind, id string, v T) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO docs(kind,id,data,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(kind,id) DO UPDATE SET data=excluded.data, updated_at=excluded.updated_at`,
		kind, id, string(b), time.Now().Unix())
	return err
}

func get[T any](s *Store, kind, id string) (*T, error) {
	var data string
	err := s.db.QueryRow(`SELECT data FROM docs WHERE kind=? AND id=?`, kind, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var v T
	return &v, json.Unmarshal([]byte(data), &v)
}

func list[T any](s *Store, kind string) ([]T, error) {
	rows, err := s.db.Query(`SELECT data FROM docs WHERE kind=? ORDER BY rowid`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var v T
		if err := json.Unmarshal([]byte(data), &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func del(s *Store, kind, id string) error {
	res, err := s.db.Exec(`DELETE FROM docs WHERE kind=? AND id=?`, kind, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- sources ---

type SubInfo struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
	Total    int64 `json:"total"`
	Expire   int64 `json:"expire"`
}

type Source struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"` // url | manual
	URL       string `json:"url,omitempty"`
	UserAgent string `json:"userAgent,omitempty"`
	Content   string `json:"content,omitempty"` // manual nodes (any supported format)
	// RefreshInterval in seconds; 0 disables scheduled refresh.
	RefreshInterval int  `json:"refreshInterval"`
	Enabled         bool `json:"enabled"`
	// SelfHosted marks the source's nodes as your own servers: they are kept out of
	// region-based groups and can be grouped on their own.
	SelfHosted bool `json:"selfHosted"`

	// Status, maintained by the fetcher.
	FetchedAt int64    `json:"fetchedAt,omitempty"`
	LastError string   `json:"lastError,omitempty"`
	NodeCount int      `json:"nodeCount"`
	Format    string   `json:"format,omitempty"`
	Info      *SubInfo `json:"info,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	// SyncedAt is when another cusconf last pushed this source's nodes (see tester/sync.go).
	SyncedAt int64 `json:"syncedAt,omitempty"`
}

func (s *Store) PutSource(v *Source) error            { return put(s, "source", v.ID, v) }
func (s *Store) GetSource(id string) (*Source, error) { return get[Source](s, "source", id) }
func (s *Store) ListSources() ([]Source, error)       { return list[Source](s, "source") }
func (s *Store) DeleteSource(id string) error {
	s.db.Exec(`DELETE FROM node_cache WHERE source_id=?`, id)
	return del(s, "source", id)
}

func (s *Store) PutNodes(sourceID string, nodes []*node.Node) error {
	b, err := json.Marshal(nodes)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO node_cache(source_id,nodes,fetched_at) VALUES(?,?,?)
		ON CONFLICT(source_id) DO UPDATE SET nodes=excluded.nodes, fetched_at=excluded.fetched_at`,
		sourceID, string(b), time.Now().Unix())
	return err
}

func (s *Store) GetNodes(sourceID string) ([]*node.Node, error) {
	var data string
	err := s.db.QueryRow(`SELECT nodes FROM node_cache WHERE source_id=?`, sourceID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var nodes []*node.Node
	return nodes, json.Unmarshal([]byte(data), &nodes)
}

// AllNodes returns cached nodes of all enabled sources, in source order.
func (s *Store) AllNodes() ([]*node.Node, error) {
	srcs, err := s.ListSources()
	if err != nil {
		return nil, err
	}
	var out []*node.Node
	for _, src := range srcs {
		if !src.Enabled {
			continue
		}
		ns, err := s.GetNodes(src.ID)
		if err != nil {
			return nil, err
		}
		for _, n := range ns {
			n.Source = src.ID
			n.SelfHosted = src.SelfHosted
		}
		out = append(out, ns...)
	}
	return out, nil
}

// --- profiles ---

func (s *Store) PutProfile(v *profile.Profile) error { return put(s, "profile", v.ID, v) }
func (s *Store) GetProfile(id string) (*profile.Profile, error) {
	return get[profile.Profile](s, "profile", id)
}
func (s *Store) ListProfiles() ([]profile.Profile, error) { return list[profile.Profile](s, "profile") }
func (s *Store) DeleteProfile(id string) error            { return del(s, "profile", id) }

// --- tokens ---

type Token struct {
	Token     string            `json:"token"`
	Name      string            `json:"name"`
	ProfileID string            `json:"profileId"`
	Target    capability.Target `json:"target"`
	ExpiresAt int64             `json:"expiresAt,omitempty"` // unix seconds; 0 = never
	MaxUses   int               `json:"maxUses,omitempty"`   // 0 = unlimited
	Revoked   bool              `json:"revoked"`
	CreatedAt int64             `json:"createdAt"`
	Short     string            `json:"short,omitempty"` // short link code: /s/{short}

	Uses       int    `json:"uses"`
	LastUsedAt int64  `json:"lastUsedAt,omitempty"`
	LastIP     string `json:"lastIp,omitempty"`
	LastUA     string `json:"lastUa,omitempty"`
}

// Usable reports whether the token may serve a config now.
func (t *Token) Usable(now time.Time) error {
	switch {
	case t.Revoked:
		return errors.New("revoked")
	case t.ExpiresAt > 0 && now.Unix() > t.ExpiresAt:
		return errors.New("expired")
	case t.MaxUses > 0 && t.Uses >= t.MaxUses:
		return errors.New("usage limit reached")
	}
	return nil
}

func (s *Store) PutToken(v *Token) error            { return put(s, "token", v.Token, v) }
func (s *Store) GetToken(id string) (*Token, error) { return get[Token](s, "token", id) }
func (s *Store) ListTokens() ([]Token, error)       { return list[Token](s, "token") }
func (s *Store) DeleteToken(id string) error        { return del(s, "token", id) }

// TokenByShort finds the token with a short link code.
func (s *Store) TokenByShort(code string) (*Token, error) {
	ts, err := s.ListTokens()
	if err != nil {
		return nil, err
	}
	for i := range ts {
		if ts[i].Short != "" && ts[i].Short == code {
			return &ts[i], nil
		}
	}
	return nil, ErrNotFound
}

const shortAlphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// NewShortCode returns a random short link code (no look-alike characters).
func NewShortCode(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	for i := range b {
		b[i] = shortAlphabet[int(b[i])%len(shortAlphabet)]
	}
	return string(b)
}

type Access struct {
	At        int64  `json:"at"`
	IP        string `json:"ip"`
	UserAgent string `json:"userAgent"`
	Status    int    `json:"status"`
}

func (s *Store) LogAccess(token string, a Access) error {
	_, err := s.db.Exec(`INSERT INTO access_log(token,at,ip,user_agent,status) VALUES(?,?,?,?,?)`,
		token, a.At, a.IP, a.UserAgent, a.Status)
	return err
}

func (s *Store) ListAccess(token string, limit int) ([]Access, error) {
	rows, err := s.db.Query(`SELECT at,ip,user_agent,status FROM access_log WHERE token=? ORDER BY at DESC LIMIT ?`, token, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Access{}
	for rows.Next() {
		var a Access
		if err := rows.Scan(&a.At, &a.IP, &a.UserAgent, &a.Status); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- settings ---

func (s *Store) Setting(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// --- node test results (stored as opaque JSON, keyed by node.Key()) ---

func (s *Store) PutTest(key string, data []byte, at int64) error {
	_, err := s.db.Exec(`INSERT INTO node_tests(key,data,tested_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET data=excluded.data, tested_at=excluded.tested_at`, key, string(data), at)
	return err
}

func (s *Store) Tests() (map[string][]byte, error) {
	rows, err := s.db.Query(`SELECT key, data FROM node_tests`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var k, d string
		if err := rows.Scan(&k, &d); err != nil {
			return nil, err
		}
		out[k] = []byte(d)
	}
	return out, rows.Err()
}

// --- rule set mirror ---

// RuleCache is a mirrored rule list. Body is the last good upstream copy.
type RuleCache struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Behavior  string `json:"behavior"`
	Body      []byte `json:"-"`
	Size      int    `json:"size"`
	FetchedAt int64  `json:"fetchedAt"`
	Error     string `json:"error,omitempty"`
	UsedAt    int64  `json:"usedAt"`
}

// RegisterRule records a mirrored URL; existing entries are kept.
func (s *Store) RegisterRule(id, url, behavior string) error {
	_, err := s.db.Exec(`INSERT INTO rule_cache(id,url,behavior) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING`, id, url, behavior)
	return err
}

func (s *Store) GetRule(id string) (*RuleCache, error) {
	var r RuleCache
	err := s.db.QueryRow(`SELECT id,url,behavior,body,fetched_at,error,used_at FROM rule_cache WHERE id=?`, id).
		Scan(&r.ID, &r.URL, &r.Behavior, &r.Body, &r.FetchedAt, &r.Error, &r.UsedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	r.Size = len(r.Body)
	return &r, err
}

// ListRules lists mirrored rule lists without their bodies.
func (s *Store) ListRules() ([]RuleCache, error) {
	rows, err := s.db.Query(`SELECT id,url,behavior,length(body),fetched_at,error,used_at FROM rule_cache ORDER BY url`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RuleCache
	for rows.Next() {
		var r RuleCache
		var size sql.NullInt64
		if err := rows.Scan(&r.ID, &r.URL, &r.Behavior, &size, &r.FetchedAt, &r.Error, &r.UsedAt); err != nil {
			return nil, err
		}
		r.Size = int(size.Int64)
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutRuleBody stores a fresh upstream copy.
func (s *Store) PutRuleBody(id string, body []byte, at int64) error {
	_, err := s.db.Exec(`UPDATE rule_cache SET body=?, fetched_at=?, error='' WHERE id=?`, body, at, id)
	return err
}

func (s *Store) SetRuleError(id, msg string) error {
	_, err := s.db.Exec(`UPDATE rule_cache SET error=? WHERE id=?`, msg, id)
	return err
}

func (s *Store) TouchRule(id string, at int64) error {
	_, err := s.db.Exec(`UPDATE rule_cache SET used_at=? WHERE id=?`, at, id)
	return err
}

func (s *Store) DeleteRule(id string) error {
	_, err := s.db.Exec(`DELETE FROM rule_cache WHERE id=?`, id)
	return err
}
