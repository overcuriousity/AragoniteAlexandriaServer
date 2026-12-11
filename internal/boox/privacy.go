package boox

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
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

// dataHost stands in for BOOX's data host: every request gets 404. Only the
// method and path are recorded (never the query, body or client address).
func (s Service) dataHost(w http.ResponseWriter, r *http.Request) {
	s.recordDataPath(r.Context(), r.Method, strings.TrimPrefix(r.URL.Path, dataHostPath))
	reply(w, 404, map[string]any{"code": -1, "result_code": -1, "error": "Not Found"})
}

// recordDataPath is best effort; failures never change the answer.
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
	_, _ = s.DB.ExecContext(ctx, `INSERT INTO boox_data_path(method,path) SELECT $1,$2 WHERE (SELECT count(*) FROM boox_data_path) < $3 ON CONFLICT DO NOTHING`, method, path, maxDataPaths)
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
