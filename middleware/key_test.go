package middleware_test

import (
	"net/http/httptest"
	"testing"

	"github.com/Vedant1703/Sentinel/middleware"
)

func TestIdentity(t *testing.T) {
	k, err := middleware.NewKeyExtractor([]string{"10.0.0.0/8", "192.168.1.1"}, "X-User-ID")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, remote, xff, user, want string
	}{
		{"direct client", "203.0.113.5:1234", "", "", "ip:203.0.113.5"},
		{"direct client cannot spoof XFF", "203.0.113.5:1234", "1.2.3.4", "", "ip:203.0.113.5"},
		{"direct client cannot spoof user", "203.0.113.5:1234", "", "alice", "ip:203.0.113.5"},
		{"via trusted proxy", "10.1.2.3:80", "198.51.100.7", "", "ip:198.51.100.7"},
		{"via proxy chain", "10.1.2.3:80", "6.6.6.6, 198.51.100.7, 192.168.1.1", "", "ip:198.51.100.7"},
		{"trusted proxy vouches for user", "10.1.2.3:80", "198.51.100.7", "alice", "user:alice"},
		{"malformed XFF falls back to peer", "10.1.2.3:80", "garbage", "", "ip:10.1.2.3"},
		{"ipv6 peer", "[2001:db8::1]:443", "", "", "ip:2001:db8::1"},
		{"ipv4-mapped ipv6 proxy", "[::ffff:10.0.0.1]:80", "198.51.100.7", "", "ip:198.51.100.7"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = c.remote
			if c.xff != "" {
				r.Header.Set("X-Forwarded-For", c.xff)
			}
			if c.user != "" {
				r.Header.Set("X-User-ID", c.user)
			}
			if got := k.Identity(r); got != c.want {
				t.Fatalf("Identity = %q, want %q", got, c.want)
			}
		})
	}
}

func TestIdentityTruncatesLongIDs(t *testing.T) {
	k, _ := middleware.NewKeyExtractor([]string{"10.0.0.1"}, "X-User-ID")
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:1"
	long := make([]byte, 10_000)
	for i := range long {
		long[i] = 'a'
	}
	r.Header.Set("X-User-ID", string(long))
	if got := len(k.Identity(r)); got != len("user:")+128 {
		t.Fatalf("identity length %d", got)
	}
}

func TestBadTrustedProxy(t *testing.T) {
	if _, err := middleware.NewKeyExtractor([]string{"not-an-ip"}, ""); err == nil {
		t.Fatal("accepted an invalid proxy")
	}
}
