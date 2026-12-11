package booxdns

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// writeCert writes a synthetic self-signed certificate for host with the given
// serial to certFile and keyFile and returns it.
func writeCert(t *testing.T, certFile, keyFile, host string, serial int64) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: host},
		DNSNames:              []string{host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func TestDoTEndToEnd(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	ca := writeCert(t, certFile, keyFile, "resolver.test", 1)
	up := startUpstream(t)
	r := newResolver(t, Config{Hostname: "resolver.test", ListenAddr: "127.0.0.1:0", CertFile: certFile, KeyFile: keyFile,
		Upstreams: []string{up.addr}, Block: []string{"boox.com"}}, nil)

	bound := make(chan net.Addr, 1)
	listening = func(a net.Addr) { bound <- a }
	t.Cleanup(func() { listening = func(net.Addr) {} })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	var addr string
	select {
	case a := <-bound:
		addr = a.String()
	case err := <-done:
		t.Fatalf("Run returned early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("listener never started")
	}

	pool := x509.NewCertPool()
	pool.AddCert(ca)
	c := &dns.Client{Net: "tcp-tls", Timeout: 5 * time.Second, TLSConfig: &tls.Config{RootCAs: pool, ServerName: "resolver.test"}}
	resp, _, err := c.Exchange(query("en-lon.boox.com.", dns.TypeA), addr)
	if err != nil || resp.Rcode != dns.RcodeNameError {
		t.Fatalf("blocked name over DoT: %v %v", resp, err)
	}
	resp, _, err = c.Exchange(query("example.org.", dns.TypeA), addr)
	if err != nil || resp.Rcode != dns.RcodeSuccess || len(resp.Answer) != 1 || resp.Answer[0].(*dns.A).A.String() != "192.0.2.1" {
		t.Fatalf("forwarded name over DoT: %v %v", resp, err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run after cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

// A missing or invalid pair fails in New, before anything listens.
func TestNewFailsWithoutValidCertificate(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	cfg := Config{Hostname: "resolver.test", ListenAddr: "127.0.0.1:0", CertFile: certFile, KeyFile: keyFile,
		Upstreams: []string{"127.0.0.1:1"}, Block: []string{"boox.com"}}
	if _, err := New(cfg, nil); err == nil {
		t.Fatal("New accepted missing certificate files")
	}
	if err := os.WriteFile(certFile, []byte("not pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, []byte("not pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, nil); err == nil {
		t.Fatal("New accepted an invalid certificate pair")
	}
	cfg.CertFile, cfg.KeyFile = "", ""
	r := newResolver(t, cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Run(ctx); err == nil {
		t.Fatal("Run started without a certificate")
	}
}

// presentedSerial does one TLS handshake against cfg and returns the serial
// of the certificate the server presented.
func presentedSerial(t *testing.T, cfg *tls.Config) int64 {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = tls.Server(a, cfg).Handshake()
	}()
	cl := tls.Client(b, &tls.Config{InsecureSkipVerify: true, ServerName: "resolver.test"})
	if err := cl.Handshake(); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	serial := cl.ConnectionState().PeerCertificates[0].SerialNumber.Int64()
	// Close the pipe, not the TLS conn: the server may still be writing
	// session tickets that nobody reads.
	_ = b.Close()
	wg.Wait()
	return serial
}

func TestCertificateReload(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	writeCert(t, certFile, keyFile, "resolver.test", 1)
	var logs bytes.Buffer
	cr, err := newCertReloader(certFile, keyFile, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	// The clock starts at the reloader's own check, so the first handshakes
	// are inside the check interval.
	clock := cr.checked
	cr.now = func() time.Time { return clock }
	cfg := &tls.Config{GetCertificate: cr.GetCertificate}
	if s := presentedSerial(t, cfg); s != 1 {
		t.Fatalf("initial serial %d", s)
	}

	writeCert(t, certFile, keyFile, "resolver.test", 2)
	later := time.Now().Add(2 * time.Second)
	for _, f := range []string{certFile, keyFile} {
		if err := os.Chtimes(f, later, later); err != nil {
			t.Fatal(err)
		}
	}
	if s := presentedSerial(t, cfg); s != 1 {
		t.Fatalf("reloaded before the check interval: serial %d", s)
	}
	clock = clock.Add(61 * time.Second)
	if s := presentedSerial(t, cfg); s != 2 {
		t.Fatalf("after reload serial %d, want 2", s)
	}

	// Corrupt files: the last good pair keeps being served.
	for _, f := range []string{certFile, keyFile} {
		if err := os.WriteFile(f, []byte("not pem"), 0o600); err != nil {
			t.Fatal(err)
		}
		evenLater := time.Now().Add(4 * time.Second)
		if err := os.Chtimes(f, evenLater, evenLater); err != nil {
			t.Fatal(err)
		}
	}
	clock = clock.Add(61 * time.Second)
	if s := presentedSerial(t, cfg); s != 2 {
		t.Fatalf("after corrupt files serial %d, want 2", s)
	}
	if got := logs.String(); !strings.Contains(got, "error_code=certificate_invalid") || strings.Contains(got, "not pem") {
		t.Fatalf("reload warning not on the configured logger: %q", got)
	}
}
