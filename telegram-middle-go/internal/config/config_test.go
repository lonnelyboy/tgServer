package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaultsMatchTS(t *testing.T) {
	cfg := FromEnv(envFrom(nil))
	if cfg.TenantID != "default" || cfg.Pack != "pix" || cfg.PackDir != "" {
		t.Fatalf("basic defaults wrong: %+v", cfg)
	}
	if cfg.Host != "0.0.0.0" || cfg.Port != 8080 || cfg.Addr() != "0.0.0.0:8080" {
		t.Fatalf("listen defaults wrong: host=%q port=%d addr=%q", cfg.Host, cfg.Port, cfg.Addr())
	}
	if cfg.GatewayPollInterval != 500*time.Millisecond || cfg.GatewayPingInterval != 15*time.Second {
		t.Fatalf("gateway defaults wrong: %v %v", cfg.GatewayPollInterval, cfg.GatewayPingInterval)
	}
	if cfg.SchedulerInterval != 3*time.Second || cfg.WorkerInterval != time.Second {
		t.Fatalf("ticker defaults wrong: %v %v", cfg.SchedulerInterval, cfg.WorkerInterval)
	}
	if cfg.OcrLang != "eng" || cfg.AIProvider != "ollama" {
		t.Fatalf("ai defaults wrong: %q %q", cfg.OcrLang, cfg.AIProvider)
	}
	if cfg.OllamaURL != "http://127.0.0.1:11434" || cfg.OllamaModel != "qwen2.5vl:7b" || cfg.OllamaTimeout != 20*time.Second {
		t.Fatalf("ollama defaults wrong: %+v", cfg)
	}
	if cfg.AIBaseURL != "http://127.0.0.1:8000/v1" || cfg.AIModel != "qwen2.5vl:7b" || cfg.AITimeout != 20*time.Second || cfg.AIAPIKey != "" {
		t.Fatalf("openai defaults wrong: %+v", cfg)
	}
	if cfg.AdminToken != "" || cfg.APIToken != "" || cfg.AdminCookieSecure || cfg.LogLevel != "info" {
		t.Fatalf("auth/log defaults wrong: %+v", cfg)
	}
	if cfg.AdminSessionSecret != "" || cfg.WebDir != "" {
		t.Fatalf("admin session / web dir defaults wrong: %+v", cfg)
	}
}

func TestAdminSessionAndWebDirEnv(t *testing.T) {
	cfg := FromEnv(envFrom(map[string]string{
		"ADMIN_SESSION_SECRET": " s3cr3t ",
		"ADMIN_COOKIE_SECURE":  "1",
		"WEB_DIR":              " /srv/admin-dist ",
	}))
	if cfg.AdminSessionSecret != " s3cr3t " {
		t.Fatalf("ADMIN_SESSION_SECRET = %q", cfg.AdminSessionSecret)
	}
	if !cfg.AdminCookieSecure {
		t.Fatal("ADMIN_COOKIE_SECURE=1 should be true")
	}
	if cfg.WebDir != "/srv/admin-dist" {
		t.Fatalf("WEB_DIR = %q", cfg.WebDir)
	}
	for _, v := range []string{"0", "false", "off", "no"} {
		if FromEnv(envFrom(map[string]string{"ADMIN_COOKIE_SECURE": v})).AdminCookieSecure {
			t.Fatalf("ADMIN_COOKIE_SECURE=%q should be false", v)
		}
	}
}

func TestEnvParsing(t *testing.T) {
	cfg := FromEnv(envFrom(map[string]string{
		"TENANT_ID":                "t1",
		"PACK":                     "pix2",
		"PACK_DIR":                 " D:/packs/pix ",
		"HOST":                     "127.0.0.1",
		"PORT":                     "9090",
		"DATABASE_URL":             "postgres://x",
		"REDIS_URL":                "redis://y",
		"ADMIN_TOKEN":              "adm",
		"API_TOKEN":                "api",
		"ADMIN_SESSION_SECRET":     "sec",
		"ADMIN_COOKIE_SECURE":      "true",
		"WEB_DIR":                  "D:/admin-dist",
		"GATEWAY_POLL_INTERVAL_MS": "250",
		"GATEWAY_PING_INTERVAL_MS": "20000",
		"SCHEDULER_INTERVAL_MS":    "1500",
		"WORKER_INTERVAL_MS":       "700",
		"OCR_LANG":                 "por",
		"AI_PROVIDER":              "OpenAI",
		"OLLAMA_URL":               "http://o:1",
		"OLLAMA_MODEL":             "m1",
		"OLLAMA_TIMEOUT_MS":        "1000",
		"AI_BASE_URL":              "http://a:2/v1",
		"AI_MODEL":                 "m2",
		"AI_API_KEY":               "k",
		"AI_TIMEOUT_MS":            "3000",
		"LOG_LEVEL":                "DEBUG",
	}))
	if cfg.TenantID != "t1" || cfg.Pack != "pix2" || cfg.PackDir != "D:/packs/pix" || cfg.Port != 9090 || cfg.Addr() != "127.0.0.1:9090" {
		t.Fatalf("parse basic failed: %+v", cfg)
	}
	if cfg.DatabaseURL != "postgres://x" || cfg.RedisURL != "redis://y" || cfg.AdminToken != "adm" || cfg.APIToken != "api" {
		t.Fatalf("parse storage/auth failed: %+v", cfg)
	}
	if !cfg.AdminCookieSecure || cfg.AdminSessionSecret != "sec" || cfg.WebDir != "D:/admin-dist" {
		t.Fatalf("parse admin session failed: %+v", cfg)
	}
	if cfg.GatewayPollInterval != 250*time.Millisecond || cfg.GatewayPingInterval != 20*time.Second ||
		cfg.SchedulerInterval != 1500*time.Millisecond || cfg.WorkerInterval != 700*time.Millisecond {
		t.Fatalf("parse intervals failed: %+v", cfg)
	}
	if cfg.AIProvider != "openai" || cfg.OllamaURL != "http://o:1" || cfg.OllamaModel != "m1" || cfg.OllamaTimeout != time.Second {
		t.Fatalf("parse ollama failed: %+v", cfg)
	}
	if cfg.AIBaseURL != "http://a:2/v1" || cfg.AIModel != "m2" || cfg.AIAPIKey != "k" || cfg.AITimeout != 3*time.Second || cfg.LogLevel != "debug" {
		t.Fatalf("parse openai failed: %+v", cfg)
	}
}

func TestInvalidNumbersFallBackToDefaults(t *testing.T) {
	cfg := FromEnv(envFrom(map[string]string{
		"PORT":                     "abc",
		"GATEWAY_POLL_INTERVAL_MS": "xyz",
		"GATEWAY_PING_INTERVAL_MS": "0",
		"SCHEDULER_INTERVAL_MS":    "-5",
		"OLLAMA_TIMEOUT_MS":        "0",
	}))
	if cfg.Port != 8080 {
		t.Fatalf("PORT invalid should default 8080, got %d", cfg.Port)
	}
	if cfg.GatewayPollInterval != 500*time.Millisecond {
		t.Fatalf("poll invalid should default 500ms, got %v", cfg.GatewayPollInterval)
	}
	// 校验：非 allowZero 的间隔 0 → 默认
	if cfg.GatewayPingInterval != 15*time.Second || cfg.SchedulerInterval != 3*time.Second || cfg.OllamaTimeout != 20*time.Second {
		t.Fatalf("non-positive intervals should fall back: %+v", cfg)
	}
}

func TestPollIntervalZeroDisables(t *testing.T) {
	// .env.example：GATEWAY_POLL_INTERVAL_MS=0 关闭兜底回查
	cfg := FromEnv(envFrom(map[string]string{"GATEWAY_POLL_INTERVAL_MS": "0"}))
	if cfg.GatewayPollInterval != 0 {
		t.Fatalf("poll 0 should stay 0 (disabled), got %v", cfg.GatewayPollInterval)
	}
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, ".env")
	content := "# comment\n" +
		"\n" +
		"CSG_TEST_A=hello\n" +
		"export CSG_TEST_B=with space \n" +
		"CSG_TEST_C=\"quoted value\"\n" +
		"CSG_TEST_D='single' # not stripped\n" +
		"CSG_TEST_EXISTING=from-file\n" +
		"NO_EQUALS_LINE\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CSG_TEST_EXISTING", "from-env")
	t.Setenv("CSG_TEST_A", "")
	os.Unsetenv("CSG_TEST_A")
	t.Cleanup(func() {
		for _, k := range []string{"CSG_TEST_A", "CSG_TEST_B", "CSG_TEST_C", "CSG_TEST_D"} {
			os.Unsetenv(k)
		}
	})
	if err := LoadDotEnv(file); err != nil {
		t.Fatalf("LoadDotEnv: %v", err)
	}
	if got := os.Getenv("CSG_TEST_A"); got != "hello" {
		t.Fatalf("A=%q", got)
	}
	if got := os.Getenv("CSG_TEST_B"); got != "with space" {
		t.Fatalf("B=%q", got)
	}
	if got := os.Getenv("CSG_TEST_C"); got != "quoted value" {
		t.Fatalf("C=%q", got)
	}
	if got := os.Getenv("CSG_TEST_EXISTING"); got != "from-env" {
		t.Fatalf("existing env must not be overridden, got %q", got)
	}
	if err := LoadDotEnv(filepath.Join(dir, "missing.env")); err == nil {
		t.Fatal("missing file should error")
	}
}
