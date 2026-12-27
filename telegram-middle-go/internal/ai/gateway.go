// Package ai AI 网关（对应 TS src/ai/*）：场景包 Prompt + Provider(Ollama / OpenAI 兼容) → 5 道协议门禁 → 4 道硬护栏（core.ApplyGuardrails）。
//
// 协议门禁：
//
//	G1 模型输出可识别（流水号 / SKIP / HUMAN，或旧 JSON）
//	G2 程序补齐 doc_type、intent 等字段
//	G3 枚举白名单（doc_type / intent）
//	G4 单次超时 + 最多 MaxRetries 次重试（解析/枚举/护栏失败都重试；provider_error 不重试）
//	G5 熔断：连续失败达阈值后直接降级（不调用模型），冷却后半开
//
// 任何一门不过 → OK=false，由调用方转人工/降级，绝不让模型输出直达用户。
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"telegram-cs-go/internal/config"
	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/scenario"
)

// Message 一条对话消息（role: system | user）。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest 对应 TS AiChatRequest。
type ChatRequest struct {
	Messages []Message
	// Images base64 图片（不带 data: 前缀）。
	Images []string
	// Model 为空时用 Provider 默认模型。
	Model string
}

// Provider 对应 TS AiProvider：一次对话，返回模型原始文本。
type Provider interface {
	Model() string
	Chat(ctx context.Context, req ChatRequest) (string, error)
}

// Stage 门禁阶段（对应 TS AiStage）。
type Stage string

const (
	StageOK            Stage = "ok"
	StageProviderError Stage = "provider_error"
	StageBadJSON       Stage = "bad_json"
	StageBadSchema     Stage = "bad_schema"
	StageBadEnum       Stage = "bad_enum"
	StageGuardrail     Stage = "guardrail"
	StageCircuitOpen   Stage = "circuit_open"
)

// Options 对应 TS AiGatewayOptions。
type Options struct {
	Provider     Provider
	Prompt       string
	TextPrompt   string
	SerialPrompt string
	OrderNoCfg   core.OrderNoConfig
	// EidCfg nil → core.DefaultEidConfig。
	EidCfg *core.EidConfig
	// MaxRetries nil → 1；负数按 0 处理。
	MaxRetries *int
	// BreakerThreshold 0 → 5。
	BreakerThreshold int
	// BreakerCooldown 0 → 30s。
	BreakerCooldown time.Duration
	// Now nil → time.Now。
	Now func() time.Time
}

// ExtractInput 对应 TS AiExtractInput。
type ExtractInput struct {
	UserText    string
	ImageBase64 []string
	// OcrLineLen 首行字符数参考；nil = 未知。
	OcrLineLen *int
	// OcrCandidateEid OCR 候选流水号；空串 = 无。
	OcrCandidateEid string
}

// ExtractResult 对应 TS AiExtractResult。
type ExtractResult struct {
	OK         bool                  `json:"ok"`
	Stage      Stage                 `json:"stage"`
	Extraction core.AiExtraction     `json:"extraction"`
	Guardrail  *core.GuardrailResult `json:"guardrail"`
	Attempts   int                   `json:"attempts"`
	Raw        string                `json:"raw"`
	Error      string                `json:"error,omitempty"`
}

type TextIntentResult struct {
	OK       bool
	Intent   string
	Stage    Stage
	Attempts int
	Raw      string
	Error    string
}

type SerialReadInput struct {
	OcrText     string
	ImageBase64 string
}

type SerialReadResult struct {
	OK       bool
	Serial   string
	Skip     bool
	Human    bool
	Stage    Stage
	Attempts int
	Raw      string
	Error    string
}

var serialTokenRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,79}$`)

// fieldMax G2 各字段长度上限（按 JS 字符串长度，即 UTF-16 码元数）。
var fieldMax = []struct {
	key string
	max int
}{
	{"doc_type", 32},
	{"intent", 32},
	{"order_no", 64},
	{"payment_eid", 64},
	{"refund_eid", 64},
	{"uncertain_reason", 200},
}

var fenceRe = regexp.MustCompile("(?is)^```(?:json)?\\s*(.*?)\\s*```$")

// ExtractJSONObject 剥离 ```json 代码围栏并截取最外层 JSON 对象；不是对象返回 nil（G1）。
func ExtractJSONObject(raw string) map[string]any {
	s := strings.TrimSpace(raw)
	if m := fenceRe.FindStringSubmatch(s); m != nil {
		s = strings.TrimSpace(m[1])
	}
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(s[start:end+1]), &v); err != nil {
		return nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return obj
}

// ToExtraction G2：6 字段 schema 校验；字段缺失/null 视为空串，非字符串或超长返回 nil。
func ToExtraction(obj map[string]any) *core.AiExtraction {
	vals := map[string]string{}
	for _, f := range fieldMax {
		v, ok := obj[f.key]
		if !ok || v == nil {
			continue
		}
		s, isStr := v.(string)
		if !isStr {
			return nil
		}
		if jsLen(s) > f.max {
			return nil
		}
		vals[f.key] = strings.TrimSpace(s)
	}
	return &core.AiExtraction{
		DocType:         vals["doc_type"],
		Intent:          vals["intent"],
		OrderNo:         vals["order_no"],
		PaymentEID:      vals["payment_eid"],
		RefundEID:       vals["refund_eid"],
		UncertainReason: vals["uncertain_reason"],
	}
}

func jsLen(s string) int { return len(utf16.Encode([]rune(s))) }

func extractionFromModel(raw, userText string, orderCfg core.OrderNoConfig) (core.AiExtraction, Stage) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return core.EmptyExtraction(), StageBadJSON
	}
	ex := core.EmptyExtraction()
	if obj := ExtractJSONObject(text); obj != nil {
		parsed := ToExtraction(obj)
		if parsed == nil {
			return core.EmptyExtraction(), StageBadSchema
		}
		ex = *parsed
	} else if !fillFromPlain(&ex, text) {
		return core.EmptyExtraction(), StageBadJSON
	}
	completeExtraction(&ex, userText, orderCfg)
	return ex, StageOK
}

func fillFromPlain(ex *core.AiExtraction, text string) bool {
	token := strings.ToUpper(strings.TrimSpace(text))
	if token == "HUMAN" || strings.HasPrefix(token, "HUMAN ") || strings.HasPrefix(token, "HUMAN\n") {
		ex.Intent = string(core.AiIntentHuman)
		ex.UncertainReason = "看不清"
		return true
	}
	if token == "SKIP" {
		ex.Intent = string(core.AiIntentSkip)
		return true
	}
	ids := core.FindEidsInText(text)
	if len(ids) == 0 {
		return false
	}
	var eids, dids []string
	for _, id := range ids {
		switch core.ValidateEid(id).Kind {
		case core.EidKindE:
			eids = appendUnique(eids, id)
		case core.EidKindD:
			dids = appendUnique(dids, id)
		}
	}
	if len(eids) > 1 || (len(eids) == 0 && len(dids) > 1) {
		ex.Intent = string(core.AiIntentHuman)
		ex.UncertainReason = "多个流水号"
		return true
	}
	if len(eids) == 1 {
		ex.PaymentEID = eids[0]
		return true
	}
	if len(dids) == 1 {
		ex.RefundEID = dids[0]
		return true
	}
	return false
}

func completeExtraction(ex *core.AiExtraction, userText string, orderCfg core.OrderNoConfig) {
	if strings.TrimSpace(ex.PaymentEID) != "" {
		ex.Intent = string(core.AiIntentQueryTrx)
		if ex.DocType == "" {
			ex.DocType = "pix_receipt"
		}
		return
	}
	if strings.TrimSpace(ex.RefundEID) != "" {
		ex.Intent = string(core.AiIntentAskOrderNo)
		if ex.DocType == "" {
			ex.DocType = "refund_receipt"
		}
		return
	}
	if ex.Intent == string(core.AiIntentHuman) {
		if ex.DocType == "" {
			ex.DocType = "irrelevant"
		}
		return
	}
	orderNo := strings.TrimSpace(ex.OrderNo)
	if orderNo == "" {
		if cands := core.ExtractOrderNoCandidates(userText, orderCfg); len(cands) == 1 {
			orderNo = cands[0].Value
		}
	}
	if orderNo != "" {
		ex.OrderNo = orderNo
		ex.Intent = string(core.AiIntentQueryOrder)
		if ex.DocType == "" {
			ex.DocType = "text_only"
		}
		return
	}
	ex.Intent = string(core.AiIntentSkip)
	if ex.DocType == "" {
		ex.DocType = "irrelevant"
	}
}

func appendUnique(list []string, value string) []string {
	for _, item := range list {
		if item == value {
			return list
		}
	}
	return append(list, value)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Gateway 对应 TS AiGateway（并发安全：熔断状态加锁）。
type Gateway struct {
	provider Provider
	opts     Options

	mu                  sync.Mutex
	consecutiveFailures int
	openUntil           time.Time
}

// New 创建 AI 网关。
func New(opts Options) (*Gateway, error) {
	if opts.Provider == nil {
		return nil, errors.New("ai: Provider 不能为空")
	}
	return &Gateway{provider: opts.Provider, opts: opts}, nil
}

// NewFromConfig 按环境配置创建网关：AI_PROVIDER=ollama（默认，OLLAMA_*）或 openai（AI_BASE_URL / AI_MODEL / AI_API_KEY / AI_TIMEOUT_MS）。
// 与 TS main.ts makeImageWorker 一致：Prompt / 订单号配置取自场景包，流水号配置用默认值。
func NewFromConfig(cfg config.Config, pack *scenario.ScenarioPack) (*Gateway, error) {
	if pack == nil {
		return nil, errors.New("ai: 场景包不能为空")
	}
	p, err := NewProviderFromConfig(cfg)
	if err != nil {
		return nil, err
	}
	return New(Options{Provider: p, Prompt: pack.Prompt, TextPrompt: pack.TextPrompt, SerialPrompt: pack.SerialPrompt, OrderNoCfg: pack.Config.OrderNo})
}

// NewProviderFromConfig 按 AI_PROVIDER 选择 Provider（未知取值报错，避免静默回落）。
func NewProviderFromConfig(cfg config.Config) (Provider, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.AIProvider)) {
	case "", "ollama":
		return NewOllama(OllamaOptions{BaseURL: cfg.OllamaURL, Model: cfg.OllamaModel, Timeout: cfg.OllamaTimeout}), nil
	case "openai":
		return NewOpenAI(OpenAIOptions{BaseURL: cfg.AIBaseURL, Model: cfg.AIModel, APIKey: cfg.AIAPIKey, Timeout: cfg.AITimeout}), nil
	default:
		return nil, fmt.Errorf("ai: 不支持的 AI_PROVIDER=%q（可选 ollama | openai）", cfg.AIProvider)
	}
}

// Model 当前 Provider 的模型名。
func (g *Gateway) Model() string { return g.provider.Model() }

func (g *Gateway) now() time.Time {
	if g.opts.Now != nil {
		return g.opts.Now()
	}
	return time.Now()
}

type attempt struct {
	raw        string
	extraction core.AiExtraction
	stage      Stage
	guardrail  *core.GuardrailResult
	err        string
}

func (g *Gateway) callOnce(ctx context.Context, input ExtractInput) attempt {
	ocrRef := "未知"
	if input.OcrLineLen != nil {
		ocrRef = strconv.Itoa(*input.OcrLineLen)
	}
	imgLine := "【图片】无"
	if len(input.ImageBase64) > 0 {
		imgLine = fmt.Sprintf("【图片】共 %d 张，请直接读图。", len(input.ImageBase64))
	}
	userContent := strings.Join([]string{
		"【首行字符数参考】" + ocrRef,
		"【用户文字】" + input.UserText,
		imgLine,
	}, "\n")

	raw, err := g.provider.Chat(ctx, ChatRequest{
		Messages: []Message{
			{Role: "system", Content: g.opts.Prompt},
			{Role: "user", Content: userContent},
		},
		Images: input.ImageBase64,
	})
	if err != nil {
		return attempt{stage: StageProviderError, err: err.Error()}
	}

	ex, stage := extractionFromModel(raw, input.UserText, g.opts.OrderNoCfg)
	if stage != StageOK {
		return attempt{raw: raw, stage: stage, extraction: ex}
	}
	if !contains(core.AIDocTypes, ex.DocType) || !contains(core.AIIntents, ex.Intent) {
		return attempt{raw: raw, extraction: ex, stage: StageBadEnum}
	}
	// 4 道硬护栏
	gr := core.ApplyGuardrails(core.GuardrailInput{
		Extraction:      ex,
		UserText:        input.UserText,
		OcrLineLen:      input.OcrLineLen,
		OcrCandidateEid: input.OcrCandidateEid,
		OrderNoCfg:      g.opts.OrderNoCfg,
		EidCfg:          g.opts.EidCfg,
	})
	if !gr.OK {
		return attempt{raw: raw, extraction: ex, stage: StageGuardrail, guardrail: &gr}
	}
	return attempt{raw: raw, extraction: ex, stage: StageOK, guardrail: &gr}
}

// Extract 走完 5 道门禁 + 4 道护栏；失败信息都在结果里（Stage / Error），不返回 error。
func (g *Gateway) Extract(ctx context.Context, input ExtractInput) ExtractResult {
	// G5 熔断
	g.mu.Lock()
	open := g.now().Before(g.openUntil)
	g.mu.Unlock()
	if open {
		return ExtractResult{OK: false, Stage: StageCircuitOpen, Extraction: core.EmptyExtraction()}
	}

	maxRetries := 1
	if g.opts.MaxRetries != nil {
		maxRetries = *g.opts.MaxRetries
	}
	if maxRetries < 0 {
		maxRetries = 0
	}
	last := attempt{stage: StageProviderError}
	attempts := 0
	for i := 0; i <= maxRetries; i++ {
		attempts++
		last = g.callOnce(ctx, input)
		if last.stage == StageOK {
			g.mu.Lock()
			g.consecutiveFailures = 0
			g.mu.Unlock()
			return ExtractResult{OK: true, Stage: StageOK, Extraction: last.extraction, Guardrail: last.guardrail, Attempts: attempts, Raw: last.raw}
		}
		// provider_error 不重试（超时/网络问题重试只会拖慢）；其余门禁失败重试
		if last.stage == StageProviderError {
			break
		}
	}

	g.mu.Lock()
	g.consecutiveFailures++
	threshold := g.opts.BreakerThreshold
	if threshold <= 0 {
		threshold = 5
	}
	if g.consecutiveFailures >= threshold {
		cooldown := g.opts.BreakerCooldown
		if cooldown <= 0 {
			cooldown = 30 * time.Second
		}
		g.openUntil = g.now().Add(cooldown)
		g.consecutiveFailures = 0
	}
	g.mu.Unlock()
	return ExtractResult{OK: false, Stage: last.stage, Extraction: last.extraction, Guardrail: last.guardrail, Attempts: attempts, Raw: last.raw, Error: last.err}
}

func parseTextIntent(raw string) (string, bool) {
	token := strings.ToUpper(strings.TrimSpace(raw))
	switch token {
	case "TRX", "QUERY", "SERIAL", "SKIP", "HUMAN":
		return token, true
	default:
		return "", false
	}
}

func (g *Gateway) UnderstandText(ctx context.Context, userText string) TextIntentResult {
	g.mu.Lock()
	open := g.now().Before(g.openUntil)
	g.mu.Unlock()
	if open {
		return TextIntentResult{Stage: StageCircuitOpen}
	}

	maxRetries := 1
	if g.opts.MaxRetries != nil {
		maxRetries = *g.opts.MaxRetries
	}
	if maxRetries < 0 {
		maxRetries = 0
	}

	last := TextIntentResult{Stage: StageProviderError}
	attempts := 0
	for i := 0; i <= maxRetries; i++ {
		attempts++
		raw, err := g.provider.Chat(ctx, ChatRequest{
			Messages: []Message{
				{Role: "system", Content: g.opts.TextPrompt},
				{Role: "user", Content: userText},
			},
		})
		if err != nil {
			last = TextIntentResult{Stage: StageProviderError, Attempts: attempts, Error: err.Error()}
			break
		}
		intent, ok := parseTextIntent(raw)
		if !ok {
			last = TextIntentResult{Stage: StageBadJSON, Attempts: attempts, Raw: raw}
			continue
		}
		g.mu.Lock()
		g.consecutiveFailures = 0
		g.mu.Unlock()
		return TextIntentResult{OK: true, Intent: intent, Stage: StageOK, Attempts: attempts, Raw: raw}
	}

	g.mu.Lock()
	g.consecutiveFailures++
	threshold := g.opts.BreakerThreshold
	if threshold <= 0 {
		threshold = 5
	}
	if g.consecutiveFailures >= threshold {
		cooldown := g.opts.BreakerCooldown
		if cooldown <= 0 {
			cooldown = 30 * time.Second
		}
		g.openUntil = g.now().Add(cooldown)
		g.consecutiveFailures = 0
	}
	g.mu.Unlock()
	last.Attempts = attempts
	return last
}

func parseSerialRead(raw string) (SerialReadResult, bool) {
	line := strings.TrimSpace(raw)
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	token := strings.ToUpper(line)
	switch token {
	case "SKIP":
		return SerialReadResult{OK: true, Skip: true, Stage: StageOK, Raw: raw}, true
	case "HUMAN":
		return SerialReadResult{OK: true, Human: true, Stage: StageOK, Raw: raw}, true
	}
	serial := strings.ReplaceAll(line, " ", "")
	if core.ValidateEid(serial).OK {
		return SerialReadResult{OK: true, Skip: true, Stage: StageOK, Raw: raw}, true
	}
	if serial == "" || !serialTokenRe.MatchString(serial) {
		return SerialReadResult{}, false
	}
	return SerialReadResult{OK: true, Serial: serial, Stage: StageOK, Raw: raw}, true
}

func (g *Gateway) ReadSerial(ctx context.Context, input SerialReadInput) SerialReadResult {
	g.mu.Lock()
	open := g.now().Before(g.openUntil)
	g.mu.Unlock()
	if open {
		return SerialReadResult{Stage: StageCircuitOpen}
	}

	user := "请按原来的流水号规则读出图上的流水号。E 是凭据，不要输出凭据号。"
	if ocr := strings.TrimSpace(input.OcrText); ocr != "" {
		user += "\n【识别文字】\n" + ocr
	}
	var images []string
	if input.ImageBase64 != "" {
		images = []string{input.ImageBase64}
	}
	maxRetries := 1
	if g.opts.MaxRetries != nil {
		maxRetries = *g.opts.MaxRetries
	}
	if maxRetries < 0 {
		maxRetries = 0
	}

	last := SerialReadResult{Stage: StageProviderError}
	attempts := 0
	for i := 0; i <= maxRetries; i++ {
		attempts++
		raw, err := g.provider.Chat(ctx, ChatRequest{
			Messages: []Message{
				{Role: "system", Content: g.opts.SerialPrompt},
				{Role: "user", Content: user},
			},
			Images: images,
		})
		if err != nil {
			last = SerialReadResult{Stage: StageProviderError, Attempts: attempts, Error: err.Error()}
			break
		}
		got, ok := parseSerialRead(raw)
		if !ok {
			last = SerialReadResult{Stage: StageBadJSON, Attempts: attempts, Raw: raw}
			continue
		}
		g.mu.Lock()
		g.consecutiveFailures = 0
		g.mu.Unlock()
		got.Attempts = attempts
		return got
	}

	g.mu.Lock()
	g.consecutiveFailures++
	threshold := g.opts.BreakerThreshold
	if threshold <= 0 {
		threshold = 5
	}
	if g.consecutiveFailures >= threshold {
		cooldown := g.opts.BreakerCooldown
		if cooldown <= 0 {
			cooldown = 30 * time.Second
		}
		g.openUntil = g.now().Add(cooldown)
		g.consecutiveFailures = 0
	}
	g.mu.Unlock()
	last.Attempts = attempts
	return last
}
