package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdkruzr/AragoniteAlexandriaServer/internal/testenv"
)

func TestSettingsDevicesRendersBOOXPrivacy(t *testing.T) {
	facts := BOOXDevices{
		Devices: []BOOXDevice{
			{ID: "dev-fw-1", Model: "Synthetic Tab", AllowFirmware: true},
			{ID: "dev-plain-2", Model: "Quiet Tab"},
			{ID: "dev-shop-3", Model: "Shopper Tab", AllowShop: true},
		},
		Privacy: BOOXPrivacy{
			FirmwareOpen: true, ShopOpen: true,
			DataPaths: []BOOXDataPath{{Method: "GET", Path: "/api/firmware/update", Hits: 3, LastSeen: time.Now()}},
			Resolver: &BOOXResolverFacts{Hostname: "dns.example.test", Queries: 12345, Blocked: 1,
				Names: []BOOXNameCount{{Name: "en-lon.boox.com", Count: 1}}},
		},
	}
	conn := testenv.Request(t, testenv.Database(t).DB)
	h := Handler(Deps{DB: conn, Status: Status{NativeBOOX: true}, BOOXDevices: func(context.Context) (BOOXDevices, error) { return facts, nil }})
	get := func(lang string) string {
		r := httptest.NewRequest("GET", "/settings/devices", nil)
		r.Header.Set("Accept-Language", lang)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(lang, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	en := get("en")
	// The allowance rows name the devices behind them (the device list above
	// also shows every ID, so look only inside the privacy panel).
	panel := en[strings.Index(en, `id="boox-privacy"`):]
	if !strings.Contains(panel, "dev-fw-1") || !strings.Contains(panel, "dev-shop-3") || strings.Contains(panel, "dev-plain-2") {
		t.Error("privacy panel does not list the devices behind each allowance")
	}
	for _, want := range []string{"BOOX privacy", "dev-fw-1", "dev-shop-3", "dns.example.test", "12,345 queries", "1 blocked", "en-lon.boox.com", "/api/firmware/update"} {
		if !strings.Contains(en, want) {
			t.Errorf("en: missing %q", want)
		}
	}
	es := get("es")
	for _, want := range []string{"Privacidad de BOOX", "dev-fw-1", "12.345 consultas", "1 bloqueada", "Permitido"} {
		if !strings.Contains(es, want) {
			t.Errorf("es: missing %q", want)
		}
	}
	if strings.Contains(es, " queries") || strings.Contains(es, "Blocker resolver") {
		t.Error("es: untranslated English")
	}
}
