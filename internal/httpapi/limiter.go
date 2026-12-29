package httpapi

import (
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

const (
	loginAttempts = 5
	loginWindow   = 15 * time.Minute
	maxTracked    = 10_000
)

// loginLimiter membatasi percobaan login per alamat dalam satu jendela waktu.
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[netip.Prefix]*attempt
	now      func() time.Time
}

type attempt struct {
	count int
	reset time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{attempts: map[netip.Prefix]*attempt{}, now: time.Now}
}

// take memakai satu jatah sebelum password diperiksa, supaya percobaan
// bersamaan tidak bisa melewati batas. wait lebih dari 0 berarti jatah habis.
func (l *loginLimiter) take(key netip.Prefix) (wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	a := l.attempts[key]
	if a == nil || !now.Before(a.reset) {
		if len(l.attempts) >= maxTracked {
			for k, old := range l.attempts {
				if !now.Before(old.reset) {
					delete(l.attempts, k)
				}
			}
		}
		if len(l.attempts) >= maxTracked {
			return loginWindow // terlalu banyak alamat berbeda, kemungkinan serangan
		}
		a = &attempt{reset: now.Add(loginWindow)}
		l.attempts[key] = a
	}
	if a.count >= loginAttempts {
		return a.reset.Sub(now)
	}
	a.count++
	return 0
}

func (l *loginLimiter) forget(key netip.Prefix) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

// clientKey menyatukan satu blok /64 IPv6, karena satu pengguna biasanya
// menguasai seluruh blok itu.
func clientKey(r *http.Request) netip.Prefix {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Prefix{}
	}
	addr = addr.Unmap().WithZone("")
	bits := addr.BitLen()
	if addr.Is6() {
		bits = 64
	}
	prefix, _ := addr.Prefix(bits)
	return prefix
}
