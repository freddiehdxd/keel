package web

import (
	"context"
	"net"
	"net/http"
	"net/netip"
)

// realIPHeader is the one header Keel reads the visitor's address from.
// Nginx sets it on every request and overwrites whatever the visitor sent:
//
//	proxy_set_header X-Real-IP $remote_addr;
//
// When the site is behind Cloudflare, Nginx first restores $remote_addr from
// Cloudflare's header, and only for connections from Cloudflare's published
// address ranges. X-Forwarded-For is never read: a visitor can add to it.
const realIPHeader = "X-Real-IP"

// clientIPKey is the context key for the visitor's address.
type clientIPKey struct{}

// ClientIP works out the visitor's IP address and stores it in the request
// context for ClientIPFrom. The X-Real-IP header is believed only when the
// connection itself comes from this machine (loopback), which is where Nginx
// is. For any other connection, and when the header is missing or is not a
// single valid address, the connection's own address is used.
//
// Because the server listens on loopback only, a visitor cannot connect to it
// directly to send a forged header, so rate limits keyed on this address
// cannot be dodged by faking it.
func ClientIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := peerIP(r.RemoteAddr)
		if ip.IsLoopback() {
			if values := r.Header.Values(realIPHeader); len(values) == 1 {
				if claimed, err := netip.ParseAddr(values[0]); err == nil {
					ip = claimed.Unmap()
				}
			}
		}
		addr := ""
		if ip.IsValid() {
			addr = ip.String()
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientIPKey{}, addr)))
	})
}

// peerIP parses the IP out of a "host:port" connection address.
func peerIP(remoteAddr string) netip.Addr {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}

// ClientIPFrom returns the visitor's IP address as stored by ClientIP, or ""
// if ClientIP did not run.
func ClientIPFrom(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey{}).(string)
	return ip
}
