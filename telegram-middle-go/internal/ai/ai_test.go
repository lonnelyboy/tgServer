package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"telegram-cs-go/internal/config"
	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/scenario"
)

type capturedReq struct {
	path    string
	headers http.Header
	body    map[string]any
}

// fakeServer 假装 Ollama / OpenAI 兼容服务：记录请求，返回固定响应。
func fakeServer(t *testing.T, status int, resp string) (*httptest.Server, *[]capturedReq) {
	t.Helper()
	calls := &[]capturedReq{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		*calls = append(*calls, capturedReq{path: r.URL.Path, headers: r.Header.Clone(), body: body})
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return srv, calls
}

// 对应 TS：OpenAiCompatibleProvider：POST {AI_BASE_URL}/chat/completions，图片内联 data URL，json 模式
func TestOpenAIChatRequestShape(t *testing.T) {
	srv, calls := fakeServer(t, 200, `{"choices":[{"message":{"content":"{\"intent\":\"query_trx\"}"}}]}`)
	p := NewOpenAI(OpenAIOptions{BaseURL: srv.URL + "/v1/", Model: "qwen2.5vl:7b", APIKey: "sk-local"})
	out, err := p.Chat(context.Background(), ChatRequest{
		Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "识别这张图"}},
		Images:   []string{"aGVsbG8="},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"intent":"query_trx"}` {
		t.Fatalf("out=%q", out)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls=%d", len(*calls))
	}
	c := (*calls)[0]
	if c.path != "/v1/chat/completions" {
		t.Fatalf("path=%s", c.path)
	}
	if got := c.headers.Get("authorization"); got != "Bearer sk-local" {
		t.Fatalf("authorization=%q", got)
	}
	if c.body["model"] != "qwen2.5vl:7b" || c.body["temperature"] != float64(0) {
		t.Fatalf("body=%v", c.body)
	}
	if _, has := c.body["response_format"]; has {
		t.Fatalf("response_format=%v", c.body["response_format"])
	}
	msgs := c.body["messages"].([]any)
	user := msgs[1].(map[string]any)["content"].([]any)
	if user[0].(map[string]any)["type"] != "text" || user[1].(map[string]any)["type"] != "image_url" {
		t.Fatalf("user content=%v", user)
	}
	if url := user[1].(map[string]any)["image_url"].(map[string]any)["url"]; url != "data:image/jpeg;base64,aGVsbG8=" {
		t.Fatalf("image url=%v", url)
	}
	// system 消息不带图片
	if msgs[0].(map[string]any)["content"] != "sys" {
		t.Fatalf("system content=%v", msgs[0])
	}
}

// 对应 TS：OpenAiCompatibleProvider：非 2xx 抛错（由 AiGateway 熔断/降级）
func TestOpenAINon2xx(t *testing.T) {
	srv, _ := fakeServer(t, 503, "boom")
	p := NewOpenAI(OpenAIOptions{BaseURL: srv.URL + "/v1", Model: "m"})
	_, err := p.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}})
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("err=%v", err)
	}
}

func TestOpenAIContentParts(t *testing.T) {
	srv, calls := fakeServer(t, 200, `{"choices":[{"message":{"content":[{"type":"text","text":"{\"a\""},{"type":"text","text":":1}"}]}}]}`)
	p := NewOpenAI(OpenAIOptions{BaseURL: srv.URL})
	out, err := p.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}})
	if err != nil || out != `{"a":1}` {
		t.Fatalf("out=%q err=%v", out, err)
	}
	c := (*calls)[0]
	if c.headers.Get("authorization") != "" {
		t.Fatal("未配置 key 时不应带 authorization")
	}
	// 无图片时 content 为纯字符串
	if c.body["messages"].([]any)[0].(map[string]any)["content"] != "x" {
		t.Fatalf("body=%v", c.body)
	}
}

func TestOllamaChatRequestShape(t *testing.T) {
	srv, calls := fakeServer(t, 200, `{"message":{"role":"assistant","content":"{\"intent\":\"skip\"}"}}`)
	p := NewOllama(OllamaOptions{BaseURL: srv.URL + "/", Model: "qwen2.5vl:7b"})
	out, err := p.Chat(context.Background(), ChatRequest{
		Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "u"}},
		Images:   []string{"aGVsbG8="},
	})
	if err != nil || out != `{"intent":"skip"}` {
		t.Fatalf("out=%q err=%v", out, err)
	}
	c := (*calls)[0]
	if c.path != "/api/chat" {
		t.Fatalf("path=%s", c.path)
	}
	if _, has := c.body["format"]; has || c.body["stream"] != false || c.body["model"] != "qwen2.5vl:7b" {
		t.Fatalf("body=%v", c.body)
	}
	if opts, _ := c.body["options"].(map[string]any); opts["temperature"] != float64(0) || opts["num_ctx"] != float64(8192) {
		t.Fatalf("options=%v", c.body["options"])
	}
	msgs := c.body["messages"].([]any)
	if _, has := msgs[0].(map[string]any)["images"]; has {
		t.Fatal("system 消息不应带图片")
	}
	imgs := msgs[1].(map[string]any)["images"].([]any)
	if len(imgs) != 1 || imgs[0] != "aGVsbG8=" {
		t.Fatalf("images=%v", imgs)
	}
}

func TestOllamaNon2xxAndTimeout(t *testing.T) {
	srv, _ := fakeServer(t, 500, "x")
	p := NewOllama(OllamaOptions{BaseURL: srv.URL})
	if _, err := p.Chat(context.Background(), ChatRequest{}); err == nil || !strings.Contains(err.Error(), "Ollama HTTP 500") {
		t.Fatalf("err=%v", err)
	}

	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(block)
	p2 := NewOllama(OllamaOptions{BaseURL: slow.URL, Timeout: 50 * time.Millisecond})
	start := time.Now()
	if _, err := p2.Chat(context.Background(), ChatRequest{}); err == nil {
		t.Fatal("期望超时错误")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("超时未生效")
	}
}

// ---------------- 网关门禁 / 熔断 ----------------

type fakeProvider struct {
	replies []any // string | error
	calls   int
	last    ChatRequest
}

func (p *fakeProvider) Model() string { return "fake-vlm" }

func (p *fakeProvider) Chat(_ context.Context, req ChatRequest) (string, error) {
	p.calls++
	p.last = req
	idx := p.calls - 1
	if idx >= len(p.replies) {
		idx = len(p.replies) - 1
	}
	switch r := p.replies[idx].(type) {
	case error:
		return "", r
	default:
		return r.(string), nil
	}
}

const testEID = "E18236120202612150438s145daaa6f8"

func extractionJSON(over map[string]string) string {
	m := map[string]string{"doc_type": "pix_receipt", "intent": "skip", "order_no": "", "payment_eid": "", "refund_eid": "", "uncertain_reason": ""}
	for k, v := range over {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func loadPack(t *testing.T) *scenario.ScenarioPack {
	t.Helper()
	pack, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		t.Fatal(err)
	}
	return pack
}

func newGW(t *testing.T, p Provider, mutate func(*Options)) *Gateway {
	t.Helper()
	pack := loadPack(t)
	o := Options{Provider: p, Prompt: pack.Prompt, TextPrompt: pack.TextPrompt, SerialPrompt: pack.SerialPrompt, OrderNoCfg: pack.Config.OrderNo}
	if mutate != nil {
		mutate(&o)
	}
	g, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestExtractJSONObject(t *testing.T) {
	if m := ExtractJSONObject("```json\n{\"intent\":\"skip\"}\n```"); m == nil || m["intent"] != "skip" {
		t.Fatalf("fenced: %v", m)
	}
	if m := ExtractJSONObject("前缀 {\"a\":\"b\"} 后缀"); m == nil || m["a"] != "b" {
		t.Fatalf("embedded: %v", m)
	}
	for _, s := range []string{"不是 JSON", "[1,2]", "{bad}", "}{"} {
		if m := ExtractJSONObject(s); m != nil {
			t.Fatalf("%q 应解析失败: %v", s, m)
		}
	}
}

func TestToExtraction(t *testing.T) {
	ex := ToExtraction(map[string]any{"intent": " query_trx ", "doc_type": "pix_receipt", "order_no": nil})
	if ex == nil || ex.Intent != "query_trx" || ex.OrderNo != "" {
		t.Fatalf("ex=%+v", ex)
	}
	if ToExtraction(map[string]any{"intent": 1}) != nil {
		t.Fatal("非字符串应失败")
	}
	if ToExtraction(map[string]any{"uncertain_reason": strings.Repeat("字", 201)}) != nil {
		t.Fatal("超长应失败")
	}
}

func TestGatewayOK(t *testing.T) {
	p := &fakeProvider{replies: []any{"```json\n" + extractionJSON(map[string]string{"intent": "query_trx", "payment_eid": testEID}) + "\n```"}}
	g := newGW(t, p, nil)
	res := g.Extract(context.Background(), ExtractInput{UserText: "看图", ImageBase64: []string{"aGVsbG8="}})
	if !res.OK || res.Stage != StageOK || res.Attempts != 1 || res.Guardrail == nil || res.Guardrail.PaymentEid != testEID {
		t.Fatalf("res=%+v", res)
	}
	if g.Model() != "fake-vlm" {
		t.Fatal(g.Model())
	}
	// 用户消息内容与图片透传
	if len(p.last.Messages) != 2 || p.last.Messages[0].Role != "system" || !strings.Contains(p.last.Messages[1].Content, "【首行字符数参考】未知") ||
		!strings.Contains(p.last.Messages[1].Content, "【图片】共 1 张") || !reflect.DeepEqual(p.last.Images, []string{"aGVsbG8="}) {
		t.Fatalf("req=%+v", p.last)
	}
}

func TestGatewayStages(t *testing.T) {
	cases := []struct {
		name  string
		reply string
		stage Stage
	}{
		{"bad_json", "不是 JSON", StageBadJSON},
		{"bad_schema", `{"intent":123}`, StageBadSchema},
		{"guardrail", extractionJSON(map[string]string{"intent": "query_order", "order_no": "TX99999999"}), StageGuardrail},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &fakeProvider{replies: []any{c.reply}}
			g := newGW(t, p, nil)
			res := g.Extract(context.Background(), ExtractInput{UserText: "hi"})
			if res.OK || res.Stage != c.stage {
				t.Fatalf("res=%+v", res)
			}
			// 默认 MaxRetries=1：门禁失败重试一次
			if res.Attempts != 2 || p.calls != 2 {
				t.Fatalf("attempts=%d calls=%d", res.Attempts, p.calls)
			}
		})
	}
}

func TestGatewayRetryThenOK(t *testing.T) {
	p := &fakeProvider{replies: []any{"垃圾", extractionJSON(map[string]string{"intent": "skip"})}}
	g := newGW(t, p, nil)
	res := g.Extract(context.Background(), ExtractInput{})
	if !res.OK || res.Attempts != 2 {
		t.Fatalf("res=%+v", res)
	}
}

func TestGatewayPlainEid(t *testing.T) {
	p := &fakeProvider{replies: []any{testEID}}
	g := newGW(t, p, nil)
	res := g.Extract(context.Background(), ExtractInput{UserText: "帮我查下", ImageBase64: []string{"aGVsbG8="}})
	if !res.OK || res.Extraction.Intent != "query_trx" || res.Extraction.PaymentEID != testEID || res.Guardrail == nil || res.Guardrail.PaymentEid != testEID {
		t.Fatalf("res=%+v", res)
	}
}

func TestUnderstandText(t *testing.T) {
	p := &fakeProvider{replies: []any{"trx"}}
	g := newGW(t, p, nil)
	g.opts.TextPrompt = "understand"
	res := g.UnderstandText(context.Background(), "查下凭据")
	if !res.OK || res.Intent != "TRX" || res.Attempts != 1 {
		t.Fatalf("res=%+v", res)
	}
	serial := newGW(t, &fakeProvider{replies: []any{"serial"}}, nil)
	serial.opts.TextPrompt = "understand"
	got := serial.UnderstandText(context.Background(), "查流水")
	if !got.OK || got.Intent != "SERIAL" {
		t.Fatalf("serial=%+v", got)
	}
	if len(p.last.Messages) != 2 || p.last.Messages[0].Content != "understand" || p.last.Messages[1].Content != "查下凭据" || len(p.last.Images) != 0 {
		t.Fatalf("req=%+v", p.last)
	}
}

func TestReadSerialRejectsCredential(t *testing.T) {
	serial := "099c124e-6f13-49c3-aa62-33baac39470b"
	ok := newGW(t, &fakeProvider{replies: []any{serial}}, nil).ReadSerial(context.Background(), SerialReadInput{OcrText: "Codigo da transacao"})
	if !ok.OK || ok.Serial != serial {
		t.Fatalf("serial=%+v", ok)
	}
	bad := newGW(t, &fakeProvider{replies: []any{testEID}}, nil).ReadSerial(context.Background(), SerialReadInput{OcrText: "Codigo da transacao Pix"})
	if !bad.OK || !bad.Skip || bad.Serial != "" {
		t.Fatalf("credential=%+v", bad)
	}
}

func TestGatewayPlainSkipAndHuman(t *testing.T) {
	skip := newGW(t, &fakeProvider{replies: []any{"SKIP"}}, nil).Extract(context.Background(), ExtractInput{UserText: "帮我查下"})
	if !skip.OK || skip.Extraction.Intent != "skip" {
		t.Fatalf("skip=%+v", skip)
	}
	human := newGW(t, &fakeProvider{replies: []any{"HUMAN"}}, nil).Extract(context.Background(), ExtractInput{UserText: "帮我查下"})
	if !human.OK || human.Extraction.Intent != "human" {
		t.Fatalf("human=%+v", human)
	}
}

func TestGatewayProviderErrorNoRetry(t *testing.T) {
	p := &fakeProvider{replies: []any{errors.New("Ollama HTTP 500")}}
	g := newGW(t, p, nil)
	res := g.Extract(context.Background(), ExtractInput{})
	if res.OK || res.Stage != StageProviderError || res.Attempts != 1 || res.Error != "Ollama HTTP 500" {
		t.Fatalf("res=%+v", res)
	}
}

func TestGatewayCircuitBreaker(t *testing.T) {
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	p := &fakeProvider{replies: []any{errors.New("down")}}
	g := newGW(t, p, func(o *Options) {
		o.BreakerThreshold = 2
		o.BreakerCooldown = 10 * time.Second
		o.Now = func() time.Time { return now }
	})
	ctx := context.Background()
	g.Extract(ctx, ExtractInput{})
	g.Extract(ctx, ExtractInput{})
	if p.calls != 2 {
		t.Fatalf("calls=%d", p.calls)
	}
	// 熔断打开：不调用模型
	res := g.Extract(ctx, ExtractInput{})
	if res.Stage != StageCircuitOpen || res.Attempts != 0 || p.calls != 2 {
		t.Fatalf("res=%+v calls=%d", res, p.calls)
	}
	// 冷却结束：半开，放行一次调用
	now = now.Add(10 * time.Second)
	p.replies = []any{extractionJSON(map[string]string{"intent": "skip"})}
	res = g.Extract(ctx, ExtractInput{})
	if !res.OK || p.calls != 3 {
		t.Fatalf("res=%+v calls=%d", res, p.calls)
	}
}

func TestGatewayGuardrailLineJoin(t *testing.T) {
	p := &fakeProvider{replies: []any{extractionJSON(map[string]string{"intent": "query_trx", "payment_eid": testEID})}}
	zero := 0
	g := newGW(t, p, func(o *Options) { o.MaxRetries = &zero })
	n := 30
	res := g.Extract(context.Background(), ExtractInput{OcrLineLen: &n})
	if res.OK || res.Stage != StageGuardrail || res.Guardrail == nil || !contains(res.Guardrail.Violations, "line_join_rule") || res.Attempts != 1 {
		t.Fatalf("res=%+v", res)
	}
	if !strings.Contains(p.last.Messages[1].Content, "【首行字符数参考】30") {
		t.Fatal(p.last.Messages[1].Content)
	}
}

func TestExtractResultJSON(t *testing.T) {
	b, _ := json.Marshal(ExtractResult{Stage: StageBadJSON, Extraction: core.EmptyExtraction()})
	s := string(b)
	for _, k := range []string{`"ok":false`, `"stage":"bad_json"`, `"guardrail":null`, `"attempts":0`, `"raw":""`, `"doc_type":""`} {
		if !strings.Contains(s, k) {
			t.Fatalf("缺少 %s: %s", k, s)
		}
	}
}

// 对应 TS：ocrResultFromLines：取流水号所在首行字符数 + 候选流水号
func TestOcrResultFromLines(t *testing.T) {
	r := OcrResultFromLines([]string{"查询详情", "  " + testEID + "  ", "商户单号：TX12345678"})
	if r.FirstLineLen == nil || *r.FirstLineLen != 32 {
		t.Fatalf("firstLineLen=%v", r.FirstLineLen)
	}
	if !reflect.DeepEqual(r.CandidateEids, []string{testEID}) {
		t.Fatalf("candidates=%v", r.CandidateEids)
	}
	none := OcrResultFromLines([]string{"hello", "world"})
	if none.FirstLineLen != nil || len(none.CandidateEids) != 0 {
		t.Fatalf("none=%+v", none)
	}
}

func TestTesseractInjectedRun(t *testing.T) {
	ts := NewTesseract("")
	var gotArgs []string
	var gotStdin []byte
	ts.Run = func(_ context.Context, bin string, args []string, stdin []byte) ([]byte, error) {
		gotArgs, gotStdin = args, stdin
		return []byte("查询详情\r\n" + testEID + "\r\n"), nil
	}
	res, err := ts.Recognize(context.Background(), "aGVsbG8=", "image/jpeg")
	if err != nil || res == nil || res.FirstLineLen == nil || *res.FirstLineLen != 32 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if !reflect.DeepEqual(gotArgs, []string{"stdin", "stdout", "-l", "eng"}) || string(gotStdin) != "hello" {
		t.Fatalf("args=%v stdin=%q", gotArgs, gotStdin)
	}
	// 执行失败 → nil（降级为无 OCR 结果）
	ts.Run = func(context.Context, string, []string, []byte) ([]byte, error) { return nil, errors.New("x") }
	if res, err := ts.Recognize(context.Background(), "aGVsbG8=", ""); res != nil || err != nil {
		t.Fatalf("res=%v err=%v", res, err)
	}
	// 缺可执行文件 → nil
	missing := &Tesseract{Lang: "eng", Bin: "tesseract-not-installed-xyz"}
	if res, err := missing.Recognize(context.Background(), "aGVsbG8=", ""); res != nil || err != nil {
		t.Fatalf("res=%v err=%v", res, err)
	}
}

func TestTesseractReal(t *testing.T) {
	ts := NewTesseract("eng")
	if !ts.Available() {
		t.Skip("本机未安装 tesseract")
	}
	// 1x1 PNG：只验证能跑通、不报错
	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	if _, err := ts.Recognize(context.Background(), png, "image/png"); err != nil {
		t.Fatal(err)
	}
}

func TestNewFromConfig(t *testing.T) {
	pack := loadPack(t)
	cfg := config.FromEnv(func(string) string { return "" })
	g, err := NewFromConfig(cfg, pack)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := g.provider.(*Ollama); !ok || g.Model() != "qwen2.5vl:7b" {
		t.Fatalf("默认应为 Ollama: %T %s", g.provider, g.Model())
	}
	cfg.AIProvider = "openai"
	cfg.AIModel = "local-vl"
	g, err = NewFromConfig(cfg, pack)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := g.provider.(*OpenAI); !ok || g.Model() != "local-vl" {
		t.Fatalf("应为 OpenAI: %T %s", g.provider, g.Model())
	}
	cfg.AIProvider = "bogus"
	if _, err := NewFromConfig(cfg, pack); err == nil {
		t.Fatal("未知 provider 应报错")
	}
}
