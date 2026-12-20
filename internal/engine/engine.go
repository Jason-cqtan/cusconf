// Package engine turns a profile + nodes into a client config.
package engine

import (
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"golang.org/x/net/publicsuffix"

	"github.com/cusconf/cusconf/internal/capability"
	"github.com/cusconf/cusconf/internal/node"
	"github.com/cusconf/cusconf/internal/profile"
	"github.com/cusconf/cusconf/internal/render"
	"github.com/cusconf/cusconf/internal/render/clash"
	"github.com/cusconf/cusconf/internal/render/loon"
	"github.com/cusconf/cusconf/internal/render/qx"
	"github.com/cusconf/cusconf/internal/render/singbox"
	"github.com/cusconf/cusconf/internal/render/surge"
)

type Request struct {
	Profile    *profile.Profile
	Nodes      []*node.Node // all nodes from all sources (Source field set)
	Target     capability.Target
	ManagedURL string
	// Subscriptions maps enabled subscription source IDs to their URLs; the hosts of the
	// profile's sources get DIRECT rules too.
	Subscriptions map[string]string
	// Mirror returns this server's rule set mirror URL (see render.Config.Mirror); optional.
	Mirror func(upstream, behavior, format string) string
	// MirrorLocal marks mirror URLs that only work on this machine (the server was
	// reached as localhost and no public base URL is set). Other devices cannot load
	// them, so rule sets keep their original URLs where the client has one.
	MirrorLocal bool
}

// SelectNodes applies the profile's source selection, filter and renames. A node
// named like another node, a group or DIRECT / REJECT gets a number appended:
// clients refuse a config where a node and a group share a name.
func SelectNodes(p *profile.Profile, all []*node.Node) []*node.Node {
	var out []*node.Node
	seen := map[string]bool{}
	for _, g := range p.Groups {
		seen[g.Name] = true
	}
	taken := func(name string) bool { return seen[name] || profile.IsBuiltin(name) }
	renames := make([]*regexp.Regexp, len(p.Rename))
	for i, r := range p.Rename {
		renames[i], _ = regexp.Compile(r.Pattern)
	}
	for _, n := range all {
		if len(p.Sources) > 0 && !slices.Contains(p.Sources, n.Source) {
			continue
		}
		if !p.Filter.Match(n) {
			continue
		}
		c := *n
		for i, re := range renames {
			if re != nil {
				c.Name = re.ReplaceAllString(c.Name, p.Rename[i].Replace)
			}
		}
		if taken(c.Name) {
			base := c.Name
			for i := 2; taken(c.Name); i++ {
				c.Name = fmt.Sprintf("%s %d", base, i)
			}
		}
		seen[c.Name] = true
		out = append(out, &c)
	}
	return out
}

// ResolveGroups expands member lists and node filters into concrete names.
func ResolveGroups(p *profile.Profile, nodes []*node.Node, w *render.Warnings) []render.Group {
	nodeNames := map[string]bool{}
	for _, n := range nodes {
		nodeNames[n.Name] = true
	}
	groupNames := map[string]bool{}
	for _, g := range p.Groups {
		groupNames[g.Name] = true
	}
	out := make([]render.Group, 0, len(p.Groups))
	for _, g := range p.Groups {
		rg := render.Group{Group: g}
		seen := map[string]bool{}
		add := func(m string) {
			if !seen[m] {
				seen[m] = true
				rg.Members = append(rg.Members, m)
			}
		}
		for _, m := range g.Members {
			switch {
			case m == g.Name:
				w.Add("group", g.Name, "group cannot contain itself")
			case profile.IsBuiltin(m), groupNames[m], nodeNames[m]:
				add(m)
			default:
				w.Add("group", g.Name, "member %q not found; removed", m)
			}
		}
		if g.Nodes != nil {
			for _, n := range nodes {
				if g.Nodes.Match(n) {
					add(n.Name)
				}
			}
		}
		out = append(out, rg)
	}
	breakCycles(out, w)
	flattenFiltered(out, nodes)
	for i := range out {
		out[i].Members = applyOrder(out[i].Members, out[i].Order)
	}
	return out
}

// flattenFiltered expands the member groups of groups with a MemberFilter into the
// nodes they reach that match it. Smart groups are always expanded: Surge ignores
// nested groups in them, so a smart group over region groups would otherwise have no
// proxies. Cycles must already be broken.
func flattenFiltered(groups []render.Group, nodes []*node.Node) {
	byName := map[string]*node.Node{}
	for _, n := range nodes {
		byName[n.Name] = n
	}
	idx := map[string]int{}
	for i, g := range groups {
		idx[g.Name] = i
	}
	done := make([]bool, len(groups))
	var final func(i int) []string
	var reach func(i int, out *[]string, seen map[string]bool)
	// reach lists the nodes reachable from group i, in member order.
	reach = func(i int, out *[]string, seen map[string]bool) {
		for _, m := range final(i) {
			if j, ok := idx[m]; ok {
				reach(j, out, seen)
			} else if byName[m] != nil && !seen[m] {
				seen[m] = true
				*out = append(*out, m)
			}
		}
	}
	final = func(i int) []string {
		g := &groups[i]
		if done[i] || (g.MemberFilter == nil && g.Type != profile.Smart) {
			return g.Members
		}
		done[i] = true
		var members []string
		seen := map[string]bool{}
		for _, m := range g.Members {
			j, isGroup := idx[m]
			if !isGroup {
				if !seen[m] {
					seen[m] = true
					members = append(members, m)
				}
				continue
			}
			var reached []string
			reach(j, &reached, map[string]bool{})
			for _, n := range reached {
				if !seen[n] && (g.MemberFilter == nil || g.MemberFilter.Match(byName[n])) {
					seen[n] = true
					members = append(members, n)
				}
			}
		}
		g.Members = members
		return members
	}
	for i := range groups {
		final(i)
	}
}

// breakCycles removes group->group edges that close a cycle.
func breakCycles(groups []render.Group, w *render.Warnings) {
	idx := map[string]int{}
	for i, g := range groups {
		idx[g.Name] = i
	}
	state := make([]int, len(groups)) // 0 new, 1 visiting, 2 done
	var visit func(i int)
	visit = func(i int) {
		state[i] = 1
		g := &groups[i]
		kept := g.Members[:0]
		for _, m := range g.Members {
			j, isGroup := idx[m]
			if isGroup {
				if state[j] == 1 {
					w.Add("group", g.Name, "member %q creates a cycle; removed", m)
					continue
				}
				if state[j] == 0 {
					visit(j)
				}
			}
			kept = append(kept, m)
		}
		g.Members = kept
		state[i] = 2
	}
	for i := range groups {
		if state[i] == 0 {
			visit(i)
		}
	}
}

// Generate renders the config for the request target.
func Generate(req Request) (render.Result, error) {
	mx := capability.Default
	t := req.Target
	if err := mx.Validate(&t); err != nil {
		return render.Result{}, err
	}
	if err := req.Profile.Validate(); err != nil {
		return render.Result{}, fmt.Errorf("profile: %w", err)
	}
	var w render.Warnings
	nodes := SelectNodes(req.Profile, req.Nodes)
	if len(nodes) == 0 {
		w.Add("general", "nodes", "no nodes selected")
	}
	groups := ResolveGroups(req.Profile, nodes, &w)
	var droppedGroups map[string]bool
	if t.Platform == "ios" {
		nodes, groups, droppedGroups = dropLocal(nodes, groups, &w)
	}
	sets := map[string]profile.RuleSet{}
	for _, rs := range req.Profile.RuleSets {
		sets[rs.Name] = rs
	}
	rules := req.Profile.Rules
	general := req.Profile.General
	if req.MirrorLocal && req.Mirror != nil && hasRuleSets(req.Profile) {
		if general.MirrorRules {
			general.MirrorRules = false
			w.Add("general", "规则集镜像", "this page was opened as localhost, so mirror URLs would point to the device itself; original rule set URLs are used instead. Open the admin page via a LAN / public address or set CUSCONF_BASE_URL")
		}
		if t.Client == capability.SingBox || t.Client == capability.QX {
			w.Add("general", "规则集镜像", "this client loads rule sets through the mirror, whose URLs point to localhost here and will not load on other devices; open the admin page via a LAN / public address or set CUSCONF_BASE_URL")
		}
	}
	// Servers of every source, not only the profile's: connections to any airport are
	// never sent through another proxy, so nodes outside the profile still test fine
	// from a device running this config (node tests go through it).
	if !general.DisableServerDirect {
		servers := realNodes(req.Nodes)
		subs := sortedURLs(req.Subscriptions)
		// The managed config's own host too: if the proxies behind encrypted DNS all die,
		// the client must still resolve and reach it to fetch a fixed config.
		if publicURL(req.ManagedURL) {
			subs = append(subs, req.ManagedURL)
		}
		direct := ServerDirectRules(servers, subs)
		if h := dohHost(general.ServerDNS); h != "" {
			direct = append([]profile.Rule{{Type: "DOMAIN", Value: h, Policy: "DIRECT"}}, direct...)
		}
		rules = append(direct, rules...)
		general.Hosts = insertHosts(general.Hosts, ServerDNSHosts(general, servers, subs))
	}
	rules = adaptProcessRules(rules, t)
	if len(droppedGroups) > 0 {
		kept := make([]profile.Rule, 0, len(rules))
		for _, r := range rules {
			if !droppedGroups[r.Policy] {
				kept = append(kept, r)
			}
		}
		rules = kept
	}
	cfg := &render.Config{
		Target: t, Matrix: mx, Nodes: nodes, Groups: groups,
		Rules: rules, RuleSets: sets, General: general, ManagedURL: req.ManagedURL, Mirror: req.Mirror,
	}
	var res render.Result
	switch t.Client {
	case capability.Surge:
		res = surge.Render(cfg)
	case capability.Stash, capability.ClashMeta, capability.FlClash:
		res = clash.Render(cfg)
	case capability.SingBox:
		res = singbox.Render(cfg)
	case capability.Loon:
		res = loon.Render(cfg)
	case capability.QX:
		res = qx.Render(cfg)
	default:
		return res, fmt.Errorf("no renderer for %s", t.Client)
	}
	res.Warnings = append(w, res.Warnings...)
	return res, nil
}

func hasRuleSets(p *profile.Profile) bool {
	found := false
	for _, r := range p.Rules {
		r.Walk(func(s profile.Rule) { found = found || s.Type == "RULE-SET" })
	}
	return found
}

// dropLocal removes local (loopback) nodes, which only work on the device running
// them, from a mobile config, along with the groups left empty by it (repeatedly, as
// a group may only hold such groups). It returns the dropped group names, whose rules
// the caller removes too.
func dropLocal(nodes []*node.Node, groups []render.Group, w *render.Warnings) ([]*node.Node, []render.Group, map[string]bool) {
	gone := map[string]bool{}
	var kept []*node.Node
	for _, n := range nodes {
		if node.IsLocal(n) {
			gone[n.Name] = true
		} else {
			kept = append(kept, n)
		}
	}
	if len(gone) == 0 {
		return nodes, groups, nil
	}
	dropped := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for i := range groups {
			g := &groups[i]
			if dropped[g.Name] {
				continue
			}
			had := len(g.Members) > 0
			g.Members = slices.DeleteFunc(slices.Clone(g.Members), func(m string) bool { return gone[m] || dropped[m] })
			if had && len(g.Members) == 0 {
				dropped[g.Name] = true
				changed = true
			}
		}
	}
	groups = slices.DeleteFunc(groups, func(g render.Group) bool { return dropped[g.Name] })
	names := slices.Sorted(maps.Keys(gone))
	w.Add("general", "本机节点", "local nodes (%s) only work on the device itself and are left out of mobile configs, with the groups and rules that only use them", strings.Join(names, ", "))
	return kept, groups, dropped
}

// realNodes drops airport info entries (traffic / expiry), whose servers are often
// placeholders.
func realNodes(all []*node.Node) []*node.Node {
	return slices.DeleteFunc(slices.Clone(all), node.IsInfo)
}

// publicURL reports whether u's host is not localhost or a .local mDNS name, which
// a [Host] DNS entry would break. IPs pass: private ones get no rule anyway.
func publicURL(u string) bool {
	pu, err := url.Parse(u)
	if err != nil {
		return false
	}
	h := strings.ToLower(pu.Hostname())
	return h != "" && h != "localhost" && !strings.HasSuffix(h, ".localhost") && !strings.HasSuffix(h, ".local")
}

// sortedURLs lists the subscription URLs, sorted.
func sortedURLs(subs map[string]string) []string {
	return slices.Sorted(maps.Values(subs))
}

// adaptProcessRules drops process rules on mobile clients (iOS has no process
// matching) and, outside Surge, turns PROCESS-NAME rules holding a full path into
// PROCESS-PATH, since mihomo / sing-box match PROCESS-NAME against the bare name only.
//
// Inside logical rules a process condition can never match on iOS: an AND holding one
// never matches and is dropped, an OR drops just that branch, and a NOT of it always
// matches, so it is dropped from an AND and makes an OR always match (dropped as well,
// since its policy would then swallow everything after it).
func adaptProcessRules(rules []profile.Rule, t capability.Target) []profile.Rule {
	out := make([]profile.Rule, 0, len(rules))
	for _, r := range rules {
		if a, ok := adaptProcess(r, t); ok == processKeep {
			out = append(out, a)
		}
	}
	return out
}

type processFate int

const (
	processKeep   processFate = iota
	processNever              // the rule can never match here
	processAlways             // the rule always matches here
)

func adaptProcess(r profile.Rule, t capability.Target) (profile.Rule, processFate) {
	if profile.IsLogical(r.Type) {
		return adaptLogicalProcess(r, t)
	}
	if r.Type == "PROCESS-NAME" || r.Type == "PROCESS-PATH" {
		if t.Platform == "ios" {
			return r, processNever
		}
		if r.Type == "PROCESS-NAME" && t.Client != capability.Surge && strings.Contains(r.Value, "/") {
			r.Type = "PROCESS-PATH"
			r.Value = strings.TrimSuffix(r.Value, "/")
		}
		// Surge matches * and ? in process rules; mihomo and sing-box compare exactly
		// and take a regex instead (PROCESS-PATH-REGEX / process_path_regex).
		if strings.ContainsAny(r.Value, "*?") {
			switch t.Client {
			case capability.ClashMeta, capability.FlClash, capability.SingBox:
				r.Type += "-REGEX"
				r.Value = singbox.WildcardRegex(r.Value)
			}
		}
	}
	return r, processKeep
}

func adaptLogicalProcess(r profile.Rule, t capability.Target) (profile.Rule, processFate) {
	typ := strings.ToUpper(r.Type)
	var subs []profile.Rule
	for _, s := range r.Rules {
		a, fate := adaptProcess(s, t)
		if typ == "NOT" {
			switch fate {
			case processNever:
				return r, processAlways
			case processAlways:
				return r, processNever
			}
		}
		switch {
		case fate == processKeep:
			subs = append(subs, a)
		case typ == "AND" && fate == processNever, typ == "OR" && fate == processAlways:
			return r, fate
		}
		// AND ignores an always-true condition, OR an never-matching one.
	}
	if len(subs) == 0 {
		if typ == "AND" {
			return r, processAlways
		}
		return r, processNever
	}
	r.Rules = subs
	return r, processKeep
}

// applyOrder moves names listed in order to the front, in that order; the rest keep their relative order.
func applyOrder(members, order []string) []string {
	if len(order) == 0 {
		return members
	}
	rank := make(map[string]int, len(order))
	for i, n := range order {
		if _, dup := rank[n]; !dup {
			rank[n] = i
		}
	}
	out := slices.Clone(members)
	slices.SortStableFunc(out, func(a, b string) int {
		ra, okA := rank[a]
		rb, okB := rank[b]
		switch {
		case okA && okB:
			return ra - rb
		case okA:
			return -1
		case okB:
			return 1
		}
		return 0
	})
	return out
}

// ServerDirectRules sends connections to node servers and subscription hosts
// DIRECT. Without them, traffic to those hosts from other apps (or a subscription
// refresh) can be routed into another proxy, which for some protocols never
// completes. Domains get DOMAIN rules, IPs IP-CIDR(6) host routes.
// serverDomains lists the domain names (not IPs) of node servers and subscription hosts, sorted.
func serverDomains(nodes []*node.Node, subscriptionURLs []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(host string) {
		host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[].")
		if host == "" || seen[host] {
			return
		}
		seen[host] = true
		if _, err := netip.ParseAddr(host); err != nil {
			out = append(out, host)
		}
	}
	for _, u := range subscriptionURLs {
		if pu, err := url.Parse(u); err == nil {
			add(pu.Hostname())
		}
	}
	for _, n := range nodes {
		add(n.Server)
	}
	sort.Strings(out)
	return out
}

// ServerDNSHosts maps every node server and subscription domain to General.ServerDNS,
// skipping domains the profile's own hosts already map. Two or more domains directly
// under the same registrable domain (e.g. a.example.com, b.example.com) collapse into
// one *.example.com entry; the airport owns the whole domain, so this also covers
// servers it adds later.
func ServerDNSHosts(g profile.General, nodes []*node.Node, subscriptionURLs []string) []profile.Host {
	if g.ServerDNS == "" {
		return nil
	}
	mine := map[string]bool{}
	for _, h := range g.Hosts {
		mine[strings.ToLower(h.Domain)] = true
	}
	var domains []string
	for _, d := range serverDomains(nodes, subscriptionURLs) {
		if !mine[d] {
			domains = append(domains, d)
		}
	}
	var out []profile.Host
	for _, d := range collapseDomains(domains, mine) {
		out = append(out, profile.Host{Domain: d, Value: "server:" + g.ServerDNS})
	}
	if len(out) > 0 {
		out[0].Comment = "节点与订阅域名（自动生成）：用国内 DNS 解析，避免经代理的加密 DNS 需要先连上节点"
	}
	return out
}

// collapseDomains replaces two or more domains one label below the same registrable
// domain with "*.<registrable domain>". Deeper names, lone ones, and bases the profile
// already maps (exactly or as a wildcard) stay as they are. The result is sorted.
func collapseDomains(domains []string, mine map[string]bool) []string {
	byBase := map[string][]string{}
	for _, d := range domains {
		base, err := publicsuffix.EffectiveTLDPlusOne(d)
		if err != nil || base == d || strings.Count(d, ".") != strings.Count(base, ".")+1 {
			continue // one label below the base only: "*.base" means the same in every client
		}
		byBase[base] = append(byBase[base], d)
	}
	merged := map[string]bool{}
	var out []string
	for base, ds := range byBase {
		if len(ds) < 2 || ownsUnder(mine, base) {
			continue
		}
		out = append(out, "*."+base)
		for _, d := range ds {
			merged[d] = true
		}
	}
	for _, d := range domains {
		if !merged[d] {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.TrimPrefix(out[i], "*.") < strings.TrimPrefix(out[j], "*.")
	})
	return out
}

// ownsUnder reports whether the profile's own hosts map base or anything under it.
func ownsUnder(mine map[string]bool, base string) bool {
	for d := range mine {
		d = strings.TrimPrefix(d, "*.")
		if d == base || strings.HasSuffix(d, "."+base) {
			return true
		}
	}
	return false
}

// insertHosts puts the generated exact-domain entries after the profile's exact ones
// but before its first wildcard or rule-set entry (e.g. *.cn, RULE-SET:…), so a broad
// entry listed earlier never captures a node domain.
func insertHosts(mine, gen []profile.Host) []profile.Host {
	if len(gen) == 0 {
		return mine
	}
	at := slices.IndexFunc(mine, func(h profile.Host) bool { return strings.ContainsAny(h.Domain, "*?:") })
	if at < 0 {
		at = len(mine)
	}
	return slices.Concat(mine[:at], gen, mine[at:])
}

// dohHost returns the host name of a DoH / DoT / DoQ server address, or "" for a plain IP.
func dohHost(s string) string {
	if !strings.Contains(s, "://") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	h := u.Hostname()
	if _, err := netip.ParseAddr(h); err == nil {
		return ""
	}
	return strings.ToLower(h)
}

func ServerDirectRules(nodes []*node.Node, subscriptionURLs []string) []profile.Rule {
	seen := map[string]bool{}
	var domains, ips []profile.Rule
	add := func(host string) {
		host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[].")
		if host == "" || seen[host] {
			return
		}
		seen[host] = true
		if ip, err := netip.ParseAddr(host); err == nil {
			if ip = ip.Unmap(); ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
				return // local addresses are DIRECT anyway; placeholders must not become rules
			}
			if ip.Is4() {
				ips = append(ips, profile.Rule{Type: "IP-CIDR", Value: ip.Unmap().String() + "/32", Policy: "DIRECT", NoResolve: true})
			} else {
				ips = append(ips, profile.Rule{Type: "IP-CIDR6", Value: ip.String() + "/128", Policy: "DIRECT", NoResolve: true})
			}
			return
		}
		domains = append(domains, profile.Rule{Type: "DOMAIN", Value: host, Policy: "DIRECT"})
	}
	for _, u := range subscriptionURLs {
		if pu, err := url.Parse(u); err == nil {
			add(pu.Hostname())
		}
	}
	for _, n := range nodes {
		add(n.Server)
	}
	sort.SliceStable(domains, func(i, j int) bool { return domains[i].Value < domains[j].Value })
	return append(domains, ips...)
}
