// Package netaccess is the hub's one IP-based gate: parsing the
// comma-separated CIDR lists an operator configures, deciding which address a
// request is deemed to come from, and refusing what an allowlist excludes.
// The API allowlist, the MCP allowlist and the dashboard allowlist are three
// callers of the same [Middleware], never three implementations of it.
//
// A hub sits behind a reverse proxy by design ("No TLS in the hub"), so the
// address on the TCP connection this process accepts is usually the proxy's
// own loopback address, never a visitor's. Trusting X-Forwarded-For without
// question would let anyone who can already reach the hub directly -- which
// is exactly what an allowlist exists to catch -- simply claim to be any
// address they like by setting the header themselves. So the header is read
// only from a connection this hub was told to trust
// (MACHINATOR_HUB_TRUSTED_PROXIES), and even then only the rightmost address
// in it that is not itself inside a trusted range: the first hop this hub has
// no reason to believe lied about the one before it.
package netaccess

import (
	"fmt"
	"net"
	"net/http"
	"strings"
)

// CIDRList is a set of network ranges parsed from a comma-separated
// environment variable or flag. The zero value contains nothing, which for
// an allowlist means "matches nobody" and for a trusted-proxies list means
// "trust nobody" -- the same shape, read two different ways by the two
// call sites below.
type CIDRList []*net.IPNet

// ParseCIDRList parses a comma-separated list of CIDRs, e.g.
// "10.0.0.0/8, 192.168.1.0/24". An empty or all-whitespace csv is the empty
// list, which is what every one of MACHINATOR_HUB_API_ALLOW,
// MACHINATOR_HUB_DASHBOARD_ALLOW and MACHINATOR_HUB_TRUSTED_PROXIES means by
// its own default: unset, nothing is restricted.
func ParseCIDRList(csv string) (CIDRList, error) {
	var out CIDRList
	for _, field := range strings.Split(csv, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		_, network, err := net.ParseCIDR(field)
		if err != nil {
			return nil, fmt.Errorf("netaccess: %q is not a CIDR: %w", field, err)
		}
		out = append(out, network)
	}
	return out, nil
}

// Contains reports whether ip falls inside any network in the list. A nil ip
// -- an address this package could not parse -- is in no list, ever.
func (l CIDRList) Contains(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range l {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientIP is the address a request is deemed to come from: the immediate TCP
// peer, unless trusted contains it, in which case the rightmost address in
// X-Forwarded-For that trusted does not itself contain -- the first hop
// outside the proxies this hub was told to believe. It returns nil when even
// the peer's own address could not be parsed, which [Middleware] treats as no
// address at all: refused, once an allowlist is configured, the same as one
// that is simply not on it.
func ClientIP(r *http.Request, trusted CIDRList) net.IP {
	peer := peerIP(r)
	if peer == nil || len(trusted) == 0 || !trusted.Contains(peer) {
		return peer
	}
	header := r.Header.Get("X-Forwarded-For")
	if header == "" {
		return peer
	}
	parts := strings.Split(header, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(parts[i]))
		if ip != nil && !trusted.Contains(ip) {
			return ip
		}
	}
	// Every hop the header named is itself a trusted proxy: there is nothing
	// past them to point at, so the closest one stands in.
	return peer
}

// peerIP is the address net/http recorded for the connection itself, with its
// port stripped.
func peerIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(host)
}

// Middleware wraps next so that only a request from an address allow admits
// reaches it; every other request gets refuse's answer. An empty allow list
// is "everyone", which is the setting an unconfigured hub starts with, so
// Middleware returns next unchanged rather than doing the work of a check
// that could only ever pass.
func Middleware(allow, trusted CIDRList, refuse http.HandlerFunc, next http.Handler) http.Handler {
	if len(allow) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allow.Contains(ClientIP(r, trusted)) {
			refuse(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// WriteJSONForbidden is the refusal the API and MCP allowlists answer with:
// the {"error": "..."} shape every JSON endpoint in machinator uses. It lives
// here, and not in api or mcpserver, because both mount the same [Middleware]
// with this as its refuse.
func WriteJSONForbidden(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"error":"forbidden: address not allowed"}`))
}

// WritePlainForbidden is the dashboard allowlist's refusal: a plain 403 page,
// since a browser is what asks.
func WritePlainForbidden(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "forbidden: address not allowed", http.StatusForbidden)
}
