package middleware

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// maxIdentityLen caps caller-supplied identities so they cannot create huge
// Redis keys.
const maxIdentityLen = 128

// KeyExtractor works out who a request is from.
//
// Forwarding headers can be forged by anyone, so they are only believed when
// the TCP peer is a trusted proxy (a load balancer or API gateway that sets
// them itself):
//   - the client IP is the right-most X-Forwarded-For entry that is not a
//     trusted proxy;
//   - the identity header (e.g. X-User-ID, set by an auth gateway) is used
//     instead of the IP.
//
// Requests that arrive directly are always keyed by their TCP peer address.
type KeyExtractor struct {
	trusted        []netip.Prefix
	identityHeader string
}

// NewKeyExtractor parses trusted proxy IPs or CIDRs.
func NewKeyExtractor(trustedProxies []string, identityHeader string) (*KeyExtractor, error) {
	k := &KeyExtractor{identityHeader: identityHeader}
	for _, s := range trustedProxies {
		if p, err := netip.ParsePrefix(s); err == nil {
			k.trusted = append(k.trusted, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q is not an IP or CIDR", s)
		}
		k.trusted = append(k.trusted, netip.PrefixFrom(a, a.BitLen()))
	}
	return k, nil
}

func (k *KeyExtractor) isTrusted(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range k.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func peerAddr(r *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	return a.Unmap(), err == nil
}

// ClientIP returns the best-known client IP address.
func (k *KeyExtractor) ClientIP(r *http.Request) string {
	peer, ok := peerAddr(r)
	if !ok {
		return r.RemoteAddr
	}
	if !k.isTrusted(peer) {
		return peer.String()
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break // malformed: stop trusting anything further left
		}
		if !k.isTrusted(a) {
			return a.Unmap().String()
		}
	}
	return peer.String()
}

// Identity returns the rate-limit identity for r: "user:<id>" when a trusted
// proxy vouches for the user, otherwise "ip:<addr>".
func (k *KeyExtractor) Identity(r *http.Request) string {
	if k.identityHeader != "" {
		if peer, ok := peerAddr(r); ok && k.isTrusted(peer) {
			if id := r.Header.Get(k.identityHeader); id != "" {
				if len(id) > maxIdentityLen {
					id = id[:maxIdentityLen]
				}
				return "user:" + id
			}
		}
	}
	return "ip:" + k.ClientIP(r)
}
