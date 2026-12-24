package parser

import (
	"net/netip"
	"path"
	"strings"

	"github.com/cusconf/cusconf/internal/node"
)

// hostMap holds the local DNS mappings a subscription ships with its nodes (Surge
// [Host], Clash hosts:), keyed by lower-case domain or pattern. Some airports put a
// dead address in the node lines and the real entry point only here.
type hostMap struct {
	target map[string]string
	match  func(pattern, domain string) bool
}

func newHostMap(match func(pattern, domain string) bool) hostMap {
	return hostMap{target: map[string]string{}, match: match}
}

// add records an alias or address. Entries that only pick a DNS server
// ("server:...", "script:...") do not move the node and are ignored. A node has one
// server, so only the first of several addresses is kept.
func (h hostMap) add(domain, value string) {
	value, _, _ = strings.Cut(value, ",")
	f := strings.Fields(value) // drops a trailing comment
	if len(f) == 0 {
		return
	}
	domain, value = strings.ToLower(unquote(domain)), strings.ToLower(unquote(f[0]))
	if _, dup := h.target[domain]; dup || domain == "" {
		return
	}
	if _, err := netip.ParseAddr(value); err != nil && (!strings.Contains(value, ".") || strings.ContainsAny(value, ":/*")) {
		return
	}
	h.target[domain] = value
}

// lookup prefers an exact entry, then the longest matching pattern.
func (h hostMap) lookup(domain string) (string, bool) {
	if v, ok := h.target[domain]; ok {
		return v, true
	}
	best := ""
	for p := range h.target {
		if h.match(p, domain) && (len(p) > len(best) || len(p) == len(best) && p < best) {
			best = p
		}
	}
	return h.target[best], best != ""
}

// resolve follows aliases from domain; it returns domain itself if nothing maps it
// or the aliases form a loop.
func (h hostMap) resolve(domain string) string {
	cur := strings.ToLower(domain)
	seen := map[string]bool{}
	for {
		if _, err := netip.ParseAddr(cur); err == nil {
			break
		}
		if seen[cur] {
			return domain
		}
		seen[cur] = true
		next, ok := h.lookup(cur)
		if !ok || next == cur {
			break
		}
		cur = next
	}
	if strings.EqualFold(cur, domain) {
		return domain
	}
	return cur
}

// apply points the nodes at their mapped servers. This is done on the node rather than
// by passing the mappings on, because not every client supports domain aliases. A TLS
// name or Host header that defaulted to the old server name is written out, as a
// mapping changes only where the client connects.
func (h hostMap) apply(nodes []*node.Node) {
	if len(h.target) == 0 {
		return
	}
	for _, n := range nodes {
		old := n.Server
		n.Server = h.resolve(old)
		if n.Server == old {
			continue
		}
		if n.TLSEnabled() && n.TLS.SNI == "" {
			n.TLS.SNI = old
		}
		if t := n.Transport; t != nil && t.Host == "" {
			switch t.Type {
			case "ws", "httpupgrade", "h2", "http", "xhttp":
				t.Host = old
			}
		}
	}
}

// surgeHostMatch: "*" spans any number of labels.
func surgeHostMatch(pattern, domain string) bool {
	ok, _ := path.Match(pattern, domain)
	return ok
}

// clashHostMatch: "*" is one label, "+.a.com" is a.com and everything below it,
// ".a.com" only what is below it.
func clashHostMatch(pattern, domain string) bool {
	if base, ok := strings.CutPrefix(pattern, "+."); ok {
		return domain == base || strings.HasSuffix(domain, "."+base)
	}
	if strings.HasPrefix(pattern, ".") {
		return strings.HasSuffix(domain, pattern)
	}
	ok, _ := path.Match(strings.ReplaceAll(pattern, ".", "/"), strings.ReplaceAll(domain, ".", "/"))
	return ok
}
