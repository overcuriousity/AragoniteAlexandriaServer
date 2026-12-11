package boox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jdkruzr/AragoniteAlexandriaServer/internal/booxdns"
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
	ctx := context.Background()
	for i := 0; i < 100; i++ {
		request(t, s, "GET", fmt.Sprintf("/api/v1/boox/data/p%d", i), nil, nil)
	}
	// Spread last_seen so p0 is the oldest, p99 the newest.
	if _, err := s.DB.ExecContext(ctx, `UPDATE boox_data_path SET last_seen = now() - interval '1 hour' + substring(path from 3)::int * interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	request(t, s, "GET", "/api/v1/boox/data/p0", nil, nil) // p0 is now the newest; p1 the oldest
	byPath := func() map[string]DataPath {
		t.Helper()
		rows, err := s.dataPaths(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 100 {
			t.Fatalf("%d rows, want 100", len(rows))
		}
		m := map[string]DataPath{}
		for _, r := range rows {
			m[r.Path] = r
		}
		return m
	}
	rows := byPath()
	if rows["/p0"].Hits != 2 {
		t.Fatal(rows["/p0"])
	}
	// A new path replaces the row seen longest ago.
	request(t, s, "GET", "/api/v1/boox/data/new", nil, nil)
	rows = byPath()
	if _, ok := rows["/new"]; !ok {
		t.Fatal("new path not recorded in a full table")
	}
	if _, ok := rows["/p1"]; ok {
		t.Fatal("oldest row /p1 not evicted")
	}
	if rows["/p0"].Hits != 2 || rows["/p2"].Hits != 1 {
		t.Fatal(rows["/p0"], rows["/p2"])
	}
	// Repeating a recorded path evicts nothing.
	request(t, s, "GET", "/api/v1/boox/data/new", nil, nil)
	rows = byPath()
	if rows["/new"].Hits != 2 || rows["/p2"].Hits != 1 {
		t.Fatal(rows["/new"], rows["/p2"])
	}
	for i := 0; i < 5; i++ {
		request(t, s, "GET", fmt.Sprintf("/api/v1/boox/data/more%d", i), nil, nil)
	}
	rows = byPath()
	for _, gone := range []string{"/p2", "/p3", "/p4", "/p5", "/p6"} {
		if _, ok := rows[gone]; ok {
			t.Fatalf("%s survived; the oldest rows go first", gone)
		}
	}
	s2 := testService(t)
	request(t, s2, "GET", "/api/v1/boox/data/"+strings.Repeat("a", 300), nil, nil)
	list, _ := s2.dataPaths(context.Background())
	if len(list) != 1 || len(list[0].Path) != 200 {
		t.Fatal(list)
	}
	if w := request(t, s2, "ELEVENCHARS", "/api/v1/boox/data/m", nil, nil); w.Code != http.StatusNotFound {
		t.Fatal(w.Code)
	}
	list, _ = s2.dataPaths(context.Background())
	if len(list) != 1 {
		t.Fatal(list)
	}
}

func accessPut(t *testing.T, s Service, p map[string]any, body any) *httptest.ResponseRecorder {
	t.Helper()
	return request(t, s, "PUT", "/api/v1/boox/device/access", body, map[string]string{"Authorization": "Bearer " + p["companionToken"].(string)})
}

func wantAccess(t *testing.T, s Service, fw, shop bool) {
	t.Helper()
	f, sh, err := ActiveAccess(context.Background(), s.DB)
	if err != nil || f != fw || sh != shop {
		t.Fatalf("ActiveAccess = %v %v %v, want %v %v", f, sh, err, fw, shop)
	}
}

func TestDeviceAccessUpdatesOnlyGivenFields(t *testing.T) {
	s := testService(t)
	a := enrollTest(t, s, uuid.NewString())
	b := enrollTest(t, s, uuid.NewString())
	wantAccess(t, s, false, false)
	check := func(w *httptest.ResponseRecorder, fw, shop bool) {
		t.Helper()
		var got map[string]bool
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 2 || got["firmware"] != fw || got["shop"] != shop {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	check(accessPut(t, s, a, map[string]any{"firmware": true}), true, false)
	check(accessPut(t, s, a, map[string]any{"shop": true}), true, true)
	wantAccess(t, s, true, true)
	check(accessPut(t, s, b, map[string]any{"firmware": false}), false, false)
	wantAccess(t, s, true, true)
}

func TestDeviceAccessRejectsBadRequests(t *testing.T) {
	s := testService(t)
	a := enrollTest(t, s, uuid.NewString())
	if w := request(t, s, "PUT", "/api/v1/boox/device/access", map[string]any{"firmware": true}, nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request(t, s, "GET", "/api/v1/boox/device/access", nil, map[string]string{"Authorization": "Bearer " + a["companionToken"].(string)}); w.Code != 501 {
		t.Fatal(w.Code)
	}
	for _, body := range []string{`{}`, `{"firmware":"yes"}`, `{"other":true}`} {
		if w := accessPut(t, s, a, []byte(body)); w.Code != 400 {
			t.Fatal(body, w.Code)
		}
	}
	wantAccess(t, s, false, false)
	native := signinTest(t, s, a, "synthetic-device-1")
	if w := request(t, s, "PUT", "/api/v1/boox/device/access", map[string]any{"firmware": true}, map[string]string{"Authorization": "Bearer " + native}); w.Code != 401 {
		t.Fatal(w.Code)
	}
}

func TestRevokeAndReenrollCloseAllowances(t *testing.T) {
	s := testService(t)
	both := map[string]any{"firmware": true, "shop": true}
	a := enrollTest(t, s, uuid.NewString())
	if w := accessPut(t, s, a, both); w.Code != 200 {
		t.Fatal(w.Code)
	}
	wantAccess(t, s, true, true)
	if err := s.revoke(context.Background(), a["deviceId"].(string)); err != nil {
		t.Fatal(err)
	}
	wantAccess(t, s, false, false)
	var fw, shop bool
	if err := s.DB.QueryRowContext(context.Background(), `SELECT allow_firmware,allow_shop FROM boox_device WHERE id=$1`, a["deviceId"]).Scan(&fw, &shop); err != nil || fw || shop {
		t.Fatal(fw, shop, err)
	}

	instB := uuid.NewString()
	b := enrollTest(t, s, instB)
	if w := accessPut(t, s, b, both); w.Code != 200 {
		t.Fatal(w.Code)
	}
	wantAccess(t, s, true, true)
	enrollTest(t, s, instB)
	wantAccess(t, s, false, false)

	c := enrollTest(t, s, uuid.NewString())
	if w := accessPut(t, s, c, both); w.Code != 200 {
		t.Fatal(w.Code)
	}
	wantAccess(t, s, true, true)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/v1/boox/admin/revoke", strings.NewReader(`{"deviceId":"`+c["deviceId"].(string)+`"}`))
	r.Header.Set("Origin", s.Config.PublicURL)
	s.Admin(w, r)
	if w.Code != 200 && w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	wantAccess(t, s, false, false)
}

func TestDevicesShowsPrivacyFacts(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	p := enrollTest(t, s, uuid.NewString())
	enrollTest(t, s, uuid.NewString())
	if w := accessPut(t, s, p, map[string]any{"firmware": true}); w.Code != 200 {
		t.Fatal(w.Code)
	}
	request(t, s, "GET", "/api/v1/boox/data/api/firmware/update", nil, nil)
	got, err := s.Devices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Privacy.FirmwareOpen || got.Privacy.ShopOpen {
		t.Fatalf("%+v", got.Privacy)
	}
	var withFw int
	for _, d := range got.Devices {
		if d.AllowFirmware {
			withFw++
		}
		if d.AllowShop {
			t.Fatal("shop flag")
		}
	}
	if withFw != 1 {
		t.Fatal(withFw)
	}
	if len(got.Privacy.DataPaths) != 1 || got.Privacy.DataPaths[0].Path != "/api/firmware/update" || got.Privacy.DataPaths[0].Hits != 1 {
		t.Fatalf("%+v", got.Privacy.DataPaths)
	}
	if got.Privacy.Resolver != nil {
		t.Fatal("resolver without s.Resolver")
	}
	r, err := booxdns.New(booxdns.Config{Hostname: "dns.example.test", Upstreams: []string{"9.9.9.9"}, Block: []string{"boox.com"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Resolver = r
	got, err = s.Devices(ctx)
	if err != nil || got.Privacy.Resolver == nil || got.Privacy.Resolver.Hostname != "dns.example.test" {
		t.Fatalf("%+v %v", got.Privacy.Resolver, err)
	}
}
