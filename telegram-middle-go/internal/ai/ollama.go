package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Ollama Provider（对应 TS src/ai/ollama.ts）：本地/内网部署 VLM（如 qwen2.5vl、minicpm-v）走 POST {OLLAMA_URL}/api/chat，
// temperature 0；图片以 images:[base64] 挂在 user 消息上。模型只回流水号或 SKIP/HUMAN，JSON 由程序拼接。

// OllamaOptions 空值使用默认：BaseURL http://127.0.0.1:11434、Model qwen2.5vl:7b、Timeout 20s。
type OllamaOptions struct {
	BaseURL string
	Model   string
	Timeout time.Duration
	// HTTPClient nil → 新建默认 client（超时由 ctx 控制）。
	HTTPClient *http.Client
}

// Ollama 实现 Provider。
type Ollama struct {
	baseURL string
	model   string
	timeout time.Duration
	client  *http.Client
}

// NewOllama 创建 Ollama Provider。
func NewOllama(opts OllamaOptions) *Ollama {
	o := &Ollama{
		baseURL: strings.TrimRight(opts.BaseURL, "/"),
		model:   opts.Model,
		timeout: opts.Timeout,
		client:  opts.HTTPClient,
	}
	if o.baseURL == "" {
		o.baseURL = "http://127.0.0.1:11434"
	}
	if o.model == "" {
		o.model = "qwen2.5vl:7b"
	}
	if o.timeout <= 0 {
		o.timeout = 20 * time.Second
	}
	if o.client == nil {
		o.client = &http.Client{}
	}
	return o
}

// Model 默认模型名。
func (o *Ollama) Model() string { return o.model }

type ollamaMessage struct {
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Images  []string `json:"images,omitempty"`
}

// Chat 调用 /api/chat（非流式），返回 message.content。
func (o *Ollama) Chat(ctx context.Context, req ChatRequest) (string, error) {
	msgs := make([]ollamaMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		om := ollamaMessage{Role: m.Role, Content: m.Content}
		if m.Role == "user" && len(req.Images) > 0 {
			om.Images = req.Images
		}
		msgs = append(msgs, om)
	}
	model := req.Model
	if model == "" {
		model = o.model
	}
	body := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   false,
		"options":  map[string]any{"temperature": 0, "num_ctx": 8192},
	}
	var data struct {
		Message *struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := postJSON(ctx, o.client, o.timeout, o.baseURL+"/api/chat", nil, body, "Ollama", &data); err != nil {
		return "", err
	}
	if data.Message == nil {
		return "", nil
	}
	return data.Message.Content, nil
}

// postJSON 发 JSON POST，非 2xx 返回 "<label> HTTP <status>"，响应 JSON 解码到 out。
func postJSON(ctx context.Context, client *http.Client, timeout time.Duration, url string, headers map[string]string, body any, label string, out any) error {
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		return fmt.Errorf("%s HTTP %d", label, res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		return fmt.Errorf("%s 响应解析失败: %w", label, err)
	}
	return nil
}
