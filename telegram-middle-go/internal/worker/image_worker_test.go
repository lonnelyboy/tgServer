package worker

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"telegram-cs-go/internal/ai"
	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/media"
	"telegram-cs-go/internal/service"
)

// 对应 TS tests/imageWorker.test.ts。

const (
	eid      = "E18236120202612150438s145daaa6f8"
	eidOther = "E99999920202612150438s145daaa6f8"
	did      = "D18236120202612150438s145daaa6f8"
)

var photo = []domain.MediaRef{{MediaKey: "photo:1001:1"}}

// fakeProvider 按顺序返回预设回复（string 或 error），超出后重复最后一个。
type fakeProvider struct {
	replies []any
	calls   int
}

func (p *fakeProvider) Model() string { return "fake-vlm" }

func (p *fakeProvider) Chat(context.Context, ai.ChatRequest) (string, error) {
	p.calls++
	idx := min(p.calls-1, len(p.replies)-1)
	if err, ok := p.replies[idx].(error); ok {
		return "", err
	}
	return p.replies[idx].(string), nil
}

// fakeOcr 固定返回一个 OCR 结果。
type fakeOcr struct{ res *ai.OcrResult }

func (f fakeOcr) Recognize(context.Context, string, string) (*ai.OcrResult, error) { return f.res, nil }

type mapOcr struct{ byImage map[string]*ai.OcrResult }

func (f mapOcr) Recognize(_ context.Context, imageBase64, _ string) (*ai.OcrResult, error) {
	return f.byImage[imageBase64], nil
}

func ocrOf(id string) fakeOcr {
	n := 32
	return fakeOcr{res: &ai.OcrResult{Lines: []string{id}, FirstLineLen: &n, CandidateEids: []string{id}}}
}

func jsonReply(over map[string]string) string {
	m := map[string]string{"doc_type": "pix_receipt", "intent": "skip", "order_no": "", "payment_eid": "", "refund_eid": "", "uncertain_reason": ""}
	for k, v := range over {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

type workerOpts struct {
	replies   []any
	noGateway bool
	ocr       ai.OcrEngine
}

func makeWorker(t *testing.T, h *harness, o workerOpts) (*ImageWorker, *media.MemoryStore) {
	t.Helper()
	store := media.NewMemoryStore()
	var gw Extractor
	if !o.noGateway {
		replies := o.replies
		if replies == nil {
			replies = []any{jsonReply(map[string]string{"intent": "query_trx", "payment_eid": eid})}
		}
		zero := 0
		g, err := ai.New(ai.Options{
			Provider:     &fakeProvider{replies: replies},
			Prompt:       h.pack.Prompt,
			TextPrompt:   h.pack.TextPrompt,
			SerialPrompt: h.pack.SerialPrompt,
			OrderNoCfg:   h.pack.Config.OrderNo,
			MaxRetries:   &zero,
		})
		if err != nil {
			t.Fatal(err)
		}
		gw = g
	}
	w, err := New(Options{
		Repo:     h.repo,
		Settings: h.settings,
		Pack:     h.pack,
		Media:    store,
		Gateway:  gw,
		Ocr:      o.ocr,
		Now:      h.clock.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return w, store
}

func photoTask(t *testing.T, h *harness, store *media.MemoryStore, text string) (domain.InboundEvent, service.IntakeResult) {
	t.Helper()
	// 测试夹具关闭抖动，图片会立刻进入识别。
	ev := h.userEvent(func(e *domain.InboundEvent) {
		e.MsgType = domain.MsgPhoto
		e.Media = photo
		e.Text = text
	})
	r := h.handle(t, ev)
	if err := store.Put(context.Background(), "photo:1001:1", media.Item{Base64: "aGVsbG8=", Mime: "image/jpeg"}); err != nil {
		t.Fatal(err)
	}
	return ev, r
}

func tick(t *testing.T, w *ImageWorker) TickResult {
	t.Helper()
	res, err := w.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	return res
}

func eq[T comparable](t *testing.T, name string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

// 图片消息落 NEW 任务并返回 DEFERRED；纯文字闲聊直接忽略不落任务
func TestPhotoDeferredAndTextIgnored(t *testing.T) {
	h := makeHarness(t, nil)
	ev := h.userEvent(func(e *domain.InboundEvent) {
		e.MsgType = domain.MsgPhoto
		e.Media = photo
		e.Text = "回单"
	})
	r := h.handle(t, ev)
	eq(t, "action", r.Action, service.IntakeDeferred)
	eq(t, "reason", r.Reason, "needs_l1_l2")
	task := h.task(t, r.TaskID)
	eq(t, "state", task.State, domain.StateNew)
	eq(t, "intent", task.Payload["intent"], any("GENERAL"))
	_ = ev

	r2 := h.handle(t, h.userEvent(func(e *domain.InboundEvent) { e.Text = "你好呀" }))
	eq(t, "action", r2.Action, service.IntakeIgnored)
	eq(t, "reason", r2.Reason, "chitchat")
	eq(t, "taskId", r2.TaskID, "")
}

// L1 OCR 直通：合法唯一 E 号不调 VLM
func TestL1OcrFastPathTrx(t *testing.T) {
	h := makeHarness(t, nil)
	lineLen := 32
	w, store := makeWorker(t, h, workerOpts{
		noGateway: true,
		ocr: fakeOcr{res: &ai.OcrResult{
			Lines:         []string{eid},
			FirstLineLen:  &lineLen,
			CandidateEids: []string{eid},
		}},
	})
	_, r := photoTask(t, h, store, "")
	res := tick(t, w)
	eq(t, "cmdsQueued", res.CmdsQueued, 1)
	eq(t, "humanized", res.Humanized, 0)
	task := h.task(t, r.TaskID)
	eq(t, "source", task.Payload["source"], any("BankFlow"))
	eq(t, "imageEid", task.Payload["imageEid"], any(eid))
	logs := h.repo.Logs()
	found := false
	for _, l := range logs {
		if l.TierUsed == "L1" && strings.Contains(l.Reason, "L1_cmd") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected L1 log, got %+v", logs)
	}
}

func TestCaptionCredentialPhotoUsesOcr(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{
		replies: []any{"TRX"},
		ocr:     ocrOf(eid),
	})
	_, r := photoTask(t, h, store, "查下凭据")
	eq(t, "cmdsQueued", tick(t, w).CmdsQueued, 1)
	eq(t, "imageEid", h.task(t, r.TaskID).Payload["imageEid"], any(eid))
	found := false
	for _, l := range h.repo.Logs() {
		if l.TierUsed == "L1" && strings.Contains(l.Reason, "L1_cmd:trx") {
			found = true
			break
		}
		if l.TierUsed == "L2_VISION" {
			t.Fatalf("credential photo should not use vision, got %+v", l)
		}
	}
	if !found {
		t.Fatalf("expected L1 log, got %+v", h.repo.Logs())
	}
}

// OCR/VLM 识别为 query_trx → 自动发 /trx → 机器人回包 → R12a 回商户单号
func TestQueryTrxFlow(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{ocr: ocrOf(eid)})
	ev, r := photoTask(t, h, store, "")

	res := tick(t, w)
	eq(t, "claimed", res.Claimed, 1)
	eq(t, "cmdsQueued", res.CmdsQueued, 1)
	eq(t, "humanized", res.Humanized, 0)

	task := h.task(t, r.TaskID)
	eq(t, "state", task.State, domain.StateCmdPending)
	eq(t, "source", task.Payload["source"], any("BankFlow"))
	eq(t, "imageState", task.Payload["imageState"], any("HAS_E"))
	eq(t, "imageEid", task.Payload["imageEid"], any(eid))
	eq(t, "intent", task.Payload["intent"], any("TRX_IMAGE_QUERY"))
	if task.DeadlineAt == nil {
		t.Fatal("deadlineAt 应已设置")
	}

	cmds := pullAndAck(t, h)
	eq(t, "len(cmds)", len(cmds), 1)
	eq(t, "actionType", cmds[0].ActionType, domain.OutboundSendCmd)
	eq(t, "command", cmds[0].Payload["command"], any("/trx "+eid))
	eq(t, "replyToMsgId", cmds[0].ReplyToMsgID, ev.MsgID) // 引用原图

	t2 := h.task(t, r.TaskID)
	eq(t, "state", t2.State, domain.StateWaitingBotReply)
	bot := h.botEvent(func(e *domain.InboundEvent) {
		e.Text = "商户单号：408411304269713408\n银行流水号：" + eid + "\n订单状态：SUCCESS 回调成功"
		e.ReplyToMsgID = payloadInt64(t, t2.Payload, "cmdMsgId")
	})
	decided := h.handle(t, bot)
	eq(t, "ruleId", decided.RuleID, "R12a")
	eq(t, "replyText", decided.ReplyText, "408411304269713408")
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateReplied)

	// 已处理过的任务不会再次被拉起
	eq(t, "scanned", tick(t, w).Scanned, 0)
	// 日志记录了模型与 tier
	var found *domain.MessageLogInput
	for _, l := range h.repo.Logs() {
		if l.TierUsed == "L1" && l.Status == domain.LogReplied {
			l := l
			found = &l
			break
		}
	}
	if found == nil {
		t.Fatal("缺少 L1 REPLIED 日志")
	}
	eq(t, "modelUsed", found.ModelUsed, "")
	eq(t, "commandSent", found.CommandSent, "/trx "+eid)
}

// 有文字时先理解文字；订单号查单不再因为图里有 E 就改发 /trx
func TestQueryOrderMismatch(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{
		replies: []any{"QUERY"},
		ocr:     fakeOcr{res: &ai.OcrResult{CandidateEids: []string{eid}}},
	})
	_, r := photoTask(t, h, store, "")
	if err := h.repo.PatchTask(context.Background(), r.TaskID, domain.TaskPatch{Payload: map[string]any{"userText": "订单号：TX12345678 查一下"}}); err != nil {
		t.Fatal(err)
	}

	eq(t, "cmdsQueued", tick(t, w).CmdsQueued, 1)
	eq(t, "command", pullAll(t, h)[0].Payload["command"], any("/query TX12345678"))
}

// 文字被理解成查订单号时，程序从用户文字拼接订单号并发 /query
func TestPlainSkipUsesOrderNoFromText(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{
		replies: []any{"QUERY"},
		ocr:     fakeOcr{res: &ai.OcrResult{CandidateEids: []string{"NOT_A_VALID_EID"}}},
	})
	_, r := photoTask(t, h, store, "")
	if err := h.repo.PatchTask(context.Background(), r.TaskID, domain.TaskPatch{Payload: map[string]any{"userText": "订单号：TX12345678 查一下"}}); err != nil {
		t.Fatal(err)
	}
	eq(t, "cmdsQueued", tick(t, w).CmdsQueued, 1)
	eq(t, "command", pullAll(t, h)[0].Payload["command"], any("/query TX12345678"))
}

func TestVagueCheckPhrase(t *testing.T) {
	if !vagueCheckDefaultsToTrx("查下") || !vagueCheckDefaultsToTrx("帮我查一下") || !vagueCheckDefaultsToTrx("please check") {
		t.Fatal("vague check should default to trx")
	}
	if vagueCheckDefaultsToTrx("查流水") || vagueCheckDefaultsToTrx("查下凭据") || vagueCheckDefaultsToTrx("查订单") {
		t.Fatal("explicit request should not use the vague default")
	}
}

func TestVagueCheckDefaultsToTrx(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{
		noGateway: true,
		ocr:       ocrOf(eid),
	})
	_, r := photoTask(t, h, store, "查下")
	eq(t, "cmdsQueued", tick(t, w).CmdsQueued, 1)
	eq(t, "imageEid", h.task(t, r.TaskID).Payload["imageEid"], any(eid))
	eq(t, "command", pullAll(t, h)[0].Payload["command"], any("/trx "+eid))
	for _, l := range h.repo.Logs() {
		if l.ModelUsed != "" || l.TierUsed == "L2_VISION" || l.TierUsed == "L2_TEXT" {
			t.Fatalf("查下 should query the image without AI, got %+v", l)
		}
	}
}

func TestTextWantsSerialDoesNotSendTrx(t *testing.T) {
	h := makeHarness(t, nil)
	serial := "099c124e-6f13-49c3-aa62-33baac39470b"
	w, store := makeWorker(t, h, workerOpts{
		replies: []any{"SERIAL", serial},
		ocr: fakeOcr{res: &ai.OcrResult{Lines: []string{
			"Codigo da transacaoPagbank",
			"099c124e-6f13-49c3-aa62-33baac3",
			"9470b",
			"Codigo da transacaoPix",
			eid,
		}}},
	})
	_, r := photoTask(t, h, store, "查流水")
	res := tick(t, w)
	eq(t, "cmdsQueued", res.CmdsQueued, 0)
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateSkipped)
	eq(t, "outbound", len(pullAll(t, h)), 0)
}

func TestTextWantsSerialDoesNotReplyCredential(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{
		replies: []any{"SERIAL", eid},
		ocr:     fakeOcr{res: &ai.OcrResult{Lines: []string{eid}, CandidateEids: []string{eid}}},
	})
	_, r := photoTask(t, h, store, "查流水")
	res := tick(t, w)
	eq(t, "cmdsQueued", res.CmdsQueued, 0)
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateSkipped)
	eq(t, "outbound", len(pullAll(t, h)), 0)
}

// OCR/VLM 识别为 ask_order_no（只有 D 号）→ 回追问话术；用户补订单号 → /query 且来源切为 OrderNumber
func TestAskOrderNoFlow(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{ocr: ocrOf(did)})
	ev, r := photoTask(t, h, store, "")

	eq(t, "asksSent", tick(t, w).AsksSent, 1)
	task := h.task(t, r.TaskID)
	eq(t, "state", task.State, domain.StateAwaitingOrderNo)
	eq(t, "source", task.Payload["source"], any("RefundAskOrderNumber"))
	eq(t, "imageState", task.Payload["imageState"], any("ONLY_D"))
	ask := pullAll(t, h)[0]
	eq(t, "actionType", ask.ActionType, domain.OutboundSendReply)
	eq(t, "text", ask.Payload["text"], any("请提供正确的订单号"))
	eq(t, "ask", ask.Payload["ask"], any(true))
	eq(t, "replyToMsgId", ask.ReplyToMsgID, ev.MsgID)
	sent := int64(61001)
	if _, err := h.outbound.Ack(context.Background(), ask.IdempotencyKey, service.OutboundAckInput{OK: true, SentMsgID: &sent}); err != nil {
		t.Fatal(err)
	}
	eq(t, "askMsgId", payloadInt64(t, h.task(t, r.TaskID).Payload, "askMsgId"), int64(61001))

	reply := h.handle(t, h.userEvent(func(e *domain.InboundEvent) { e.Text = "订单号 THRP1234567890"; e.ReplyToMsgID = 61001 }))
	eq(t, "action", reply.Action, service.IntakeOrderProvided)
	after := h.task(t, r.TaskID)
	eq(t, "state", after.State, domain.StateCmdPending)
	eq(t, "source", after.Payload["source"], any("OrderNumber"))
	eq(t, "command", pullAll(t, h)[0].Payload["command"], any("/query THRP1234567890"))
}

func TestCredentialPhotoWithoutOcrCredentialSkips(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{replies: []any{"TRX"}})
	_, r := photoTask(t, h, store, "查下凭据")
	eq(t, "skipped", tick(t, w).Skipped, 1)
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateSkipped)
	eq(t, "outbound", len(pullAll(t, h)), 0)
}

func TestCredentialPhotoLineJoinDoesNotSendTrx(t *testing.T) {
	h := makeHarness(t, nil)
	n := 30
	ocr := fakeOcr{res: &ai.OcrResult{Lines: []string{"E1823612020261215"}, FirstLineLen: &n, CandidateEids: []string{eid}}}
	w, store := makeWorker(t, h, workerOpts{replies: []any{"TRX"}, ocr: ocr})
	_, r := photoTask(t, h, store, "查下凭据")
	res := tick(t, w)
	eq(t, "cmdsQueued", res.CmdsQueued, 0)
	eq(t, "skipped", res.Skipped, 1)
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateSkipped)
	eq(t, "outbound", len(pullAll(t, h)), 0)
}

func TestPurePhotoWithoutCredentialDoesNotCallAI(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{
		noGateway: true,
		replies:   []any{jsonReply(map[string]string{"intent": "query_trx", "payment_eid": eid})},
	})
	_, r := photoTask(t, h, store, "")
	res := tick(t, w)
	eq(t, "cmdsQueued", res.CmdsQueued, 0)
	eq(t, "humanized", res.Humanized, 0)
	eq(t, "skipped", res.Skipped, 1)
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateSkipped)
	eq(t, "outbound", len(pullAll(t, h)), 0)
}

func TestPureAlbumOcrUsesEveryImage(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{
		noGateway: true,
		ocr: mapOcr{byImage: map[string]*ai.OcrResult{
			"Zmlyc3Q=": {Lines: []string{"no credential"}, CandidateEids: []string{}},
			"c2Vjb25k": {Lines: []string{eid}, CandidateEids: []string{eid}},
		}},
	})
	r := h.handle(t, h.userEvent(func(e *domain.InboundEvent) {
		e.MsgType = domain.MsgAlbum
		e.Media = []domain.MediaRef{{MediaKey: "photo:1001:1"}, {MediaKey: "photo:1001:2"}}
		e.Text = ""
	}))
	if err := store.Put(context.Background(), "photo:1001:1", media.Item{Base64: "Zmlyc3Q=", Mime: "image/jpeg"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(context.Background(), "photo:1001:2", media.Item{Base64: "c2Vjb25k", Mime: "image/jpeg"}); err != nil {
		t.Fatal(err)
	}
	eq(t, "cmdsQueued", tick(t, w).CmdsQueued, 1)
	eq(t, "imageEid", h.task(t, r.TaskID).Payload["imageEid"], any(eid))
}

// AI 输出非法 JSON → HUMAN + 工单 ai_bad_json
func TestAiBadJSON(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{replies: []any{"不是 JSON"}})
	_, r := photoTask(t, h, store, "查下凭据")
	eq(t, "humanized", tick(t, w).Humanized, 1)
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateHuman)
	eq(t, "reason", h.repo.Tickets()[0].Input.Reason, "ai_bad_json")
}

// 图片没上传到缓存 → HUMAN + 工单 media_missing
func TestMediaMissing(t *testing.T) {
	h := makeHarness(t, nil)
	w, _ := makeWorker(t, h, workerOpts{})
	r := h.handle(t, h.userEvent(func(e *domain.InboundEvent) {
		e.MsgType = domain.MsgPhoto
		e.Media = photo
		e.Text = "回单"
	}))
	eq(t, "humanized", tick(t, w).Humanized, 1)
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateHuman)
	eq(t, "reason", h.repo.Tickets()[0].Input.Reason, "media_missing")
}

// 未配置 AI 网关 → HUMAN + 工单 ai_not_configured
func TestAiNotConfigured(t *testing.T) {
	h := makeHarness(t, nil)
	w, store := makeWorker(t, h, workerOpts{noGateway: true})
	_, r := photoTask(t, h, store, "查下凭据")
	eq(t, "humanized", tick(t, w).Humanized, 1)
	eq(t, "reason", h.repo.Tickets()[0].Input.Reason, "ai_not_configured")
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateHuman)
}

// 影子模式：只记录 SHADOW，不发命令、不建工单
func TestShadowMode(t *testing.T) {
	h := makeHarness(t, func(p *domain.GroupPolicy) { p.TestRecognize = true })
	w, store := makeWorker(t, h, workerOpts{ocr: ocrOf(eid)})
	_, r := photoTask(t, h, store, "")
	res := tick(t, w)
	eq(t, "shadowed", res.Shadowed, 1)
	eq(t, "cmdsQueued", res.CmdsQueued, 0)
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateSkipped)
	eq(t, "outbound", len(pullAll(t, h)), 0)
	eq(t, "tickets", len(h.repo.Tickets()), 0)
	var cmd string
	for _, l := range h.repo.Logs() {
		if l.Status == domain.LogShadow {
			cmd = l.CommandSent
			break
		}
	}
	eq(t, "shadow commandSent", cmd, "/trx "+eid)
}

// buildPlan 纯函数：缺字段时转人工
func TestBuildPlan(t *testing.T) {
	h := makeHarness(t, nil)
	w, _ := makeWorker(t, h, workerOpts{})
	empty := PlanFields{}
	cases := []struct {
		intent string
		f      PlanFields
		want   Plan
	}{
		{"query_trx", empty, Plan{Kind: PlanHuman, Reason: "missing_payment_eid"}},
		{"query_order", empty, Plan{Kind: PlanHuman, Reason: "missing_order_no"}},
		{"ask_order_no", empty, Plan{Kind: PlanHuman, Reason: "missing_refund_eid"}},
		{"ask_order_no", PlanFields{RefundEid: did}, Plan{Kind: PlanAsk, RefundEid: did}},
	}
	for _, c := range cases {
		if got := w.BuildPlan(c.intent, c.f, ""); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("BuildPlan(%s) = %+v, want %+v", c.intent, got, c.want)
		}
	}
	p2 := w.BuildPlan("query_order", PlanFields{OrderNo: "TX12345678"}, "")
	eq(t, "kind", p2.Kind, PlanCmd)
	eq(t, "command", p2.Command, "/query TX12345678")
	eq(t, "imageState", p2.ImageState, domain.ImageNone)
}

func TestBuildPlanFeatureOff(t *testing.T) {
	h := makeHarness(t, nil)
	h.pack.Config.Features = core.FeaturesTrxOnly()
	w, _ := makeWorker(t, h, workerOpts{})
	if got := w.BuildPlan("query_order", PlanFields{OrderNo: "TX12345678"}, ""); got.Kind != PlanSkip || got.Reason != "feature_off:query" {
		t.Fatalf("query off: %+v", got)
	}
	if got := w.BuildPlan("ask_order_no", PlanFields{RefundEid: did}, ""); got.Kind != PlanSkip || got.Reason != "feature_off:ask_order" {
		t.Fatalf("ask_order off: %+v", got)
	}
	if got := w.BuildPlan("query_trx", PlanFields{PaymentEid: eid}, ""); got.Kind != PlanCmd || got.CmdKind != "trx" {
		t.Fatalf("trx on: %+v", got)
	}
}

// ---------------- Go 版补充用例 ----------------

// 处理过程中出错 → HUMAN + 工单 worker_error（日志 FAILED）
type errMedia struct{}

func (errMedia) Put(context.Context, string, media.Item) error { return nil }
func (errMedia) Get(context.Context, string) (*media.Item, error) {
	return nil, errors.New("db down")
}

func TestWorkerErrorHumanized(t *testing.T) {
	h := makeHarness(t, nil)
	w, err := New(Options{Repo: h.repo, Settings: h.settings, Pack: h.pack, Media: errMedia{}, Now: h.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	r := h.handle(t, h.userEvent(func(e *domain.InboundEvent) {
		e.MsgType = domain.MsgPhoto
		e.Media = photo
		e.Text = "回单"
	}))
	res := tick(t, w)
	eq(t, "humanized", res.Humanized, 1)
	eq(t, "state", h.task(t, r.TaskID).State, domain.StateHuman)
	eq(t, "reason", h.repo.Tickets()[0].Input.Reason, "worker_error:db down")
	var failed bool
	for _, l := range h.repo.Logs() {
		if l.Status == domain.LogFailed {
			failed = true
		}
	}
	if !failed {
		t.Fatal("应记录 FAILED 日志")
	}
}

// 带类型的 nil 网关视为未配置；TickResult JSON 字段与 TS 一致
func TestTypedNilGatewayAndJSON(t *testing.T) {
	h := makeHarness(t, nil)
	var g *ai.Gateway
	w, err := New(Options{Repo: h.repo, Settings: h.settings, Pack: h.pack, Media: media.NewMemoryStore(), Gateway: g})
	if err != nil {
		t.Fatal(err)
	}
	if w.gateway != nil {
		t.Fatal("typed nil 应被视为未配置")
	}
	if _, err := New(Options{}); err == nil {
		t.Fatal("缺必填项应报错")
	}
	b, _ := json.Marshal(TickResult{Details: []Detail{{TaskID: "1:2", Outcome: OutcomeCmd, Reason: "/trx x"}}})
	want := `{"scanned":0,"claimed":0,"cmdsQueued":0,"asksSent":0,"humanized":0,"skipped":0,"shadowed":0,"details":[{"taskId":"1:2","outcome":"CMD","reason":"/trx x"}]}`
	eq(t, "json", string(b), want)
}
