package booxdns

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/miekg/dns"
)

const (
	// certCheckInterval is how often the certificate files are checked for change.
	certCheckInterval = 60 * time.Second
	// shutdownTimeout bounds draining open DoT connections on cancel.
	shutdownTimeout = 5 * time.Second
)

// listening is a test seam: it learns the DoT listener's bound address.
var listening = func(net.Addr) {}

// Run serves DNS-over-TLS on the configured ListenAddr until ctx is
// cancelled, then returns nil. The certificate pair was loaded by New;
// without one Run fails at once. Later the pair is reloaded when the files
// change.
func (r *Resolver) Run(ctx context.Context) error {
	certs := r.certs
	if certs == nil {
		return errors.New("booxdns: no certificate configured")
	}
	addr := r.cfg.ListenAddr
	if addr == "" {
		addr = ":853"
	}
	ln, err := tls.Listen("tcp", addr, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certs.GetCertificate})
	if err != nil {
		return fmt.Errorf("booxdns: listen %s: %w", addr, err)
	}
	started := make(chan struct{})
	srv := &dns.Server{Listener: ln, Net: "tcp-tls", Handler: r, NotifyStartedFunc: func() { close(started) }}
	served := make(chan error, 1)
	go func() { served <- srv.ActivateAndServe() }()
	// Shutdown before the server started would fail and leave it running.
	select {
	case <-started:
	case err := <-served:
		_ = ln.Close()
		return fmt.Errorf("booxdns: serve: %w", err)
	}
	listening(ln.Addr())
	select {
	case err := <-served:
		_ = ln.Close()
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("booxdns: serve: %w", err)
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = srv.ShutdownContext(sctx)
		<-served
		return nil
	}
}

// certReloader serves a certificate pair and reloads it, at most once per
// certCheckInterval, when either file's mtime changed. A failed reload keeps
// the last good pair and retries at the next check.
type certReloader struct {
	certFile, keyFile string
	logger            *slog.Logger
	now               func() time.Time

	mu              sync.Mutex
	cert            *tls.Certificate
	certMod, keyMod time.Time
	checked         time.Time
}

func newCertReloader(certFile, keyFile string, logger *slog.Logger) (*certReloader, error) {
	c := &certReloader{certFile: certFile, keyFile: keyFile, logger: logger, now: time.Now}
	certMod, keyMod, err := c.mtimes()
	if err != nil {
		return nil, fmt.Errorf("booxdns: certificate: %w", err)
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("booxdns: certificate: %w", err)
	}
	c.cert, c.certMod, c.keyMod, c.checked = &cert, certMod, keyMod, c.now()
	return c, nil
}

func (c *certReloader) mtimes() (certMod, keyMod time.Time, err error) {
	ci, err := os.Stat(c.certFile)
	if err != nil {
		return
	}
	ki, err := os.Stat(c.keyFile)
	if err != nil {
		return
	}
	return ci.ModTime(), ki.ModTime(), nil
}

// GetCertificate implements tls.Config.GetCertificate.
func (c *certReloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if now.Sub(c.checked) < certCheckInterval && !now.Before(c.checked) {
		return c.cert, nil
	}
	c.checked = now
	certMod, keyMod, err := c.mtimes()
	if err != nil {
		c.logger.Warn("BOOX resolver certificate reload failed", "error_code", "certificate_unreadable")
		return c.cert, nil
	}
	if certMod.Equal(c.certMod) && keyMod.Equal(c.keyMod) {
		return c.cert, nil
	}
	cert, err := tls.LoadX509KeyPair(c.certFile, c.keyFile)
	if err != nil {
		c.logger.Warn("BOOX resolver certificate reload failed", "error_code", "certificate_invalid")
		return c.cert, nil
	}
	c.cert, c.certMod, c.keyMod = &cert, certMod, keyMod
	return c.cert, nil
}
