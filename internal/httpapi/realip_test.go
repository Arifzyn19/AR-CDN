package httpapi

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestRealIPOnlyFromTrustedProxy(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("10.0.0.0/8")}
	for _, c := range []struct{ peer, header, want string }{
		{"127.0.0.1:5000", "203.0.113.7", "203.0.113.7:0"},
		{"10.2.3.4:5000", "2001:db8::1", "[2001:db8::1]:0"},
		{"[::ffff:127.0.0.1]:5000", "203.0.113.7", "203.0.113.7:0"},
		{"203.0.113.9:5000", "198.51.100.1", "203.0.113.9:5000"}, // bukan proxy
		{"127.0.0.1:5000", "", "127.0.0.1:5000"},
		{"127.0.0.1:5000", "1.2.3.4, 5.6.7.8", "127.0.0.1:5000"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		r.Header.Set("X-Real-IP", c.header)
		var got string
		realIP(trusted)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.RemoteAddr })).ServeHTTP(nil, r)
		if got != c.want {
			t.Errorf("%s dengan %q = %s, harusnya %s", c.peer, c.header, got, c.want)
		}
	}
}
