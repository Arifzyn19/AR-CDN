package httpapi

import (
	"net"
	"net/http"
	"net/netip"
	"slices"
)

// realIP mengganti RemoteAddr dengan isi X-Real-IP, hanya kalau koneksinya
// datang dari proxy tepercaya. Dari alamat lain header itu bisa dipalsukan.
func realIP(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			peer, err := netip.ParseAddrPort(r.RemoteAddr)
			if err == nil && slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(peer.Addr().Unmap()) }) {
				if client, err := netip.ParseAddr(r.Header.Get("X-Real-IP")); err == nil {
					r.RemoteAddr = net.JoinHostPort(client.Unmap().String(), "0")
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
