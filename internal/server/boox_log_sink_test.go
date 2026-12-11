package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type failingReader struct {
	t     *testing.T
	reads int
}

func (f *failingReader) Read([]byte) (int, error) {
	f.reads++
	f.t.Error("the log sink read the request body")
	return 0, nil
}

func TestBOOXLogSinkDiscards(t *testing.T) {
	g := newGateway(nil, "", "", time.Second, nil, slog.Default(), http.NotFoundHandler())
	body := &failingReader{t: t}
	for _, c := range []struct {
		method, target string
		body           bool
	}{
		{"POST", "/api/v1/boox/log-sink/upload?x=1", true},
		{"GET", "/api/v1/boox/log-sink", false},
		{"PUT", "/api/v1/boox/log-sink/a/b", true},
	} {
		var r *http.Request
		if c.body {
			r = httptest.NewRequest(c.method, c.target, body)
		} else {
			r = httptest.NewRequest(c.method, c.target, nil)
		}
		w := httptest.NewRecorder()
		g.main.Handler.ServeHTTP(w, r)
		if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Errorf("%s %s: %d %q", c.method, c.target, w.Code, w.Body.String())
		}
	}
	if body.reads != 0 {
		t.Errorf("body read %d times", body.reads)
	}
	families, err := g.registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, f := range families {
		if f.GetName() != "alexandria_http_requests_total" {
			continue
		}
		for _, m := range f.Metric {
			for _, l := range m.Label {
				v := l.GetValue()
				if strings.Contains(v, "upload") || strings.Contains(v, "x=1") {
					t.Errorf("label %s=%q leaks request detail", l.GetName(), v)
				}
				if l.GetName() == "route" {
					seen++
					if v != "/api/v1/boox/log-sink/" && v != "/api/v1/boox/log-sink" {
						t.Errorf("route label %q", v)
					}
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("no route labels recorded")
	}
}
