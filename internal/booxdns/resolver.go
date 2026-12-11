// Package booxdns is a small forwarding DNS resolver that answers NXDOMAIN for
// BOOX names (configurable suffixes) unless a firmware or shop allowance is
// open for that exact name. It logs no queries; it only counts them.
//
// It never imports internal/boox: allowances come in as an Access function.
package booxdns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	// accessCacheTTL bounds how often the allowance lookup runs.
	accessCacheTTL = time.Second
	// accessTimeout bounds one allowance lookup.
	accessTimeout = 2 * time.Second
	// maxNames is how many distinct blocked names are counted individually;
	// the rest go to otherName.
	maxNames  = 256
	otherName = "other"
)

// Config holds the resolver settings. ListenAddr, CertFile and KeyFile are
// used by the DoT listener. Logger receives certificate reload warnings
// (slog.Default when nil).
type Config struct {
	Hostname, ListenAddr, CertFile, KeyFile    string
	Upstreams, Block, FirmwareAllow, ShopAllow []string
	Logger                                     *slog.Logger
}

// Access reports whether the firmware and shop allowances are open. An error
// keeps both closed.
type Access func(ctx context.Context) (firmware, shop bool, err error)

// NameCount is how often one blocked name was refused.
type NameCount struct {
	Name  string
	Count uint64
}

// Snapshot is the resolver's counters. Names is sorted by Count, descending.
type Snapshot struct {
	Hostname         string
	Queries, Blocked uint64
	Names            []NameCount
}

// Resolver answers DNS queries; see the package comment.
type Resolver struct {
	cfg       Config
	upstreams []Upstream
	block     []string
	firmware  map[string]bool
	shop      map[string]bool
	access    Access
	certs     *certReloader // set by New when CertFile or KeyFile is given

	// lastGood is the index of the upstream that answered last; forward
	// tries it first.
	lastGood atomic.Int32

	// Test seams.
	exchange func(ctx context.Context, m *dns.Msg, u Upstream) (*dns.Msg, error)
	now      func() time.Time

	accMu     sync.Mutex
	accAt     time.Time
	accCached bool
	accFw     bool
	accShop   bool

	mu      sync.Mutex
	queries uint64
	blocked uint64
	names   map[string]uint64
	other   uint64

	mQueries prometheus.Counter
	mBlocked prometheus.Counter
	mNames   *prometheus.CounterVec
}

// New builds a resolver. With no Upstreams it forwards to the host's system
// resolvers. A nil access keeps every allowance closed. A block list that
// normalises to nothing is an error, so the resolver never silently becomes a
// plain forwarder. When CertFile or KeyFile is set the certificate pair is
// loaded here, so a missing or invalid pair fails before anything listens.
func New(cfg Config, access Access) (*Resolver, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	r := &Resolver{
		cfg:      cfg,
		block:    normaliseList(cfg.Block),
		firmware: toSet(cfg.FirmwareAllow),
		shop:     toSet(cfg.ShopAllow),
		access:   access,
		exchange: exchange,
		now:      time.Now,
		names:    make(map[string]uint64),
		mQueries: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "alexandria_boox_dns_queries_total",
			Help: "DNS queries received by the BOOX resolver.",
		}),
		mBlocked: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "alexandria_boox_dns_blocked_total",
			Help: "DNS queries the BOOX resolver answered with NXDOMAIN.",
		}),
		mNames: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alexandria_boox_dns_blocked_names_total",
			Help: fmt.Sprintf("Blocked DNS queries per name (first %d names, then %q).", maxNames, otherName),
		}, []string{"name"}),
	}
	if len(r.block) == 0 {
		return nil, errors.New("booxdns: the block list is empty")
	}
	if len(cfg.Upstreams) == 0 {
		ups, err := systemUpstreams()
		if err != nil {
			return nil, err
		}
		r.upstreams = ups
	}
	for _, s := range cfg.Upstreams {
		u, err := ParseUpstream(s)
		if err != nil {
			return nil, err
		}
		r.upstreams = append(r.upstreams, u)
	}
	if cfg.CertFile != "" || cfg.KeyFile != "" {
		certs, err := newCertReloader(cfg.CertFile, cfg.KeyFile, cfg.Logger)
		if err != nil {
			return nil, err
		}
		r.certs = certs
	}
	return r, nil
}

// Hostname is the resolver's public name, shown to PowerSync.
func (r *Resolver) Hostname() string { return r.cfg.Hostname }

// ServeDNS implements dns.Handler.
func (r *Resolver) ServeDNS(w dns.ResponseWriter, q *dns.Msg) {
	resp := r.Answer(context.Background(), q)
	if _, udp := w.LocalAddr().(*net.UDPAddr); udp {
		size := dns.MinMsgSize
		if opt := q.IsEdns0(); opt != nil {
			size = int(opt.UDPSize())
		}
		resp.Truncate(size)
	}
	_ = w.WriteMsg(resp)
}

// Answer returns the reply to q: FORMERR for anything but one question,
// NXDOMAIN for a blocked name without an open allowance, otherwise the first
// upstream's reply (SERVFAIL when none answers).
func (r *Resolver) Answer(ctx context.Context, q *dns.Msg) *dns.Msg {
	r.mQueries.Inc()
	r.mu.Lock()
	r.queries++
	r.mu.Unlock()

	if len(q.Question) != 1 {
		return reply(q, dns.RcodeFormatError)
	}
	if q.Opcode != dns.OpcodeQuery {
		return reply(q, dns.RcodeNotImplemented)
	}
	name := normalise(q.Question[0].Name)
	if r.isBlocked(name) && !r.allowed(ctx, name) {
		r.countBlocked(name)
		return reply(q, dns.RcodeNameError)
	}
	return r.forward(ctx, q)
}

func reply(q *dns.Msg, rcode int) *dns.Msg {
	m := new(dns.Msg)
	m.SetRcode(q, rcode)
	m.RecursionAvailable = true
	return m
}

func (r *Resolver) isBlocked(name string) bool {
	for _, s := range r.block {
		if name == s || strings.HasSuffix(name, "."+s) {
			return true
		}
	}
	return false
}

// allowed reports whether name is on an allow list whose allowance is open.
// The lookup runs only for listed names and is cached for accessCacheTTL.
func (r *Resolver) allowed(ctx context.Context, name string) bool {
	onFw, onShop := r.firmware[name], r.shop[name]
	if !onFw && !onShop {
		return false
	}
	fw, shop := r.allowances(ctx)
	return (onFw && fw) || (onShop && shop)
}

func (r *Resolver) allowances(ctx context.Context) (fw, shop bool) {
	r.accMu.Lock()
	defer r.accMu.Unlock()
	now := r.now()
	if r.accCached && now.Sub(r.accAt) < accessCacheTTL && !now.Before(r.accAt) {
		return r.accFw, r.accShop
	}
	fw, shop = false, false
	if r.access != nil {
		actx, cancel := context.WithTimeout(ctx, accessTimeout)
		f, s, err := r.access(actx)
		cancel()
		if err == nil { // fail closed
			fw, shop = f, s
		}
	}
	r.accAt, r.accCached, r.accFw, r.accShop = now, true, fw, shop
	return fw, shop
}

func (r *Resolver) countBlocked(name string) {
	r.mBlocked.Inc()
	r.mu.Lock()
	r.blocked++
	label := name
	if _, ok := r.names[name]; ok || len(r.names) < maxNames {
		r.names[name]++
	} else {
		r.other++
		label = otherName
	}
	r.mu.Unlock()
	r.mNames.WithLabelValues(label).Inc()
}

// forward sends a copy of q to the upstream that answered last, then to the
// others in configured order, and returns the first reply, carrying q's Id.
// Remembering the last good upstream keeps a dead first upstream from
// costing a timeout on every query.
func (r *Resolver) forward(ctx context.Context, q *dns.Msg) *dns.Msg {
	first := int(r.lastGood.Load())
	if first >= len(r.upstreams) {
		first = 0
	}
	try := func(i int) *dns.Msg {
		m := q.Copy()
		m.Id = dns.Id()
		resp, err := r.exchange(ctx, m, r.upstreams[i])
		if err != nil || resp == nil {
			return nil
		}
		r.lastGood.Store(int32(i))
		resp.Id = q.Id
		return resp
	}
	if len(r.upstreams) > 0 {
		if resp := try(first); resp != nil {
			return resp
		}
	}
	for i := range r.upstreams {
		if i == first {
			continue
		}
		if resp := try(i); resp != nil {
			return resp
		}
	}
	return reply(q, dns.RcodeServerFailure)
}

// Snapshot returns the counters.
func (r *Resolver) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Snapshot{Hostname: r.cfg.Hostname, Queries: r.queries, Blocked: r.blocked}
	for n, c := range r.names {
		s.Names = append(s.Names, NameCount{Name: n, Count: c})
	}
	if r.other > 0 {
		s.Names = append(s.Names, NameCount{Name: otherName, Count: r.other})
	}
	sort.Slice(s.Names, func(i, j int) bool {
		if s.Names[i].Count != s.Names[j].Count {
			return s.Names[i].Count > s.Names[j].Count
		}
		return s.Names[i].Name < s.Names[j].Name
	})
	return s
}

// Collectors returns the resolver's metrics for the caller to register.
func (r *Resolver) Collectors() []prometheus.Collector {
	return []prometheus.Collector{r.mQueries, r.mBlocked, r.mNames}
}

// normalise lower-cases a DNS name and strips the trailing dot.
func normalise(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

func normaliseList(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimPrefix(normalise(s), "."); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func toSet(in []string) map[string]bool {
	set := make(map[string]bool)
	for _, s := range normaliseList(in) {
		set[s] = true
	}
	return set
}
