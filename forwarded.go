package bridge

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// Client is the client of one request, as the platform saw it.
type Client struct {
	// Address is the client's IP address.
	Address string
	// Protocol is the scheme the client connected with: "http" or "https".
	Protocol string
	// Host is the host the client asked for, with its port when it named one.
	Host string
	// Hostname is Host without the port.
	Hostname string
	// Port is the port the client connected to, 0 when unknown.
	Port int
}

type clientKey struct{}

// ClientFrom is the client of a request the [Forwarded] middleware handled
// on the platform; false off the platform, where the forwarded headers are
// whatever a client chose to send.
func ClientFrom(r *http.Request) (Client, bool) {
	c, ok := r.Context().Value(clientKey{}).(Client)
	return c, ok
}

// Forwarded is middleware that trusts the one proxy hop the platform puts in
// front of the application, and only on the platform.
//
// The application listens on a loopback address behind the container's
// entry process, which forwards each request with headers it sets itself:
// X-Forwarded-For (the address the platform saw the request come from, last
// in the chain and the only entry vouched for), X-Forwarded-Proto,
// X-Forwarded-Host and X-Forwarded-Port (replaced on every request), with
// Forwarded and X-Real-IP removed.
//
// On the platform the middleware sets r.RemoteAddr to the client's IP
// address (no port, as other Go proxy middleware does), r.Host to the host
// the client asked for and r.URL.Scheme to its scheme, and records the
// whole [Client] for [ClientFrom]. Off the platform it returns next
// unchanged.
func Forwarded() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !OnPlatform() {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := forwardedClient(r)
			r = r.WithContext(context.WithValue(r.Context(), clientKey{}, c))
			r.RemoteAddr = c.Address
			r.Host = c.Host
			r.URL.Scheme = c.Protocol
			next.ServeHTTP(w, r)
		})
	}
}

func forwardedClient(r *http.Request) Client {
	c := Client{Protocol: "http"}
	if strings.EqualFold(lastEntry(r.Header.Values("X-Forwarded-Proto")), "https") {
		c.Protocol = "https"
	}
	c.Host = lastEntry(r.Header.Values("X-Forwarded-Host"))
	if c.Host == "" {
		c.Host = r.Host
	}
	c.Hostname = stripPort(c.Host)
	if port, err := strconv.Atoi(lastEntry(r.Header.Values("X-Forwarded-Port"))); err == nil && port > 0 && port < 65536 {
		c.Port = port
	}
	if ip := net.ParseIP(lastEntry(r.Header.Values("X-Forwarded-For"))); ip != nil {
		c.Address = ip.String()
	} else if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		c.Address = host
	} else {
		c.Address = r.RemoteAddr
	}
	return c
}

// lastEntry is the last comma-separated entry of a header's values.
func lastEntry(values []string) string {
	if len(values) == 0 {
		return ""
	}
	joined := values[len(values)-1]
	if i := strings.LastIndexByte(joined, ','); i >= 0 {
		joined = joined[i+1:]
	}
	return strings.TrimSpace(joined)
}

func stripPort(host string) string {
	if strings.HasPrefix(host, "[") {
		if end := strings.IndexByte(host, ']'); end >= 0 {
			return host[:end+1]
		}
		return host
	}
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		return host[:i]
	}
	return host
}
