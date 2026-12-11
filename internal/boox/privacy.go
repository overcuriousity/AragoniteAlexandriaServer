package boox

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jdkruzr/AragoniteAlexandriaServer/internal/alexandria/web"
)

const (
	maxDataPaths     = 100
	maxDataPathBytes = 200
	maxDataMethod    = 10
)

// DataPath is one method and path tablets asked for on the data host.
type DataPath struct {
	Method, Path string
	Hits         int64
	LastSeen     time.Time
}

func isDataHost(p string) bool {
	return p == dataHostPath || strings.HasPrefix(p, dataHostPath+"/")
}

// dataHost stands in for BOOX's data host: every request gets 404, except the
// cloud-storage certificate list (see cloudCertificates), which the Library's
// WebDAV and other cloud accounts need. Only the method and path are recorded
// (never the query, body or client address).
func (s Service) dataHost(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, dataHostPath)
	s.recordDataPath(r.Context(), r.Method, p)
	if r.Method == http.MethodGet && p == cloudCertificatesPath {
		if v, ok := cloudCertificates(r.URL.Query().Get("name")); ok {
			reply(w, 200, v)
			return
		}
	}
	reply(w, 404, map[string]any{"code": -1, "result_code": -1, "error": "Not Found"})
}

// recordDataPath is best effort; failures never change the answer. The
// table holds at most maxDataPaths rows (concurrent inserts may overshoot
// briefly); a new path replaces the row with the oldest last_seen.
func (s Service) recordDataPath(ctx context.Context, method, path string) {
	if len(method) < 1 || len(method) > maxDataMethod || s.DB == nil {
		return
	}
	if len(path) > maxDataPathBytes {
		path = path[:maxDataPathBytes]
		for !utf8.ValidString(path) {
			path = path[:len(path)-1]
		}
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE boox_data_path SET hits=hits+1,last_seen=now() WHERE method=$1 AND path=$2`, method, path)
	if err != nil {
		return
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return
	}
	// A full table makes room by dropping the row seen longest ago, so junk
	// requests can't keep later paths out for good.
	_, _ = s.DB.ExecContext(ctx, `WITH evicted AS (
  DELETE FROM boox_data_path WHERE (method,path) IN (
    SELECT method,path FROM boox_data_path ORDER BY last_seen, method, path
    LIMIT greatest((SELECT count(*) FROM boox_data_path) - $3 + 1, 0))
  AND NOT EXISTS (SELECT 1 FROM boox_data_path WHERE method=$1 AND path=$2)
  RETURNING 1)
INSERT INTO boox_data_path(method,path) VALUES ($1,$2) ON CONFLICT DO NOTHING`, method, path, maxDataPaths)
}

func (s Service) dataPaths(ctx context.Context) ([]DataPath, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT method,path,hits,last_seen FROM boox_data_path ORDER BY last_seen DESC, method, path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DataPath
	for rows.Next() {
		var d DataPath
		if err := rows.Scan(&d.Method, &d.Path, &d.Hits, &d.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ActiveAccess reports whether any active device (not revoked, current
// generation) has the firmware or shop allowance open.
func ActiveAccess(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (firmware, shop bool, err error) {
	err = db.QueryRowContext(ctx, `SELECT coalesce(bool_or(d.allow_firmware),false), coalesce(bool_or(d.allow_shop),false) FROM boox_device d JOIN sync_library_generation g ON g.generation=d.generation WHERE g.id=1 AND NOT d.revoked`).Scan(&firmware, &shop)
	return
}

// deviceAccess sets this device's firmware and shop allowances; omitted
// fields stay as they are.
func (s Service) deviceAccess(w http.ResponseWriter, r *http.Request, d device) {
	var input struct {
		Firmware *bool `json:"firmware"`
		Shop     *bool `json:"shop"`
	}
	if decode(r, &input) != nil || (input.Firmware == nil && input.Shop == nil) {
		reply(w, 400, map[string]string{"error": "invalid access"})
		return
	}
	var fw, shop bool
	e := s.DB.QueryRowContext(r.Context(), `UPDATE boox_device SET allow_firmware=coalesce($2,allow_firmware), allow_shop=coalesce($3,allow_shop) WHERE id=$1 AND NOT revoked RETURNING allow_firmware, allow_shop`, d.ID, input.Firmware, input.Shop).Scan(&fw, &shop)
	if errors.Is(e, sql.ErrNoRows) {
		e = errAuth
	}
	if e != nil {
		s.failure(w, "deviceAccess", e)
		return
	}
	reply(w, 200, map[string]bool{"firmware": fw, "shop": shop})
}

// privacyFacts gathers what Settings → Devices shows about BOOX traffic.
func (s Service) privacyFacts(ctx context.Context) (web.BOOXPrivacy, error) {
	var out web.BOOXPrivacy
	var err error
	if out.FirmwareOpen, out.ShopOpen, err = ActiveAccess(ctx, s.DB); err != nil {
		return out, err
	}
	paths, err := s.dataPaths(ctx)
	if err != nil {
		return out, err
	}
	for _, p := range paths {
		out.DataPaths = append(out.DataPaths, web.BOOXDataPath{Method: p.Method, Path: p.Path, Hits: p.Hits, LastSeen: p.LastSeen})
	}
	if s.Resolver != nil {
		snap := s.Resolver.Snapshot()
		f := &web.BOOXResolverFacts{Hostname: snap.Hostname, Queries: int64(snap.Queries), Blocked: int64(snap.Blocked)}
		for _, n := range snap.Names {
			f.Names = append(f.Names, web.BOOXNameCount{Name: n.Name, Count: int64(n.Count)})
		}
		out.Resolver = f
	}
	return out, nil
}
