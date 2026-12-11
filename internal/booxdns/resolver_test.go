package booxdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// fakeUpstream is a plain DNS server on loopback that answers A 192.0.2.1 for
// every name and records the names it saw.
type fakeUpstream struct {
	addr string
	mu   sync.Mutex
	seen []string
}

func startUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := &fakeUpstream{addr: pc.LocalAddr().String()}
	started := make(chan struct{})
	srv := &dns.Server{PacketConn: pc, NotifyStartedFunc: func() { close(started) }, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		u.mu.Lock()
		for _, qq := range q.Question {
			u.seen = append(u.seen, strings.ToLower(qq.Name))
		}
		u.mu.Unlock()
		m := new(dns.Msg)
		m.SetReply(q)
		m.Answer = append(m.Answer, upstreamRR(q.Question[0].Name))
		_ = w.WriteMsg(m)
	})}
	go func() { _ = srv.ActivateAndServe() }()
	<-started
	t.Cleanup(func() { _ = srv.Shutdown() })
	return u
}

func upstreamRR(name string) dns.RR {
	return &dns.A{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.ParseIP("192.0.2.1").To4()}
}

func (u *fakeUpstream) saw(name string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, s := range u.seen {
		if s == strings.ToLower(name) {
			return true
		}
	}
	return false
}

// closedPort returns a loopback UDP address with nothing listening.
func closedPort(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := pc.LocalAddr().String()
	_ = pc.Close()
	return addr
}

func newResolver(t *testing.T, cfg Config, access Access) *Resolver {
	t.Helper()
	r, err := New(cfg, access)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func query(name string, qtype uint16) *dns.Msg {
	m := new(dns.Msg)
	m.SetQuestion(name, qtype)
	return m
}

func TestParseUpstream(t *testing.T) {
	ok := map[string]Upstream{
		"9.9.9.9:53":               {Addr: "9.9.9.9:53"},
		"9.9.9.9":                  {Addr: "9.9.9.9:53"},
		"[2620:fe::fe]:53":         {Addr: "[2620:fe::fe]:53"},
		"tls://dns.quad9.net":      {Addr: "dns.quad9.net:853", TLS: true, ServerName: "dns.quad9.net"},
		"tls://dns.quad9.net:8853": {Addr: "dns.quad9.net:8853", TLS: true, ServerName: "dns.quad9.net"},
	}
	for in, want := range ok {
		got, err := ParseUpstream(in)
		if err != nil || got != want {
			t.Errorf("ParseUpstream(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "https://x", "tls://", "9.9.9.9:99999"} {
		if got, err := ParseUpstream(in); err == nil {
			t.Errorf("ParseUpstream(%q) = %+v, want error", in, got)
		}
	}
}

func TestBlockedSuffixGetsNXDOMAIN(t *testing.T) {
	up := startUpstream(t)
	r := newResolver(t, Config{Upstreams: []string{up.addr}, Block: []string{"boox.com"}}, nil)
	ctx := context.Background()
	for _, name := range []string{"en-lon.boox.com.", "BOOX.COM.", "x.y.Boox.Com."} {
		for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA, dns.TypeTXT} {
			q := query(name, qt)
			resp := r.Answer(ctx, q)
			if resp.Rcode != dns.RcodeNameError {
				t.Errorf("%s/%d: rcode %d, want NXDOMAIN", name, qt, resp.Rcode)
			}
			if resp.Id != q.Id {
				t.Errorf("%s: id %d, want %d", name, resp.Id, q.Id)
			}
			if len(resp.Question) != 1 || resp.Question[0] != q.Question[0] {
				t.Errorf("%s: question not echoed: %+v", name, resp.Question)
			}
			if up.saw(name) {
				t.Errorf("%s reached upstream", name)
			}
		}
	}
	for _, name := range []string{"boox.com.evil.example.", "notboox.com."} {
		resp := r.Answer(ctx, query(name, dns.TypeA))
		if resp.Rcode != dns.RcodeSuccess || !up.saw(name) {
			t.Errorf("%s: rcode %d, forwarded %v; want forwarded", name, resp.Rcode, up.saw(name))
		}
	}
}

func TestAllowanceOpensOnlyListedNames(t *testing.T) {
	up := startUpstream(t)
	var mu sync.Mutex
	var fw, shop bool
	var accErr error
	access := func(context.Context) (bool, bool, error) {
		mu.Lock()
		defer mu.Unlock()
		return fw, shop, accErr
	}
	r := newResolver(t, Config{
		Upstreams:     []string{up.addr},
		Block:         []string{"boox.com"},
		FirmwareAllow: []string{"en-data.boox.com", "firmware.boox.com"},
		ShopAllow:     []string{"push.boox.com"},
	}, access)
	clock := time.Unix(1000, 0)
	r.now = func() time.Time { return clock }
	set := func(f, s bool, e error) {
		mu.Lock()
		fw, shop, accErr = f, s, e
		mu.Unlock()
		clock = clock.Add(2 * time.Second) // past the cache
	}
	names := []string{"en-data.boox.com.", "firmware.boox.com.", "push.boox.com.", "en-lon.boox.com."}
	check := func(stage string, forwarded map[string]bool) {
		t.Helper()
		for _, n := range names {
			resp := r.Answer(context.Background(), query(n, dns.TypeA))
			if forwarded[n] {
				if resp.Rcode != dns.RcodeSuccess || len(resp.Answer) != 1 {
					t.Errorf("%s: %s rcode %d, want forwarded", stage, n, resp.Rcode)
				}
			} else if resp.Rcode != dns.RcodeNameError {
				t.Errorf("%s: %s rcode %d, want NXDOMAIN", stage, n, resp.Rcode)
			}
		}
	}
	set(true, false, nil)
	check("firmware", map[string]bool{"en-data.boox.com.": true, "firmware.boox.com.": true})
	set(false, true, nil)
	check("shop", map[string]bool{"push.boox.com.": true})
	set(true, true, errors.New("db down"))
	check("error", map[string]bool{})
}

func TestAccessIsCachedOneSecond(t *testing.T) {
	up := startUpstream(t)
	var mu sync.Mutex
	calls := 0
	access := func(context.Context) (bool, bool, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return false, false, nil
	}
	r := newResolver(t, Config{
		Upstreams:     []string{up.addr},
		Block:         []string{"boox.com"},
		FirmwareAllow: []string{"en-data.boox.com"},
		ShopAllow:     []string{"push.boox.com"},
	}, access)
	clock := time.Unix(1000, 0)
	r.now = func() time.Time { return clock }
	count := func() int { mu.Lock(); defer mu.Unlock(); return calls }

	r.Answer(context.Background(), query("example.org.", dns.TypeA))
	r.Answer(context.Background(), query("en-lon.boox.com.", dns.TypeA))
	if c := count(); c != 0 {
		t.Fatalf("non-allow-list queries called access %d times", c)
	}
	r.Answer(context.Background(), query("en-data.boox.com.", dns.TypeA))
	r.Answer(context.Background(), query("push.boox.com.", dns.TypeA))
	if c := count(); c != 1 {
		t.Fatalf("access calls = %d, want 1", c)
	}
	clock = clock.Add(1100 * time.Millisecond)
	r.Answer(context.Background(), query("push.boox.com.", dns.TypeA))
	if c := count(); c != 2 {
		t.Fatalf("access calls = %d, want 2", c)
	}
}

func TestForwardPassesAnswerThrough(t *testing.T) {
	up := startUpstream(t)
	ctx := context.Background()

	r := newResolver(t, Config{Upstreams: []string{up.addr}, Block: []string{"boox.com"}}, nil)
	q := query("example.org.", dns.TypeA)
	resp := r.Answer(ctx, q)
	if resp.Rcode != dns.RcodeSuccess || resp.Id != q.Id {
		t.Fatalf("rcode %d id %d (want %d)", resp.Rcode, resp.Id, q.Id)
	}
	if len(resp.Answer) != 1 || resp.Answer[0].String() != upstreamRR("example.org.").String() {
		t.Fatalf("answer %v", resp.Answer)
	}

	r2 := newResolver(t, Config{Upstreams: []string{closedPort(t), up.addr}, Block: []string{"boox.com"}}, nil)
	resp = r2.Answer(ctx, query("second.example.", dns.TypeA))
	if resp.Rcode != dns.RcodeSuccess || len(resp.Answer) != 1 {
		t.Fatalf("fallback: rcode %d answer %v", resp.Rcode, resp.Answer)
	}

	r3 := newResolver(t, Config{Upstreams: []string{closedPort(t), closedPort(t)}, Block: []string{"boox.com"}}, nil)
	q = query("dead.example.", dns.TypeA)
	resp = r3.Answer(ctx, q)
	if resp.Rcode != dns.RcodeServerFailure || resp.Id != q.Id {
		t.Fatalf("dead: rcode %d id %d", resp.Rcode, resp.Id)
	}
}

func TestMalformedQueries(t *testing.T) {
	r := newResolver(t, Config{Upstreams: []string{"127.0.0.1:1"}, Block: []string{"boox.com"}}, nil)
	r.exchange = func(context.Context, *dns.Msg, Upstream) (*dns.Msg, error) {
		t.Error("a malformed query reached the upstream")
		return nil, errors.New("unexpected")
	}
	empty := new(dns.Msg)
	empty.Id = 7
	two := query("a.example.", dns.TypeA)
	two.Question = append(two.Question, dns.Question{Name: "b.example.", Qtype: dns.TypeA, Qclass: dns.ClassINET})
	for i, q := range []*dns.Msg{empty, two} {
		resp := r.Answer(context.Background(), q)
		if resp.Rcode != dns.RcodeFormatError || resp.Id != q.Id {
			t.Errorf("case %d: rcode %d id %d", i, resp.Rcode, resp.Id)
		}
	}
	notify := query("example.org.", dns.TypeSOA)
	notify.Opcode = dns.OpcodeNotify
	if resp := r.Answer(context.Background(), notify); resp.Rcode != dns.RcodeNotImplemented || resp.Id != notify.Id {
		t.Errorf("NOTIFY: rcode %d id %d, want NOTIMP id %d", resp.Rcode, resp.Id, notify.Id)
	}
}

func TestEmptyBlockListIsRejected(t *testing.T) {
	for _, block := range [][]string{nil, {"."}, {" ", ""}, {" . ", ".."}} {
		if _, err := New(Config{Upstreams: []string{"127.0.0.1:1"}, Block: block}, nil); err == nil {
			t.Errorf("New with block %q succeeded", block)
		}
	}
	if _, err := New(Config{Upstreams: []string{"127.0.0.1:1"}, Block: []string{".", " .boox.com. "}}, nil); err != nil {
		t.Fatalf("a block list with one real suffix: %v", err)
	}
}

func TestFailoverRemembersLastGoodUpstream(t *testing.T) {
	r := newResolver(t, Config{Upstreams: []string{"192.0.2.10", "192.0.2.11", "192.0.2.12"}, Block: []string{"boox.com"}}, nil)
	var mu sync.Mutex
	var tried []string
	dead := map[string]bool{"192.0.2.10:53": true}
	r.exchange = func(_ context.Context, m *dns.Msg, u Upstream) (*dns.Msg, error) {
		mu.Lock()
		defer mu.Unlock()
		tried = append(tried, u.Addr)
		if dead[u.Addr] {
			return nil, errors.New("timeout")
		}
		resp := new(dns.Msg)
		resp.SetReply(m)
		return resp, nil
	}
	ask := func(want ...string) {
		t.Helper()
		mu.Lock()
		tried = nil
		mu.Unlock()
		q := query("example.org.", dns.TypeA)
		resp := r.Answer(context.Background(), q)
		mu.Lock()
		defer mu.Unlock()
		if resp.Rcode != dns.RcodeSuccess || resp.Id != q.Id {
			t.Fatalf("rcode %d id %d", resp.Rcode, resp.Id)
		}
		if strings.Join(tried, ",") != strings.Join(want, ",") {
			t.Fatalf("tried %v, want %v", tried, want)
		}
	}
	ask("192.0.2.10:53", "192.0.2.11:53")
	ask("192.0.2.11:53") // the dead first upstream is skipped now
	ask("192.0.2.11:53")
	mu.Lock()
	dead = map[string]bool{"192.0.2.11:53": true}
	mu.Unlock()
	ask("192.0.2.11:53", "192.0.2.10:53") // then the rest in configured order
	ask("192.0.2.10:53")
}

// TestTruncatedUDPRetriesOverTCP uses an upstream that answers UDP with TC
// set and no records, and TCP with the full answer, on the same port.
func TestTruncatedUDPRetriesOverTCP(t *testing.T) {
	var pc net.PacketConn
	var ln net.Listener
	for i := 0; i < 20 && pc == nil; i++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		if p, err := net.ListenPacket("udp", l.Addr().String()); err == nil {
			pc, ln = p, l
		} else {
			_ = l.Close()
		}
	}
	if pc == nil {
		t.Fatal("no port free for both UDP and TCP")
	}
	var mu sync.Mutex
	var udpSeen, tcpSeen int
	handler := func(tcp bool) dns.Handler {
		return dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
			m := new(dns.Msg)
			m.SetReply(q)
			mu.Lock()
			if tcp {
				tcpSeen++
				m.Answer = append(m.Answer, upstreamRR(q.Question[0].Name))
			} else {
				udpSeen++
				m.Truncated = true
			}
			mu.Unlock()
			_ = w.WriteMsg(m)
		})
	}
	for _, srv := range []*dns.Server{{PacketConn: pc, Handler: handler(false)}, {Listener: ln, Handler: handler(true)}} {
		started := make(chan struct{})
		srv.NotifyStartedFunc = func() { close(started) }
		go func() { _ = srv.ActivateAndServe() }()
		<-started
		t.Cleanup(func() { _ = srv.Shutdown() })
	}
	r := newResolver(t, Config{Upstreams: []string{ln.Addr().String()}, Block: []string{"boox.com"}}, nil)
	q := query("big.example.", dns.TypeA)
	resp := r.Answer(context.Background(), q)
	if resp.Rcode != dns.RcodeSuccess || resp.Truncated || len(resp.Answer) != 1 || resp.Id != q.Id {
		t.Fatalf("rcode %d tc %v answer %v id %d", resp.Rcode, resp.Truncated, resp.Answer, resp.Id)
	}
	mu.Lock()
	defer mu.Unlock()
	if udpSeen != 1 || tcpSeen != 1 {
		t.Fatalf("udp %d tcp %d, want 1 each", udpSeen, tcpSeen)
	}
}

func TestCountersAndBoundedNames(t *testing.T) {
	up := startUpstream(t)
	r := newResolver(t, Config{Upstreams: []string{up.addr}, Block: []string{"boox.com"}}, nil)
	ctx := context.Background()
	for _, n := range []string{"a.boox.com.", "a.boox.com.", "B.boox.com."} {
		r.Answer(ctx, query(n, dns.TypeA))
	}
	r.Answer(ctx, query("one.example.", dns.TypeA))
	r.Answer(ctx, query("two.example.", dns.TypeA))
	s := r.Snapshot()
	if s.Queries != 5 || s.Blocked != 3 {
		t.Fatalf("snapshot %+v", s)
	}
	if len(s.Names) != 2 || s.Names[0] != (NameCount{"a.boox.com", 2}) || s.Names[1] != (NameCount{"b.boox.com", 1}) {
		t.Fatalf("names %+v", s.Names)
	}

	r = newResolver(t, Config{Upstreams: []string{up.addr}, Block: []string{"boox.com"}}, nil)
	for i := 0; i < 300; i++ {
		r.Answer(ctx, query(fmt.Sprintf("r%d.boox.com.", i), dns.TypeA))
	}
	s = r.Snapshot()
	if len(s.Names) > 257 {
		t.Fatalf("%d names", len(s.Names))
	}
	var total, other uint64
	for _, nc := range s.Names {
		total += nc.Count
		if nc.Name == "other" {
			other = nc.Count
		}
		if strings.HasSuffix(nc.Name, ".") || nc.Name != strings.ToLower(nc.Name) {
			t.Errorf("name %q not normalised", nc.Name)
		}
	}
	if total != 300 || other != 300-256 {
		t.Fatalf("total %d other %d", total, other)
	}

	var vec prometheus.Collector
	for _, c := range r.Collectors() {
		ch := make(chan *prometheus.Desc, 4)
		c.Describe(ch)
		close(ch)
		for d := range ch {
			if strings.Contains(d.String(), `"alexandria_boox_dns_blocked_names_total"`) {
				vec = c
			}
		}
	}
	if vec == nil {
		t.Fatal("no alexandria_boox_dns_blocked_names_total collector")
	}
	if n := testutil.CollectAndCount(vec, "alexandria_boox_dns_blocked_names_total"); n > 257 {
		t.Fatalf("%d label values", n)
	}
	reg := prometheus.NewRegistry()
	reg.MustRegister(r.Collectors()...)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]float64{"alexandria_boox_dns_queries_total": 300, "alexandria_boox_dns_blocked_total": 300} {
		found := false
		for _, mf := range mfs {
			if mf.GetName() == name {
				found = true
				if got := mf.GetMetric()[0].GetCounter().GetValue(); got != want {
					t.Errorf("%s = %v, want %v", name, got, want)
				}
			}
		}
		if !found {
			t.Errorf("%s not gathered", name)
		}
	}
}

func TestNewWithNilAccessIsClosed(t *testing.T) {
	r := newResolver(t, Config{Hostname: "dns.example", Upstreams: []string{"127.0.0.1:1"}, Block: []string{"boox.com"}, FirmwareAllow: []string{"en-data.boox.com"}}, nil)
	if r.Hostname() != "dns.example" {
		t.Fatalf("hostname %q", r.Hostname())
	}
	if resp := r.Answer(context.Background(), query("en-data.boox.com.", dns.TypeA)); resp.Rcode != dns.RcodeNameError {
		t.Fatalf("rcode %d", resp.Rcode)
	}
}
