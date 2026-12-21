// Package config 读取环境变量（对应 TS src/main.ts 的 env()/requireEnv() 与 .env.example）。
// 所有变量名、默认值与 TS 版一致；新增项见 docs/04-Go重写方案.md §2。
package config

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config 进程配置。时间类字段已换算为 time.Duration（环境变量以毫秒为单位）。
type Config struct {
	TenantID string
	Pack     string
	PackDir  string // 空 = 用内嵌场景包（scenario-packs/<Pack>）

	Host string
	Port int

	DatabaseURL string
	RedisURL    string

	AdminToken         string
	APIToken           string
	AdminSessionSecret string
	AdminCookieSecure  bool
	WebDir             string // WEB_DIR：非空时用外部目录覆盖内嵌前端产物（docs/05 §6）

	GatewayPollInterval time.Duration // GATEWAY_POLL_INTERVAL_MS；0 = 关闭兜底回查
	GatewayPingInterval time.Duration // GATEWAY_PING_INTERVAL_MS

	SchedulerInterval time.Duration // SCHEDULER_INTERVAL_MS
	WorkerInterval    time.Duration // WORKER_INTERVAL_MS

	OcrLang    string // OCR_LANG（仅 tesseract）
	OcrEngine  string // OCR_ENGINE: ppocr（默认，CPU RapidOCR）| tesseract | none
	OcrPython  string // OCR_PYTHON：ppocr 用的 Python（默认 tools/py312/python.exe）
	OcrScript  string // OCR_SCRIPT：ppocr_cpu.py 路径

	AIProvider    string // AI_PROVIDER: ollama（默认）| openai
	OllamaURL     string
	OllamaModel   string
	OllamaTimeout time.Duration
	AIBaseURL     string
	AIModel       string
	AIAPIKey      string
	AITimeout     time.Duration

	LogLevel string // LOG_LEVEL: debug | info | warn | error（默认 info）
}

// Addr 返回 http.Server 监听地址（host:port）。
func (c Config) Addr() string {
	return c.Host + ":" + strconv.Itoa(c.Port)
}

// Load 读取工作目录下的 .env（若存在；不覆盖已有环境变量），再读取环境变量。
func Load() Config {
	if _, err := os.Stat(".env"); err == nil {
		_ = LoadDotEnv(".env")
	}
	return FromEnv(os.Getenv)
}

// FromEnv 从 getenv 构造配置；便于测试注入。
func FromEnv(getenv func(string) string) Config {
	get := func(name, def string) string {
		v := strings.TrimSpace(getenv(name))
		if v == "" {
			return def
		}
		return v
	}
	return Config{
		TenantID: get("TENANT_ID", "default"),
		Pack:     get("PACK", "pix"),
		PackDir:  strings.TrimSpace(getenv("PACK_DIR")),

		Host: get("HOST", "0.0.0.0"),
		Port: envInt(getenv, "PORT", 8080),

		DatabaseURL: strings.TrimSpace(getenv("DATABASE_URL")),
		RedisURL:    strings.TrimSpace(getenv("REDIS_URL")),

		AdminToken:         getenv("ADMIN_TOKEN"),
		APIToken:           getenv("API_TOKEN"),
		AdminSessionSecret: getenv("ADMIN_SESSION_SECRET"),
		AdminCookieSecure:  envBool(getenv, "ADMIN_COOKIE_SECURE", false),
		WebDir:             strings.TrimSpace(getenv("WEB_DIR")),

		// 0 表示关闭兜底回查（.env.example：0 关闭）；非法值回落默认 500ms。
		GatewayPollInterval: envMillis(getenv, "GATEWAY_POLL_INTERVAL_MS", 500, true),
		GatewayPingInterval: envMillis(getenv, "GATEWAY_PING_INTERVAL_MS", 15000, false),

		SchedulerInterval: envMillis(getenv, "SCHEDULER_INTERVAL_MS", 3000, false),
		WorkerInterval:    envMillis(getenv, "WORKER_INTERVAL_MS", 1000, false),

		OcrLang:   get("OCR_LANG", "eng"),
		OcrEngine: strings.ToLower(get("OCR_ENGINE", "ppocr")),
		OcrPython: strings.TrimSpace(getenv("OCR_PYTHON")),
		OcrScript: strings.TrimSpace(getenv("OCR_SCRIPT")),

		AIProvider:    strings.ToLower(get("AI_PROVIDER", "ollama")),
		OllamaURL:     get("OLLAMA_URL", "http://127.0.0.1:11434"),
		OllamaModel:   get("OLLAMA_MODEL", "qwen2.5vl:7b"),
		OllamaTimeout: envMillis(getenv, "OLLAMA_TIMEOUT_MS", 20000, false),
		AIBaseURL:     get("AI_BASE_URL", "http://127.0.0.1:8000/v1"),
		AIModel:       get("AI_MODEL", "qwen2.5vl:7b"),
		AIAPIKey:      strings.TrimSpace(getenv("AI_API_KEY")),
		AITimeout:     envMillis(getenv, "AI_TIMEOUT_MS", 20000, false),

		LogLevel: strings.ToLower(get("LOG_LEVEL", "info")),
	}
}

// envInt 读取非负整数；缺失/非法 → def，负数 → def。
func envInt(getenv func(string) string, name string, def int) int {
	v := strings.TrimSpace(getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return def
	}
	return n
}

// envMillis 读取毫秒并换算为 Duration。allowZero 为 true 时 0 合法（表示关闭）；否则 <=0 回落默认。
func envMillis(getenv func(string) string, name string, defMs int, allowZero bool) time.Duration {
	n := envInt(getenv, name, defMs)
	if n == 0 && !allowZero {
		n = defMs
	}
	return time.Duration(n) * time.Millisecond
}

func envBool(getenv func(string) string, name string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(getenv(name)))
	if v == "" {
		return def
	}
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

// LoadDotEnv 读取 KEY=VALUE 形式的 .env 文件并写入进程环境变量（已存在的变量不覆盖，规则同 Node --env-file）。
// 支持：空行、# 注释、可选 `export ` 前缀、值两侧成对的单/双引号。
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, val); err != nil {
			return err
		}
	}
	return sc.Err()
}
