package booxdns

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// upstreamTimeout bounds one exchange with one upstream.
const upstreamTimeout = 3 * time.Second

// resolvConfPath is where the host's system resolvers are read from when no
// upstream is configured.
var resolvConfPath = "/etc/resolv.conf"

// Upstream is one resolver queries are forwarded to: plain DNS (UDP, TCP on
// truncation) or DNS-over-TLS.
type Upstream struct {
	Addr       string
	TLS        bool
	ServerName string
}

// ParseUpstream accepts "host[:port]" (plain DNS, port 53) or
// "tls://host[:port]" (DNS-over-TLS, port 853, certificate checked against
// host).
func ParseUpstream(s string) (Upstream, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Upstream{}, errors.New("booxdns: empty upstream")
	}
	useTLS := false
	if rest, ok := strings.CutPrefix(s, "tls://"); ok {
		useTLS, s = true, rest
	} else if strings.Contains(s, "://") {
		return Upstream{}, fmt.Errorf("booxdns: upstream %q: only plain host:port or tls:// is supported", s)
	}
	defPort := "53"
	if useTLS {
		defPort = "853"
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		// No port given: a bare name, IPv4 or IPv6 address.
		host, port = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"), defPort
	}
	if host == "" || strings.ContainsAny(host, "/?#@ ") {
		return Upstream{}, fmt.Errorf("booxdns: upstream %q: invalid host", s)
	}
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return Upstream{}, fmt.Errorf("booxdns: upstream %q: invalid host", s)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return Upstream{}, fmt.Errorf("booxdns: upstream %q: invalid port", s)
	}
	u := Upstream{Addr: net.JoinHostPort(host, port), TLS: useTLS}
	if useTLS {
		u.ServerName = host
	}
	return u, nil
}

// systemUpstreams reads the host's resolvers from resolv.conf.
func systemUpstreams() ([]Upstream, error) {
	cc, err := dns.ClientConfigFromFile(resolvConfPath)
	if err != nil {
		return nil, fmt.Errorf("booxdns: reading system resolvers: %w", err)
	}
	port := cc.Port
	if port == "" {
		port = "53"
	}
	var out []Upstream
	for _, s := range cc.Servers {
		out = append(out, Upstream{Addr: net.JoinHostPort(s, port)})
	}
	if len(out) == 0 {
		return nil, errors.New("booxdns: no system resolvers found")
	}
	return out, nil
}

// exchange sends m to u and returns its reply.
func exchange(ctx context.Context, m *dns.Msg, u Upstream) (*dns.Msg, error) {
	ctx, cancel := context.WithTimeout(ctx, upstreamTimeout)
	defer cancel()
	if u.TLS {
		c := &dns.Client{
			Net:       "tcp-tls",
			Timeout:   upstreamTimeout,
			TLSConfig: &tls.Config{ServerName: u.ServerName, MinVersion: tls.VersionTLS12},
		}
		resp, _, err := c.ExchangeContext(ctx, m, u.Addr)
		return resp, err
	}
	c := &dns.Client{Net: "udp", UDPSize: 4096, Timeout: upstreamTimeout}
	resp, _, err := c.ExchangeContext(ctx, m, u.Addr)
	if err == nil && resp.Truncated {
		tc := &dns.Client{Net: "tcp", Timeout: upstreamTimeout}
		resp, _, err = tc.ExchangeContext(ctx, m, u.Addr)
	}
	return resp, err
}
