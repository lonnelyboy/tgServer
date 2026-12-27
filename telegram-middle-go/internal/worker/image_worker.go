// Package worker L1/L2 图片流水线 worker（对应 TS src/workers/imageWorker.ts）：
//
//	拉取 NEW 任务（intake 对图片消息落库）→ 条件抢占 L1_PROCESSING → 取图（media.Store）
//	→ L1 OCR（可选，给护栏提供首行字符数/候选流水号）→ L2 AI 网关 Extract（VLM + 门禁 + 护栏）
//	→ 按 intent 生成动作：
//	    query_trx     → 发 /trx <EID>   → CMD_PENDING → WAITING_BOT_REPLY
//	    query_order   → 发 /query <单号> → CMD_PENDING → WAITING_BOT_REPLY
//	    ask_order_no  → 回「请提供正确的订单号」→ AWAITING_ORDER_NO
//	    skip          → SKIPPED
//	    human / 任何门禁或护栏失败 → HUMAN + 工单
//
// 影子模式（policy.TestRecognize）：只记录 SHADOW 日志，不发命令/回复、不建工单。
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"telegram-cs-go/internal/ai"
	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/media"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
	"telegram-cs-go/internal/service"
)

// Extractor AI 网关抽象（*ai.Gateway 实现；测试可注入假网关）。
type Extractor interface {
	Model() string
	Extract(ctx context.Context, input ai.ExtractInput) ai.ExtractResult
	UnderstandText(ctx context.Context, userText string) ai.TextIntentResult
	ReadSerial(ctx context.Context, input ai.SerialReadInput) ai.SerialReadResult
}

// Options 对应 TS ImageWorkerOptions。
type Options struct {
	Repo     repo.Repository
	Settings *service.SettingsService
	Pack     *scenario.ScenarioPack
	Media    media.Store
	// Gateway 未配置（nil）时，所有图片任务转 HUMAN 并记录 ai_not_configured。
	Gateway Extractor
	// Ocr 可空（无 OCR 结果时护栏按未知降级）。
	Ocr      ai.OcrEngine
	LiveFeed *service.LiveFeed
	Now      func() time.Time
	// BotReplyTimeoutSec 0 → 90；AskTimeoutSec 0 → 120；BatchSize 0 → 10。
	BotReplyTimeoutSec int
	AskTimeoutSec      int
	BatchSize          int
}

// Outcome 单个任务的处理结果。
type Outcome string

const (
	OutcomeCmd     Outcome = "CMD"
	OutcomeAsk     Outcome = "ASK"
	OutcomeSkipped Outcome = "SKIPPED"
	OutcomeHuman   Outcome = "HUMAN"
	OutcomeShadow  Outcome = "SHADOW"
	OutcomeFailed  Outcome = "FAILED"
)

// Detail 对应 TS ImageWorkerDetail。
type Detail struct {
	TaskID  string  `json:"taskId"`
	Outcome Outcome `json:"outcome"`
	Reason  string  `json:"reason,omitempty"`
}

// TickResult 对应 TS ImageWorkerTickResult。
type TickResult struct {
	Scanned    int      `json:"scanned"`
	Claimed    int      `json:"claimed"`
	CmdsQueued int      `json:"cmdsQueued"`
	AsksSent   int      `json:"asksSent"`
	Humanized  int      `json:"humanized"`
	Skipped    int      `json:"skipped"`
	Shadowed   int      `json:"shadowed"`
	Details    []Detail `json:"details"`
}

// PlanKind 动作计划类型。
type PlanKind string

const (
	PlanSkip  PlanKind = "SKIP"
	PlanHuman PlanKind = "HUMAN"
	PlanCmd   PlanKind = "CMD"
	PlanAsk   PlanKind = "ASK"
)

// Plan 对应 TS WorkerPlan 联合类型（按 Kind 取用字段）：
//
//	SKIP  : Reason
//	HUMAN : Reason, Detail
//	CMD   : CmdKind, Command, Intent, Source, ImageState, ImageEid, OrderNo, OrderType
//	ASK   : RefundEid
type Plan struct {
	Kind       PlanKind          `json:"kind"`
	Reason     string            `json:"reason,omitempty"`
	Detail     string            `json:"detail,omitempty"`
	CmdKind    string            `json:"cmdKind,omitempty"`
	Command    string            `json:"command,omitempty"`
	Intent     string            `json:"intent,omitempty"`
	Source     domain.Source     `json:"source,omitempty"`
	ImageState domain.ImageState `json:"imageState,omitempty"`
	ImageEid   string            `json:"imageEid,omitempty"`
	OrderNo    string            `json:"orderNo,omitempty"`
	OrderType  domain.OrderType  `json:"orderType,omitempty"`
	RefundEid  string            `json:"refundEid,omitempty"`
}

// PlanFields BuildPlan 的输入（护栏修正后的字段）。
type PlanFields struct {
	OrderNo    string
	PaymentEid string
	RefundEid  string
}

// ImageWorker 图片流水线 worker。
type ImageWorker struct {
	repo     repo.Repository
	settings *service.SettingsService
	pack     *scenario.ScenarioPack
	media    media.Store
	gateway  Extractor
	ocr      ai.OcrEngine
	now      func() time.Time
	opts     Options
}

// New 创建 worker；Repo / Settings / Pack / Media 必填。
func New(opts Options) (*ImageWorker, error) {
	if opts.Repo == nil || opts.Settings == nil || opts.Pack == nil || opts.Media == nil {
		return nil, errors.New("worker: Repo / Settings / Pack / Media 不能为空")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &ImageWorker{
		repo:     opts.Repo,
		settings: opts.Settings,
		pack:     opts.Pack,
		media:    opts.Media,
		gateway:  nilIfTypedNil(opts.Gateway),
		ocr:      nilIfTypedNil(opts.Ocr),
		now:      now,
		opts:     opts,
	}, nil
}

func (w *ImageWorker) botReplyTimeoutSec() int {
	if w.pack != nil {
		if sec := w.pack.BotReplyTimeoutSec(); sec > 0 {
			return sec
		}
	}
	if w.opts.BotReplyTimeoutSec > 0 {
		return w.opts.BotReplyTimeoutSec
	}
	return 90
}

// nilIfTypedNil 防止 (*ai.Gateway)(nil) 之类「带类型的 nil」被当成已配置。
func nilIfTypedNil[T any](v T) T {
	rv := reflect.ValueOf(&v).Elem()
	if rv.Kind() == reflect.Interface && !rv.IsNil() {
		inner := rv.Elem()
		switch inner.Kind() {
		case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
			if inner.IsNil() {
				var zero T
				return zero
			}
		}
	}
	return v
}

// Tick 处理一批 NEW 任务。单个任务处理出错时转 HUMAN（worker_error:…，日志记 FAILED）；
// 只有转人工本身也失败（仓储不可用）时才返回 error（附带已处理部分的结果）。
func (w *ImageWorker) Tick(ctx context.Context) (TickResult, error) {
	result := TickResult{Details: []Detail{}}
	batch := w.opts.BatchSize
	if batch <= 0 {
		batch = 10
	}
	tasks, err := w.repo.ListTasksByState(ctx, domain.StateNew, batch)
	if err != nil {
		return result, err
	}
	result.Scanned = len(tasks)
	for _, t := range tasks {
		claimed, err := w.repo.ClaimTask(ctx, t.TaskID, domain.StateNew, domain.StateL1Processing)
		if err != nil {
			return result, err
		}
		if !claimed {
			continue
		}
		result.Claimed++
		fresh := t
		fresh.State = domain.StateL1Processing
		if got, err := w.repo.GetTask(ctx, t.TaskID); err == nil && got != nil {
			fresh = *got
		}
		detail, err := w.processTask(ctx, fresh)
		if err != nil {
			detail, err = w.humanize(ctx, fresh, nil, "worker_error:"+err.Error(), "", true, logMeta{})
			if err != nil {
				return result, err
			}
		}
		result.Details = append(result.Details, detail)
		switch detail.Outcome {
		case OutcomeCmd:
			result.CmdsQueued++
		case OutcomeAsk:
			result.AsksSent++
		case OutcomeHuman:
			result.Humanized++
		case OutcomeSkipped:
			result.Skipped++
		case OutcomeShadow:
			result.Shadowed++
		}
	}
	return result, nil
}

type logMeta struct {
	modelUsed string
	aiRawJSON string
}

func mediaKeys(v any) []string {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var list []struct {
		MediaKey any `json:"mediaKey"`
	}
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, item := range list {
		key, _ := item.MediaKey.(string)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

func payloadString(p map[string]any, key string) string {
	s, _ := p[key].(string)
	return s
}

func vagueCheckDefaultsToTrx(text string) bool {
	s := strings.ToLower(strings.TrimSpace(text))
	s = strings.NewReplacer(
		" ", "", "\n", "", "\t", "",
		"，", "", ",", "", "。", "", ".", "",
		"！", "", "!", "", "？", "", "?", "", "、", "",
	).Replace(s)
	if s == "" {
		return false
	}
	for _, marker := range []string{"流水", "订单", "serial", "order", "凭据"} {
		if strings.Contains(s, marker) {
			return false
		}
	}
	switch s {
	case "查下", "查一下", "查一查", "帮我查下", "帮我查一下", "帮忙查下", "帮忙查一下",
		"看下", "看一下", "核对下", "核对一下", "确认下", "确认一下",
		"麻烦查下", "麻烦查一下", "请查下", "请查一下",
		"check", "pleasecheck", "plzcheck", "checkit", "lookup",
		"verifica", "verificar", "confere", "conferir":
		return true
	}
	return false
}

func (w *ImageWorker) processTask(ctx context.Context, task domain.TaskRecord) (Detail, error) {
	policy, err := w.repo.GetPolicy(ctx, task.ChatID)
	if err != nil {
		return Detail{}, err
	}
	userText := payloadString(task.Payload, "userText")
	keys := mediaKeys(task.Payload["media"])
	if len(keys) == 0 {
		return w.finishSkipLike(ctx, task, "no_media", policy)
	}

	if strings.TrimSpace(userText) == "" || vagueCheckDefaultsToTrx(userText) {
		return w.processPureImages(ctx, task, policy, keys)
	}

	item, err := w.media.Get(ctx, keys[0])
	if err != nil {
		return Detail{}, err
	}
	if item == nil {
		return w.humanize(ctx, task, policy, "media_missing", "mediaKey="+keys[0], false, logMeta{})
	}

	if w.gateway == nil {
		return w.humanize(ctx, task, policy, "ai_not_configured", "", false, logMeta{})
	}
	understood := w.gateway.UnderstandText(ctx, userText)
	meta := logMeta{modelUsed: w.gateway.Model(), aiRawJSON: truncate(understood.Raw, 4000)}
	if !understood.OK {
		detail := understood.Error
		if detail == "" {
			detail = truncate(understood.Raw, 500)
		}
		return w.humanize(ctx, task, policy, "ai_"+string(understood.Stage), detail, false, meta)
	}
	switch understood.Intent {
	case "TRX":
	case "SERIAL":
		return w.replySerialFromImage(ctx, task, policy, item, userText, meta)
	case "QUERY":
		orderNo := ""
		if cands := core.ExtractOrderNoCandidates(userText, w.pack.Config.OrderNo); len(cands) == 1 {
			orderNo = cands[0].Value
		}
		plan := w.BuildPlan("query_order", PlanFields{OrderNo: orderNo}, "")
		return w.applyPlan(ctx, task, policy, plan, meta, "L2_TEXT")
	case "HUMAN":
		return w.humanize(ctx, task, policy, "text_unclear", truncate(understood.Raw, 1000), false, meta)
	default:
		return w.applyPlan(ctx, task, policy, Plan{Kind: PlanSkip, Reason: "text_not_trx"}, meta, "L2_TEXT")
	}

	return w.processPureImages(ctx, task, policy, keys)
}

func (w *ImageWorker) replySerialFromImage(ctx context.Context, task domain.TaskRecord, policy *domain.GroupPolicy, item *media.Item, userText string, meta logMeta) (Detail, error) {
	var ocrRes *ai.OcrResult
	if w.ocr != nil {
		if r, err := w.ocr.Recognize(ctx, item.Base64, item.Mime); err == nil {
			ocrRes = r
		}
	}
	if w.gateway == nil {
		return w.humanize(ctx, task, policy, "ai_not_configured", "", false, meta)
	}
	ocrText := ""
	if ocrRes != nil {
		ocrText = strings.Join(ocrRes.Lines, "\n")
	}
	res := w.gateway.ReadSerial(ctx, ai.SerialReadInput{OcrText: ocrText, ImageBase64: item.Base64})
	meta = logMeta{modelUsed: w.gateway.Model(), aiRawJSON: truncate(res.Raw, 4000)}
	if !res.OK {
		detail := res.Error
		if detail == "" {
			detail = truncate(res.Raw, 500)
		}
		return w.humanize(ctx, task, policy, "ai_"+string(res.Stage), detail, false, meta)
	}
	if res.Human {
		return w.humanize(ctx, task, policy, "serial_unreadable", truncate(res.Raw, 500), false, meta)
	}
	serial := res.Serial
	if res.Skip || serial == "" || core.ValidateEid(serial).OK {
		return w.applyPlan(ctx, task, policy, Plan{Kind: PlanSkip, Reason: "serial_not_found"}, meta, "L2_VISION")
	}
	nowMs := w.now().UnixMilli()
	reason := "serial_read"
	status := domain.LogSkipped
	outcome := OutcomeSkipped
	if isShadow(policy) {
		reason = "shadow_serial"
		status = domain.LogShadow
		outcome = OutcomeShadow
	}
	if err := w.patch(ctx, task.TaskID, domain.StateSkipped, nil, map[string]any{"reason": reason, "imageEid": serial, "updatedAtMs": nowMs}); err != nil {
		return Detail{}, err
	}
	if err := w.log(ctx, task, logEntry{tierUsed: "L2_VISION", status: status, reason: reason, meta: meta}); err != nil {
		return Detail{}, err
	}
	return Detail{TaskID: task.TaskID, Outcome: outcome, Reason: reason}, nil
}

func (w *ImageWorker) processPureImages(ctx context.Context, task domain.TaskRecord, policy *domain.GroupPolicy, keys []string) (Detail, error) {
	var eList, dList []string
	seenE := map[string]bool{}
	seenD := map[string]bool{}
	isbp := false
	loaded := 0
	for _, key := range keys {
		item, err := w.media.Get(ctx, key)
		if err != nil {
			return Detail{}, err
		}
		if item == nil {
			continue
		}
		loaded++
		if w.ocr == nil {
			continue
		}
		ocr, err := w.ocr.Recognize(ctx, item.Base64, item.Mime)
		if err != nil || ocr == nil {
			continue
		}
		if strings.Contains(strings.ToUpper(strings.Join(ocr.Lines, "\n")), "ISBP") {
			isbp = true
		}
		for _, cand := range ocr.CandidateEids {
			v := core.ValidateEid(cand)
			if !v.OK || core.ViolatesLineJoinRule(ocr.FirstLineLen, len(cand), w.pack.Config.Eid) {
				continue
			}
			if v.Kind == core.EidKindE && !seenE[cand] {
				seenE[cand] = true
				eList = append(eList, cand)
			} else if v.Kind == core.EidKindD && !seenD[cand] {
				seenD[cand] = true
				dList = append(dList, cand)
			}
		}
	}
	if loaded == 0 {
		return w.humanize(ctx, task, policy, "media_missing", "mediaKey="+keys[0], false, logMeta{})
	}
	if len(eList) == 1 {
		return w.applyPlan(ctx, task, policy, w.BuildPlan("query_trx", PlanFields{PaymentEid: eList[0]}, ""), logMeta{}, "L1")
	}
	if len(eList) == 0 && len(dList) == 1 {
		return w.applyPlan(ctx, task, policy, w.BuildPlan("ask_order_no", PlanFields{RefundEid: dList[0]}, ""), logMeta{}, "L1")
	}
	reason := "credential_not_found"
	if len(eList) > 1 {
		reason = "credential_conflict"
	} else if isbp {
		reason = "isbp"
	}
	return w.applyPlan(ctx, task, policy, Plan{Kind: PlanSkip, Reason: reason}, logMeta{}, "L1")
}

func (w *ImageWorker) featureOn(id string) bool {
	return w.pack != nil && w.pack.FeatureEnabled(id)
}

// truncate 按字符截断（对应 TS slice(0, n)）。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// BuildPlan 纯函数：AI 结果（已过护栏）→ 动作计划。
func (w *ImageWorker) BuildPlan(intent string, gr PlanFields, uncertainReason string) Plan {
	switch intent {
	case "skip":
		reason := uncertainReason
		if reason == "" {
			reason = "ai_skip"
		}
		return Plan{Kind: PlanSkip, Reason: reason}
	case "ask_order_no":
		if !w.featureOn(core.FeatureAskOrder) {
			return Plan{Kind: PlanSkip, Reason: "feature_off:" + core.FeatureAskOrder}
		}
		if gr.RefundEid == "" {
			return Plan{Kind: PlanHuman, Reason: "missing_refund_eid", Detail: uncertainReason}
		}
		return Plan{Kind: PlanAsk, RefundEid: gr.RefundEid}
	case "query_trx":
		if !w.featureOn(core.FeatureTrx) {
			return Plan{Kind: PlanSkip, Reason: "feature_off:" + core.FeatureTrx}
		}
		if gr.PaymentEid == "" {
			return Plan{Kind: PlanHuman, Reason: "missing_payment_eid", Detail: uncertainReason}
		}
		return Plan{
			Kind:       PlanCmd,
			CmdKind:    "trx",
			Command:    w.pack.Config.Quick.Commands.Trx + " " + gr.PaymentEid,
			Intent:     "TRX_IMAGE_QUERY",
			Source:     domain.SourceBankFlow,
			ImageState: domain.ImageHasE,
			ImageEid:   gr.PaymentEid,
			OrderNo:    "",
			OrderType:  domain.OrderUnknown,
		}
	case "query_order":
		if !w.featureOn(core.FeatureQuery) {
			return Plan{Kind: PlanSkip, Reason: "feature_off:" + core.FeatureQuery}
		}
		if gr.OrderNo == "" {
			return Plan{Kind: PlanHuman, Reason: "missing_order_no", Detail: uncertainReason}
		}
		imageState := domain.ImageNone
		if gr.PaymentEid != "" {
			imageState = domain.ImageHasE
		} else if gr.RefundEid != "" {
			imageState = domain.ImageOnlyD
		}
		return Plan{
			Kind:       PlanCmd,
			CmdKind:    "query",
			Command:    w.pack.Config.Quick.Commands.Query + " " + gr.OrderNo,
			Intent:     "ORDER_MATCH_QUERY",
			Source:     domain.SourceOrderNumber,
			ImageState: imageState,
			ImageEid:   gr.PaymentEid,
			OrderNo:    gr.OrderNo,
			OrderType:  domain.OrderUnknown,
		}
	}
	reason := uncertainReason
	if reason == "" {
		reason = "ai_human"
	}
	return Plan{Kind: PlanHuman, Reason: reason}
}

func isShadow(policy *domain.GroupPolicy) bool { return policy != nil && policy.TestRecognize }

func (w *ImageWorker) patch(ctx context.Context, taskID string, state domain.TaskState, deadline *time.Time, payload map[string]any) error {
	return w.repo.PatchTask(ctx, taskID, domain.TaskPatch{
		State:       &state,
		Payload:     payload,
		SetDeadline: true,
		DeadlineAt:  deadline,
	})
}

// templateText 取生效话术：配置表 > 场景包 templates > 裁决表内联模板 > ""（与 service.templateText 一致）。
func templateText(snapshot domain.SettingsData, pack *scenario.ScenarioPack, key string) string {
	if v, ok := snapshot.Templates[key]; ok {
		return v
	}
	if pack != nil {
		if v, ok := pack.Templates[key]; ok {
			return v
		}
		if pack.DecisionTable != nil {
			if v, ok := pack.DecisionTable.Templates[key]; ok {
				return v
			}
		}
	}
	return ""
}

func (w *ImageWorker) applyPlan(ctx context.Context, task domain.TaskRecord, policy *domain.GroupPolicy, plan Plan, meta logMeta, tier string) (Detail, error) {
	shadow := isShadow(policy)
	now := w.now()
	nowMs := now.UnixMilli()
	if tier == "" {
		tier = "L2_VISION"
	}

	switch plan.Kind {
	case PlanSkip:
		if err := w.patch(ctx, task.TaskID, domain.StateSkipped, nil, map[string]any{"reason": plan.Reason, "updatedAtMs": nowMs}); err != nil {
			return Detail{}, err
		}
		status := domain.LogSkipped
		if shadow {
			status = domain.LogShadow
		}
		if err := w.log(ctx, task, logEntry{tierUsed: tier, status: status, reason: plan.Reason, meta: meta}); err != nil {
			return Detail{}, err
		}
		return Detail{TaskID: task.TaskID, Outcome: OutcomeSkipped, Reason: plan.Reason}, nil

	case PlanHuman:
		return w.humanize(ctx, task, policy, plan.Reason, plan.Detail, false, meta)

	case PlanAsk:
		snapshot, err := w.settings.Get(ctx)
		if err != nil {
			return Detail{}, err
		}
		text := templateText(snapshot, w.pack, "ask_order_number")
		if shadow {
			if err := w.patch(ctx, task.TaskID, domain.StateSkipped, nil, map[string]any{"reason": "shadow_ask_order_number", "updatedAtMs": nowMs}); err != nil {
				return Detail{}, err
			}
			if err := w.log(ctx, task, logEntry{tierUsed: tier, status: domain.LogShadow, finalReply: text, reason: "ask_order_number", meta: meta}); err != nil {
				return Detail{}, err
			}
			return Detail{TaskID: task.TaskID, Outcome: OutcomeShadow, Reason: "ask_order_number"}, nil
		}
		next, ok := core.TryTransition(domain.StateL1Processing, core.EventToAskOrder)
		if !ok {
			return Detail{}, errors.New("状态迁移失败: L1_PROCESSING --TO_ASK_ORDER--> ?")
		}
		askTimeout := w.opts.AskTimeoutSec
		if askTimeout <= 0 {
			askTimeout = 120
		}
		deadline := now.Add(time.Duration(askTimeout) * time.Second)
		if err := w.patch(ctx, task.TaskID, next, &deadline, map[string]any{
			"intent":         "ORDER_MATCH_QUERY",
			"source":         string(domain.SourceRefundAskOrderNumber),
			"refundEid":      plan.RefundEid,
			"imageState":     string(domain.ImageOnlyD),
			"imageConfident": true,
			"askPending":     true,
			"updatedAtMs":    nowMs,
		}); err != nil {
			return Detail{}, err
		}
		inserted, err := w.repo.EnqueueOutbound(ctx, domain.NewOutbound(domain.OutboundDraft{
			TaskID:         task.TaskID,
			IdempotencyKey: fmt.Sprintf("reply:%s:ask", task.TaskID),
			TenantID:       task.TenantID,
			AccountID:      task.AccountID,
			ChatID:         task.ChatID,
			TopicRootID:    task.TopicRootID,
			ReplyToMsgID:   task.AnchorMsgID,
			ActionType:     domain.OutboundSendReply,
			Payload:        map[string]any{"text": text, "replyToMsgId": task.AnchorMsgID, "ask": true},
		}))
		if err != nil {
			return Detail{}, err
		}
		if inserted {
			service.PushLiveReply(w.opts.LiveFeed, task.ChatID, task.AccountID, text, task.AnchorMsgID, nowMs)
		}
		if err := w.log(ctx, task, logEntry{tierUsed: tier, status: domain.LogReplied, finalReply: text, reason: "ask_order_number", meta: meta}); err != nil {
			return Detail{}, err
		}
		return Detail{TaskID: task.TaskID, Outcome: OutcomeAsk, Reason: "ask_order_number"}, nil
	}

	// PlanCmd
	if shadow {
		if err := w.patch(ctx, task.TaskID, domain.StateSkipped, nil, map[string]any{"reason": "shadow_cmd", "command": plan.Command, "updatedAtMs": nowMs}); err != nil {
			return Detail{}, err
		}
		if err := w.log(ctx, task, logEntry{tierUsed: tier, status: domain.LogShadow, commandSent: plan.Command, reason: tier + "_cmd:" + plan.CmdKind, meta: meta}); err != nil {
			return Detail{}, err
		}
		return Detail{TaskID: task.TaskID, Outcome: OutcomeShadow, Reason: plan.Command}, nil
	}

	next, ok := core.TryTransition(domain.StateL1Processing, core.EventToCmd)
	if !ok {
		return Detail{}, errors.New("状态迁移失败: L1_PROCESSING --TO_CMD--> ?")
	}
	botTimeout := w.botReplyTimeoutSec()
	deadline := now.Add(time.Duration(botTimeout) * time.Second)
	if err := w.patch(ctx, task.TaskID, next, &deadline, map[string]any{
		"intent":         plan.Intent,
		"source":         string(plan.Source),
		"cmd":            plan.CmdKind,
		"command":        plan.Command,
		"orderNo":        plan.OrderNo,
		"imageState":     string(plan.ImageState),
		"imageEid":       plan.ImageEid,
		"imageConfident": true,
		"orderType":      string(plan.OrderType),
		"updatedAtMs":    nowMs,
	}); err != nil {
		return Detail{}, err
	}
	updated := task
	if got, err := w.repo.GetTask(ctx, task.TaskID); err != nil {
		return Detail{}, err
	} else if got != nil {
		updated = *got
	}
	existing, err := w.repo.ListOutboundByTask(ctx, task.TaskID)
	if err != nil {
		return Detail{}, err
	}
	n := 1
	for _, o := range existing {
		if o.ActionType == domain.OutboundSendCmd {
			n++
		}
	}
	if updated.SkipSendCmd {
		// 普通 bot 挂靠：不发命令，直接等群内已有回包
		waiting := domain.StateWaitingBotReply
		if err := w.patch(ctx, task.TaskID, waiting, &deadline, map[string]any{
			"skipSendCmd": true, "updatedAtMs": nowMs,
		}); err != nil {
			return Detail{}, err
		}
	} else if _, err := w.repo.EnqueueOutbound(ctx, domain.NewOutbound(domain.OutboundDraft{
		TaskID:         task.TaskID,
		IdempotencyKey: fmt.Sprintf("cmd:%s:%d", task.TaskID, n),
		TenantID:       updated.TenantID,
		AccountID:      updated.AccountID,
		ChatID:         updated.ChatID,
		TopicRootID:    updated.TopicRootID,
		ReplyToMsgID:   task.AnchorMsgID,
		ActionType:     domain.OutboundSendCmd,
		Payload:        map[string]any{"command": plan.Command, "replyToMsgId": task.AnchorMsgID},
	})); err != nil {
		return Detail{}, err
	}
	if err := w.log(ctx, task, logEntry{tierUsed: tier, status: domain.LogReplied, commandSent: plan.Command, reason: tier + "_cmd:" + plan.CmdKind, meta: meta}); err != nil {
		return Detail{}, err
	}
	return Detail{TaskID: task.TaskID, Outcome: OutcomeCmd, Reason: plan.Command}, nil
}

func (w *ImageWorker) finishSkipLike(ctx context.Context, task domain.TaskRecord, reason string, policy *domain.GroupPolicy) (Detail, error) {
	if err := w.patch(ctx, task.TaskID, domain.StateSkipped, nil, map[string]any{"reason": reason, "updatedAtMs": w.now().UnixMilli()}); err != nil {
		return Detail{}, err
	}
	status := domain.LogSkipped
	if isShadow(policy) {
		status = domain.LogShadow
	}
	if err := w.log(ctx, task, logEntry{tierUsed: "L1", status: status, reason: reason}); err != nil {
		return Detail{}, err
	}
	return Detail{TaskID: task.TaskID, Outcome: OutcomeSkipped, Reason: reason}, nil
}

func (w *ImageWorker) humanize(ctx context.Context, task domain.TaskRecord, policy *domain.GroupPolicy, reason, detail string, countedAsError bool, meta logMeta) (Detail, error) {
	nowMs := w.now().UnixMilli()
	if isShadow(policy) {
		if err := w.patch(ctx, task.TaskID, domain.StateSkipped, nil, map[string]any{"reason": reason, "updatedAtMs": nowMs}); err != nil {
			return Detail{}, err
		}
		if err := w.log(ctx, task, logEntry{tierUsed: "L2_VISION", status: domain.LogShadow, reason: reason, meta: meta}); err != nil {
			return Detail{}, err
		}
		return Detail{TaskID: task.TaskID, Outcome: OutcomeShadow, Reason: reason}, nil
	}
	next, ok := core.TryTransition(domain.StateL1Processing, core.EventToHuman)
	if !ok {
		next = domain.StateHuman
	}
	if err := w.patch(ctx, task.TaskID, next, nil, map[string]any{"reason": reason, "humanDetail": truncate(detail, 500), "updatedAtMs": nowMs}); err != nil {
		return Detail{}, err
	}
	if err := w.repo.InsertTicket(ctx, domain.HumanTicketInput{
		ChatID:      task.ChatID,
		AnchorMsgID: task.AnchorMsgID,
		TaskID:      task.TaskID,
		Reason:      reason,
		Detail:      truncate(detail, 1000),
	}); err != nil {
		return Detail{}, err
	}
	status := domain.LogHuman
	if countedAsError {
		status = domain.LogFailed
	}
	if err := w.log(ctx, task, logEntry{tierUsed: "L2_VISION", status: status, reason: reason, meta: meta}); err != nil {
		return Detail{}, err
	}
	return Detail{TaskID: task.TaskID, Outcome: OutcomeHuman, Reason: reason}, nil
}

type logEntry struct {
	tierUsed    string
	status      domain.LogStatus
	reason      string
	commandSent string
	finalReply  string
	meta        logMeta
}

func (w *ImageWorker) log(ctx context.Context, task domain.TaskRecord, e logEntry) error {
	media := mediaRefsFromPayload(task.Payload["media"])
	replyToMsgID := payloadInt64Value(task.Payload, "replyToMsgId")
	replyToText := payloadString(task.Payload, "replyToText")
	return w.repo.InsertLog(ctx, domain.MessageLogInput{
		TaskID:        task.TaskID,
		ChatID:        task.ChatID,
		AccountID:     task.AccountID,
		UserID:        task.UserID,
		BatchID:       task.BatchID,
		AnchorMsgID:   task.AnchorMsgID,
		FromBot:       task.FromBot,
		TierUsed:      e.tierUsed,
		UserText:      truncate(payloadString(task.Payload, "userText"), 4000),
		ImageMeta:     domain.PackLogImageMeta(media, replyToMsgID, truncate(replyToText, 500)),
		CommandSent:   e.commandSent,
		FinalReply:    e.finalReply,
		ModelUsed:     e.meta.modelUsed,
		PromptVersion: w.pack.Version,
		AiRawJSON:     e.meta.aiRawJSON,
		LatencyMs:     0,
		Status:        e.status,
		Reason:        e.reason,
		MsgTsMs:       payloadInt64Value(task.Payload, "msgTsMs"),
	})
}

func mediaRefsFromPayload(raw any) []domain.MediaRef {
	if raw == nil {
		return nil
	}
	if refs, ok := raw.([]domain.MediaRef); ok {
		return refs
	}
	keys, _, _ := domain.UnpackLogImageMeta(raw)
	out := make([]domain.MediaRef, 0, len(keys))
	for _, k := range keys {
		out = append(out, domain.MediaRef{MediaKey: k})
	}
	return out
}

func payloadInt64Value(p map[string]any, key string) int64 {
	if p == nil {
		return 0
	}
	switch v := p[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	default:
		return 0
	}
}
