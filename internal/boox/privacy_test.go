package boox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDataHostAnswers404AndRecordsPathOnly(t *testing.T) {
	s := testService(t)
	if w := request(t, s, "GET", "/api/v1/boox/data/api/firmware/update?mac=aa:bb", nil, nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if w := request(t, s, "POST", "/api/v1/boox/data/api/deviceconfigs/query", []byte(`{"secret":"x"}`), nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	rows, err := s.dataPaths(context.Background())
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	got := map[string]DataPath{}
	for _, r := range rows {
		got[r.Method+" "+r.Path] = r
		if strings.Contains(r.Path, "?") || strings.Contains(r.Path, "mac") {
			t.Fatal(r.Path)
		}
	}
	if got["GET /api/firmware/update"].Hits != 1 || got["POST /api/deviceconfigs/query"].Hits != 1 {
		t.Fatal(got)
	}
	request(t, s, "GET", "/api/v1/boox/data/api/firmware/update", nil, nil)
	rows, _ = s.dataPaths(context.Background())
	for _, r := range rows {
		if r.Method == "GET" && r.Hits != 2 {
			t.Fatal(r)
		}
	}
	req := httptest.NewRequest("GET", "/api/v1/boox/data/x", nil)
	if !(Service{}).Owns(req) || !RequiresWrite(req) {
		t.Fatal("data host must be owned and need a write connection")
	}
}

func TestDataPathsAreBounded(t *testing.T) {
	s := testService(t)
	for i := 0; i < 105; i++ {
		request(t, s, "GET", fmt.Sprintf("/api/v1/boox/data/p%d", i), nil, nil)
	}
	rows, err := s.dataPaths(context.Background())
	if err != nil || len(rows) != 100 {
		t.Fatal(len(rows), err)
	}
	request(t, s, "GET", "/api/v1/boox/data/p0", nil, nil)
	rows, _ = s.dataPaths(context.Background())
	for _, r := range rows {
		if r.Path == "/p0" && r.Hits != 2 {
			t.Fatal(r)
		}
	}
	s2 := testService(t)
	request(t, s2, "GET", "/api/v1/boox/data/"+strings.Repeat("a", 300), nil, nil)
	rows, _ = s2.dataPaths(context.Background())
	if len(rows) != 1 || len(rows[0].Path) != 200 {
		t.Fatal(rows)
	}
	if w := request(t, s2, "ELEVENCHARS", "/api/v1/boox/data/m", nil, nil); w.Code != http.StatusNotFound {
		t.Fatal(w.Code)
	}
	rows, _ = s2.dataPaths(context.Background())
	if len(rows) != 1 {
		t.Fatal(rows)
	}
}
