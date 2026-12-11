package config

import (
	"reflect"
	"testing"
)

func TestRetiredEnvironmentFailsClearly(t *testing.T) {
	t.Setenv("LOOM_DATABASE_URL", "old")
	t.Setenv("ALEXANDRIA_DATABASE_URL", "new")
	if _, err := Load(); err == nil {
		t.Fatal("old configuration silently accepted")
	}
}

func TestLoadRequiresDatabase(t *testing.T) {
	t.Setenv("ALEXANDRIA_DATABASE_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected missing database URL to fail")
	}
}

func TestLoadEconomicalDefaults(t *testing.T) {
	t.Setenv("ALEXANDRIA_DATABASE_URL", "postgres://alexandria:test@db/alexandria")
	t.Setenv("ALEXANDRIA_ROLE", "worker")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Role != RoleWorker || cfg.ObjectBucket != "aragonite-alexandria-server" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestMaxConnectionsDefaultsAndRejectsNonsense(t *testing.T) {
	t.Setenv("ALEXANDRIA_DATABASE_URL", "postgres://alexandria:test@db/alexandria")
	cfg, err := Load()
	if err != nil || cfg.MaxConnections != 16 {
		t.Fatalf("default pool: %+v %v", cfg.MaxConnections, err)
	}
	for _, bad := range []string{"0", "65", "many"} {
		t.Setenv("ALEXANDRIA_MAX_CONNECTIONS", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("accepted ALEXANDRIA_MAX_CONNECTIONS=%s", bad)
		}
	}
}

func TestOCRVLLMOptIn(t *testing.T) {
	t.Setenv("ALEXANDRIA_DATABASE_URL", "postgres://alexandria:test@db/alexandria")
	t.Setenv("ALEXANDRIA_OCR_FORMAT", "openai")
	t.Setenv("ALEXANDRIA_OCR_VLLM_DISABLE_THINKING", "")
	cfg, err := Load()
	if err != nil || cfg.OCRVLLMDisableThinking {
		t.Fatalf("default %v", err)
	}
	t.Setenv("ALEXANDRIA_OCR_VLLM_DISABLE_THINKING", "true")
	cfg, err = Load()
	if err != nil || !cfg.OCRVLLMDisableThinking {
		t.Fatalf("opt-in %v", err)
	}
	t.Setenv("ALEXANDRIA_OCR_FORMAT", "anthropic")
	if _, err = Load(); err == nil {
		t.Fatal("vLLM-only setting accepted with Anthropic")
	}
}

func TestResolverConfig(t *testing.T) {
	t.Setenv("ALEXANDRIA_DATABASE_URL", "postgres://alexandria:test@db/alexandria")
	t.Setenv("ALEXANDRIA_BOOX_RESOLVER_HOSTNAME", "dns.library.example")
	t.Setenv("ALEXANDRIA_BOOX_RESOLVER_CERT_FILE", "/certs/dns.pem")
	t.Setenv("ALEXANDRIA_BOOX_RESOLVER_KEY_FILE", "/certs/dns.key")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BOOXResolverHostname != "dns.library.example" || cfg.BOOXResolverListenAddr != ":853" ||
		cfg.BOOXResolverCertFile != "/certs/dns.pem" || cfg.BOOXResolverKeyFile != "/certs/dns.key" ||
		!reflect.DeepEqual(cfg.BOOXResolverBlock, []string{"boox.com"}) ||
		!reflect.DeepEqual(cfg.BOOXResolverFirmwareAllow, []string{"en-data.boox.com", "firmware.boox.com"}) ||
		!reflect.DeepEqual(cfg.BOOXResolverShopAllow, []string{"push.boox.com"}) ||
		cfg.BOOXResolverUpstreams != nil {
		t.Fatalf("resolver defaults: %+v", cfg)
	}

	t.Setenv("ALEXANDRIA_BOOX_RESOLVER_UPSTREAMS", " 9.9.9.9:53 ,, tls://dns.quad9.net ,")
	t.Setenv("ALEXANDRIA_BOOX_RESOLVER_BLOCK", "boox.com, onyx.example")
	t.Setenv("ALEXANDRIA_BOOX_RESOLVER_LISTEN_ADDR", "127.0.0.1:8853")
	if cfg, err = Load(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.BOOXResolverUpstreams, []string{"9.9.9.9:53", "tls://dns.quad9.net"}) ||
		!reflect.DeepEqual(cfg.BOOXResolverBlock, []string{"boox.com", "onyx.example"}) || cfg.BOOXResolverListenAddr != "127.0.0.1:8853" {
		t.Fatalf("resolver lists: %+v", cfg)
	}

	for _, missing := range []string{"ALEXANDRIA_BOOX_RESOLVER_CERT_FILE", "ALEXANDRIA_BOOX_RESOLVER_KEY_FILE"} {
		t.Run(missing, func(t *testing.T) {
			t.Setenv(missing, "")
			if _, err := Load(); err == nil {
				t.Fatalf("resolver enabled without %s", missing)
			}
		})
	}

	t.Setenv("ALEXANDRIA_BOOX_RESOLVER_HOSTNAME", "")
	t.Setenv("ALEXANDRIA_BOOX_RESOLVER_CERT_FILE", "")
	t.Setenv("ALEXANDRIA_BOOX_RESOLVER_KEY_FILE", "")
	if _, err := Load(); err != nil {
		t.Fatalf("disabled resolver rejected: %v", err)
	}
}
