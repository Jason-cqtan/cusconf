package parser

import "testing"

const surgeHosts = `[Proxy]
exact = anytls, a.airport.com, 443, password=p, sni=cdn.com
nosni = trojan, A.airport.com, 443, password=p, ws=true, ws-path=/x
chain = anytls, chain.airport.com, 443, password=p
ip = ss, ip.airport.com, 8388, encrypt-method=aes-128-gcm, password=p
wild = ss, x.y.wild.com, 8388, encrypt-method=aes-128-gcm, password=p
dns = ss, dns.airport.com, 8388, encrypt-method=aes-128-gcm, password=p
loop = anytls, loop1.airport.com, 443, password=p
other = anytls, other.com, 443, password=p
literal = ss, 9.9.9.9, 8388, encrypt-method=aes-128-gcm, password=p
wg = wireguard, section-name=home

[WireGuard home]
private-key = k
self-ip = 10.0.0.2
peer = (public-key = pk, allowed-ips = "0.0.0.0/0", endpoint = wg.airport.com:51820)

[Host]
a.airport.com=real.airport.net
chain.airport.com = a.airport.com // comment
ip.airport.com = 1.2.3.4, 5.6.7.8
*.com = 7.7.7.7
*.wild.com = wild.airport.net
dns.airport.com = server:223.5.5.5
other.com = other.com
loop1.airport.com = loop2.airport.com
loop2.airport.com = loop1.airport.com
wg.airport.com = 4.4.4.4
`

func TestSurgeHosts(t *testing.T) {
	r := Parse([]byte(surgeHosts))
	if len(r.Errors) > 0 {
		t.Fatal(r.Errors)
	}
	n := byName(r.Nodes)
	for name, want := range map[string]string{
		"exact": "real.airport.net", "nosni": "real.airport.net", "chain": "real.airport.net",
		"ip": "1.2.3.4", "wild": "wild.airport.net", "loop": "loop1.airport.com",
		"other": "other.com", "literal": "9.9.9.9", "wg": "4.4.4.4",
	} {
		if n[name] == nil || n[name].Server != want {
			t.Errorf("%s: got %+v, want server %s", name, n[name], want)
		}
	}
	if s := n["exact"].TLS.SNI; s != "cdn.com" {
		t.Errorf("explicit sni changed to %q", s)
	}
	if x := n["nosni"]; x.TLS.SNI != "A.airport.com" || x.Transport.Host != "A.airport.com" {
		t.Errorf("sni %q host %q should keep the original server name", x.TLS.SNI, x.Transport.Host)
	}
	if s := n["loop"].TLS.SNI; s != "" {
		t.Errorf("unmapped node got sni %q", s)
	}
}

func TestSurgeHostsDNSServerOnly(t *testing.T) {
	r := Parse([]byte("[Proxy]\na = anytls, a.com, 443, password=p\n[Host]\na.com = server:https://dns.alidns.com/dns-query\n"))
	if len(r.Nodes) != 1 || r.Nodes[0].Server != "a.com" || r.Nodes[0].TLS.SNI != "" {
		t.Errorf("got %+v", r.Nodes)
	}
}

func TestClashHosts(t *testing.T) {
	r := Parse([]byte(`
proxies:
  - {name: exact, type: anytls, server: a.airport.com, port: 443, password: p}
  - {name: list, type: anytls, server: list.airport.com, port: 443, password: p, sni: cdn.com}
  - {name: one, type: anytls, server: x.star.com, port: 443, password: p}
  - {name: two, type: anytls, server: x.y.star.com, port: 443, password: p}
  - {name: plus, type: anytls, server: plus.com, port: 443, password: p}
  - {name: dot, type: anytls, server: dot.com, port: 443, password: p}
hosts:
  a.airport.com: real.airport.net
  list.airport.com: [1.2.3.4, 5.6.7.8]
  "*.star.com": star.airport.net
  "+.plus.com": plus.airport.net
  ".dot.com": dot.airport.net
`))
	if len(r.Errors) > 0 {
		t.Fatal(r.Errors)
	}
	n := byName(r.Nodes)
	for name, want := range map[string]string{
		"exact": "real.airport.net", "list": "1.2.3.4", "one": "star.airport.net",
		"two": "x.y.star.com", "plus": "plus.airport.net", "dot": "dot.com",
	} {
		if n[name] == nil || n[name].Server != want {
			t.Errorf("%s: got %+v, want server %s", name, n[name], want)
		}
	}
	if n["exact"].TLS.SNI != "a.airport.com" || n["list"].TLS.SNI != "cdn.com" {
		t.Errorf("sni %q / %q", n["exact"].TLS.SNI, n["list"].TLS.SNI)
	}
}

func TestClashBadHostsKeepsNodes(t *testing.T) {
	for _, h := range []string{"hosts: [a, b]", "hosts: x", "hosts:", ""} {
		r := Parse([]byte("proxies:\n  - {name: a, type: anytls, server: a.com, port: 443, password: p}\n" + h + "\n"))
		if len(r.Nodes) != 1 || len(r.Errors) > 0 {
			t.Errorf("%q: nodes %d errors %v", h, len(r.Nodes), r.Errors)
		}
	}
}
