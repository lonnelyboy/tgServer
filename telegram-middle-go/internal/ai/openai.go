package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// OpenAI 兼容 Provider（对应 TS src/ai/openaiCompatible.ts）：本地/内网部署的 OpenAI 兼容服务（vLLM、llama.cpp server、LM Studio 等）
// 走 POST {AI_BASE_URL}/chat/completions。图片按 OpenAI 视觉格式内联到最后一条 user 消息：
// content: [{type:"text"}, {type:"image_url", image_url:{url:"data:image/jpeg;base64,..."}}]。

// OpenAIOptions 空值使用默认：BaseURL http://127.0.0.1:8000/v1（含版本前缀，不带 /chat/completions）、Model qwen2.5vl:7b、Timeout 20s。
type OpenAIOptions struct {
	BaseURL string
	Model   string
	// APIKey 非空时发送 Authorization: Bearer <key>。
	APIKey  string
	Timeout time.Duration
	// HTTPClient nil → 新建默认 client（超时由 ctx 控制）。
	HTTPClient *http.Client
}

// OpenAI 实现 Provider。
type OpenAI struct {
	baseURL string
	model   string
	apiKey  string
	timeout time.Duration
	client  *http.Client
}

// NewOpenAI 创建 OpenAI 兼容 Provider。
func NewOpenAI(opts OpenAIOptions) *OpenAI {
	o := &OpenAI{
		baseURL: strings.TrimRight(opts.BaseURL, "/"),
		model:   opts.Model,
		apiKey:  opts.APIKey,
		timeout: opts.Timeout,
		client:  opts.HTTPClient,
	}
	if o.baseURL == "" {
		o.baseURL = "http://127.0.0.1:8000/v1"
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
func (o *OpenAI) Model() string { return o.model }

// Chat 调用 /chat/completions（json_object 模式、temperature 0），返回 choices[0].message.content。
func (o *OpenAI) Chat(ctx context.Context, req ChatRequest) (string, error) {
	hasImages := len(req.Images) > 0
	msgs := make([]map[string]any, 0, len(req.Messages))
	for idx, m := range req.Messages {
		// 图片只挂在最后一条 user 消息上
		isLastUser := m.Role == "user" && idx == len(req.Messages)-1
		if hasImages && isLastUser {
			parts := []any{map[string]any{"type": "text", "text": m.Content}}
			for _, b64 := range req.Images {
				parts = append(parts, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": "data:image/jpeg;base64," + b64},
				})
			}
			msgs = append(msgs, map[string]any{"role": m.Role, "content": parts})
			continue
		}
		msgs = append(msgs, map[string]any{"role": m.Role, "content": m.Content})
	}
	model := req.Model
	if model == "" {
		model = o.model
	}
	body := map[string]any{
		"model":           model,
		"messages":        msgs,
		"temperature":     0,
		"stream":          false,
		"response_format": map[string]any{"type": "json_object"},
	}
	headers := map[string]string{}
	if o.apiKey != "" {
		headers["authorization"] = "Bearer " + o.apiKey
	}
	var data struct {
		Choices []struct {
			Message *struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := postJSON(ctx, o.client, o.timeout, o.baseURL+"/chat/completions", headers, body, "OpenAI-compatible", &data); err != nil {
		return "", err
	}
	if len(data.Choices) == 0 || data.Choices[0].Message == nil || len(data.Choices[0].Message.Content) == 0 {
		return "", nil
	}
	raw := data.Choices[0].Message.Content
	// content 可能是字符串，也可能是分段数组（[{type,text}]）
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil
	}
	var parts []struct {
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Text != nil {
				b.WriteString(*p.Text)
			}
		}
		return b.String(), nil
	}
	return "", nil
}
