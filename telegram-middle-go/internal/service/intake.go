// 消息接入服务：去重 → 群策略 → 快速意图（C/D/E/F）→ 补单号 → 文本查询（A/B）→ 机器人回包裁决。
// 所有写操作走 Repository；下行只写 tg_outbound_tasks（PG outbox），由分片拉取发送。
//
// 对应 TS src/services/intake.ts。
package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
)

// chatLock 单个群的串行锁：sem（容量 1 的通道）既作互斥又保证等待者 FIFO；refs 为引用计数。
type chatLock struct {
	sem  chan struct{}
	refs int
}

// intakeTaskPatch 对应 TS patch(taskId, { state?, payload?, deadlineAt? }) 的入参：
//   - payload 为 nil 表示不改 payload
//   - setDeadline=true 时 deadlineAt 为 nil 表示把 deadline_at 置 NULL
type intakeTaskPatch struct {
	state       *domain.TaskState
	payload     map[string]any
	setDeadline bool
	deadlineAt  *time.Time
}

// intakeLogPartial 对应 TS log(ev, partial) 的 partial。
type intakeLogPartial struct {
	taskID       string
	tierUsed     string
	status       domain.LogStatus
	commandSent  string
	botReplyText string
	finalReply   string
	reason       string
	startedAt    int64 // epoch ms；0 表示未提供（对应 TS 的可选 startedAt）
}

// IntakeService 消息接入服务（对应 TS IntakeService）。
type IntakeService struct {
	repo     repo.Repository
	settings *SettingsService
	pack     *scenario.ScenarioPack
	dedup    DedupStore
	nowFn    func() time.Time
	opts     IntakeOptions
	engine   *core.DecisionEngine

	lastQuickMu sync.Mutex
	lastQuickAt map[int64]int64

	chatMu    sync.Mutex
	chatLocks map[int64]*chatLock

	supportSpeech *supportSpeechStore
	supportQuotes *supportQuoteStore
	sourceAsk     *sourceAskStore
	chatRecent    *chatRecentStore
	debounce      *debounceStore
	liveFeed      *LiveFeed
	stats         *RuntimeStats
}

// NewIntakeService 创建消息接入服务（对应 TS new IntakeService(opts)）。
// 默认值：Dedup → NewMemoryDedup()；Now → time.Now；Ask 120s / BotReply 90s / CuReply 30s；Cooldown 开启。
func NewIntakeService(opts IntakeOptions) (*IntakeService, error) {
	if opts.Pack == nil {
		return nil, fmt.Errorf("intake: 场景包为空")
	}
	engine, err := core.NewDecisionEngine(opts.Pack.DecisionTable)
	if err != nil {
		return nil, err
	}
	if opts.Dedup == nil {
		opts.Dedup = NewMemoryDedup()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.AskTimeoutSec == 0 {
		opts.AskTimeoutSec = 120
	}
	if opts.BotReplyTimeoutSec == 0 {
		opts.BotReplyTimeoutSec = 90
	}
	if opts.CuReplyTimeoutSec == 0 {
		opts.CuReplyTimeoutSec = 30
	}
	return &IntakeService{
		repo:          opts.Repo,
		settings:      opts.Settings,
		pack:          opts.Pack,
		dedup:         opts.Dedup,
		nowFn:         opts.Now,
		opts:          opts,
		engine:        engine,
		lastQuickAt:   map[int64]int64{},
		chatLocks:     map[int64]*chatLock{},
		supportSpeech: newSupportSpeechStore(),
		supportQuotes: newSupportQuoteStore(),
		sourceAsk:     newSourceAskStore(),
		chatRecent:    newChatRecentStore(),
		debounce:      newDebounceStore(),
		liveFeed:      opts.LiveFeed,
		stats:         opts.Stats,
	}, nil
}

func (s *IntakeService) nowMs() int64 { return s.nowFn().UnixMilli() }

// deadlineFromNow 相对当前时间 sec 秒后的 UTC 时间点（对应 TS new Date(nowMs + sec*1000) 的 ISO 串落库）。
func (s *IntakeService) deadlineFromNow(sec int) *time.Time {
	t := time.UnixMilli(s.nowMs() + int64(sec)*1000).UTC()
	return &t
}

func (s *IntakeService) cooldownEnabled() bool {
	return s.opts.Cooldown == nil || *s.opts.Cooldown
}

// payloadString 读取 payload 里的字符串字段（非字符串/缺失返回 ""）。
func payloadString(p map[string]any, key string) string {
	if p == nil {
		return ""
	}
	if v, ok := p[key].(string); ok {
		return v
	}
	return ""
}

// payloadInt64 宽松读取 payload 里的整数字段（内存仓储存 int64，PG JSONB 读回 float64）。
func payloadInt64(v any) int64 {
	switch n := v.(type) {
	case nil:
		return 0
	case *int64:
		if n == nil {
			return 0
		}
		return *n
	case *int:
		if n == nil {
			return 0
		}
		return int64(*n)
	case *float64:
		if n == nil {
			return 0
		}
		return int64(*n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return int64(f)
		}
	case int64:
		return n
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case float64:
		return int64(n)
	case float32:
		return int64(n)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

func (s *IntakeService) policyFor(ctx context.Context, ev domain.InboundEvent) (*domain.GroupPolicy, error) {
	p, err := s.repo.GetPolicy(ctx, ev.ChatID)
	if err != nil {
		return nil, err
	}
	if p != nil {
		return p, nil
	}
	if s.opts.DefaultPolicy != nil {
		cp := *s.opts.DefaultPolicy
		cp.ChatID = ev.ChatID
		cp.AccountID = ev.AccountID
		return &cp, nil
	}
	return nil, nil
}

func (s *IntakeService) newTask(ev domain.InboundEvent, payload map[string]any, state domain.TaskState, skipSendCmd bool) domain.TaskRecord {
	p := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		p[k] = v
	}
	p["updatedAtMs"] = s.nowMs()
	p["msgTsMs"] = ev.MsgTsMs
	if len(ev.RelatedMsgIDs) > 0 {
		ids := make([]any, 0, len(ev.RelatedMsgIDs))
		for _, id := range ev.RelatedMsgIDs {
			ids = append(ids, id)
		}
		p["relatedMsgIds"] = ids
	}
	return domain.TaskRecord{
		TaskID:      fmt.Sprintf("%d:%d", ev.ChatID, ev.MsgID),
		BatchID:     fmt.Sprintf("%d:%d:%d", ev.ChatID, ev.MsgID, ev.MsgTsMs),
		TenantID:    ev.TenantID,
		ChatID:      ev.ChatID,
		AccountID:   ev.AccountID,
		TopicRootID: ev.TopicRootID,
		UserID:      ev.UserID,
		AnchorMsgID: ev.MsgID,
		FromBot:     ev.FromBot,
		SkipSendCmd: skipSendCmd,
		Source:      domain.SourceNone,
		State:       state,
		Payload:     p,
		DeadlineAt:  nil,
	}
}

func (s *IntakeService) patch(ctx context.Context, taskID string, p intakeTaskPatch) error {
	var payload map[string]any
	if p.payload != nil {
		payload = make(map[string]any, len(p.payload)+1)
		for k, v := range p.payload {
			payload[k] = v
		}
		payload["updatedAtMs"] = s.nowMs()
	}
	return s.repo.PatchTask(ctx, taskID, domain.TaskPatch{
		State:       p.state,
		Payload:     payload,
		SetDeadline: p.setDeadline,
		DeadlineAt:  p.deadlineAt,
	})
}

func (s *IntakeService) log(ctx context.Context, ev domain.InboundEvent, partial intakeLogPartial) error {
	latency := 0
	if partial.startedAt != 0 {
		if d := s.nowMs() - partial.startedAt; d > 0 {
			latency = int(d)
		}
	}
	return s.repo.InsertLog(ctx, domain.MessageLogInput{
		TaskID:        partial.taskID,
		ChatID:        ev.ChatID,
		AccountID:     ev.AccountID,
		UserID:        ev.UserID,
		BatchID:       fmt.Sprintf("%d:%d:%d", ev.ChatID, ev.MsgID, ev.MsgTsMs),
		AnchorMsgID:   ev.MsgID,
		FromBot:       ev.FromBot,
		TierUsed:      partial.tierUsed,
		UserText:      truncateRunes(ev.Text, 4000),
		ImageMeta:     domain.PackLogImageMeta(ev.Media, ev.ReplyToMsgID, truncateRunes(ev.ReplyToText, 500)),
		CommandSent:   partial.commandSent,
		BotReplyText:  partial.botReplyText,
		FinalReply:    partial.finalReply,
		PromptVersion: s.pack.Version,
		LatencyMs:     latency,
		Status:        partial.status,
		Reason:        partial.reason,
		MsgTsMs:       ev.MsgTsMs,
	})
}

// logSkip 记录 L0/早退忽略路径（会话页可见）。
func (s *IntakeService) logSkip(ctx context.Context, ev domain.InboundEvent, reason string, t0 int64) error {
	return s.log(ctx, ev, intakeLogPartial{
		tierUsed:  l0Tier,
		status:    domain.LogSkipped,
		reason:    reason,
		startedAt: t0,
	})
}

func (s *IntakeService) enqueueCmd(ctx context.Context, task domain.TaskRecord, command string, replyToMsgID int64) (string, error) {
	if task.SkipSendCmd {
		return "", nil
	}
	existing, err := s.repo.ListOutboundByTask(ctx, task.TaskID)
	if err != nil {
		return "", err
	}
	n := 0
	for _, o := range existing {
		if o.ActionType == domain.OutboundSendCmd {
			n++
		}
	}
	key := fmt.Sprintf("cmd:%s:%d", task.TaskID, n+1)
	rec := domain.NewOutbound(domain.OutboundDraft{
		TaskID:         task.TaskID,
		IdempotencyKey: key,
		TenantID:       task.TenantID,
		AccountID:      task.AccountID,
		ChatID:         task.ChatID,
		TopicRootID:    task.TopicRootID,
		ReplyToMsgID:   replyToMsgID,
		ActionType:     domain.OutboundSendCmd,
		Payload: map[string]any{
			"command":      command,
			"replyToMsgId": replyToMsgID,
		},
	})
	if _, err := s.repo.EnqueueOutbound(ctx, rec); err != nil {
		return "", err
	}
	return key, nil
}

func (s *IntakeService) enqueueReply(ctx context.Context, task domain.TaskRecord, key, text string, replyToMsgID int64, extra map[string]any) (string, error) {
	payload := map[string]any{
		"text":         text,
		"replyToMsgId": replyToMsgID,
	}
	for k, v := range extra {
		payload[k] = v
	}
	rec := domain.NewOutbound(domain.OutboundDraft{
		TaskID:         task.TaskID,
		IdempotencyKey: key,
		TenantID:       task.TenantID,
		AccountID:      task.AccountID,
		ChatID:         task.ChatID,
		TopicRootID:    task.TopicRootID,
		ReplyToMsgID:   replyToMsgID,
		ActionType:     domain.OutboundSendReply,
		Payload:        payload,
	})
	inserted, err := s.repo.EnqueueOutbound(ctx, rec)
	if err != nil {
		return "", err
	}
	if inserted {
		PushLiveReply(s.liveFeed, task.ChatID, task.AccountID, text, replyToMsgID, s.nowMs())
	}
	return key, nil
}

func (s *IntakeService) enqueueSourceClick(ctx context.Context, task domain.TaskRecord, keyboardMsgID int64, buttonText string) (string, error) {
	key := fmt.Sprintf("click:%s:%d", task.TaskID, keyboardMsgID)
	rec := domain.NewOutbound(domain.OutboundDraft{
		TaskID:         task.TaskID,
		IdempotencyKey: key,
		TenantID:       task.TenantID,
		AccountID:      task.AccountID,
		ChatID:         task.ChatID,
		TopicRootID:    task.TopicRootID,
		ReplyToMsgID:   keyboardMsgID,
		ActionType:     domain.OutboundClickSourceBtn,
		Payload: map[string]any{
			"buttonText":   buttonText,
			"replyToMsgId": keyboardMsgID,
		},
	})
	if _, err := s.repo.EnqueueOutbound(ctx, rec); err != nil {
		return "", err
	}
	return key, nil
}

func (s *IntakeService) selfOutboundEcho(ctx context.Context, ev domain.InboundEvent) bool {
	text := strings.TrimSpace(ev.Text)
	if text == "" {
		return false
	}
	chatID := ev.ChatID
	rows, _, err := s.repo.ListOutbound(ctx, domain.OutboundFilter{ChatID: &chatID, Limit: 40})
	if err != nil {
		return false
	}
	cutoff := s.nowMs() - 120000
	for _, row := range rows {
		if row.CreatedAt.UnixMilli() < cutoff && row.UpdatedAt.UnixMilli() < cutoff {
			continue
		}
		cmd, _ := row.Payload["command"].(string)
		reply, _ := row.Payload["text"].(string)
		if text == strings.TrimSpace(cmd) || text == strings.TrimSpace(reply) {
			return true
		}
	}
	return false
}

// maybeEnqueueSourceClick 正式模式：裁决后按回包种类点 AtmPayAdminBot 四按钮。
func (s *IntakeService) maybeEnqueueSourceClick(
	ctx context.Context,
	task domain.TaskRecord,
	policy domain.GroupPolicy,
	kind domain.ReplyKind,
	callbackOk bool,
) {
	if policy.TestRecognize {
		return
	}
	mark, ok := s.sourceAsk.get(task.ChatID)
	if !ok || mark.msgID <= 0 {
		return
	}
	btn := l0PickSourceAskButton(kind, callbackOk, mark.buttons)
	if btn == "" {
		return
	}
	_, _ = s.enqueueSourceClick(ctx, task, mark.msgID, btn)
}

// ============================ 入口 ============================

// acquireChat 取得某群的串行锁（引用计数 + FIFO 信号量；不在持 map 锁时等待）。
func (s *IntakeService) acquireChat(chatID int64) *chatLock {
	s.chatMu.Lock()
	l, ok := s.chatLocks[chatID]
	if !ok {
		l = &chatLock{sem: make(chan struct{}, 1)}
		s.chatLocks[chatID] = l
	}
	l.refs++
	s.chatMu.Unlock()
	l.sem <- struct{}{}
	return l
}

// releaseChat 释放某群的串行锁；引用计数归零时从 map 删除。
func (s *IntakeService) releaseChat(chatID int64, l *chatLock) {
	<-l.sem
	s.chatMu.Lock()
	l.refs--
	if l.refs == 0 {
		delete(s.chatLocks, chatID)
	}
	s.chatMu.Unlock()
}

// Handle 处理一条入站事件。
// 按 chatId 串行：同一群的消息按到达顺序逐条处理（前一条处理完才开始下一条），
// 不同群之间可并发。「用户消息 → 机器人回包」「补订单号 → 上一任务」不会乱序。
func (s *IntakeService) Handle(ctx context.Context, ev domain.InboundEvent) (IntakeResult, error) {
	s.stats.IncReceived()
	if s.liveFeed != nil {
		s.liveFeed.Push(LiveMessageFromEvent(ev, s.nowMs()))
	}
	l := s.acquireChat(ev.ChatID)
	defer s.releaseChat(ev.ChatID, l)
	res, err := s.handleInner(ctx, ev)
	if err == nil && res.Reason != "group_disabled" {
		s.stats.IncProcessed()
	}
	return res, err
}

func (s *IntakeService) handleInner(ctx context.Context, ev domain.InboundEvent) (IntakeResult, error) {
	t0 := s.nowMs()
	if _, err := s.flushDebounceDueForChat(ctx, ev.ChatID); err != nil {
		return IntakeResult{}, err
	}

	dup, err := s.dedup.IsDuplicate(ctx, ev.TenantID, ev.EventID)
	if err != nil {
		return IntakeResult{}, err
	}
	if dup {
		return IntakeResult{Action: IntakeDuplicate}, nil
	}

	policy, err := s.policyFor(ctx, ev)
	if err != nil {
		return IntakeResult{}, err
	}
	if policy == nil || !policy.Enabled {
		if err := s.logSkip(ctx, ev, "group_disabled", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "group_disabled"}, nil
	}
	if policy.HumanTakeover {
		if err := s.logSkip(ctx, ev, "human_takeover", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "human_takeover"}, nil
	}

	if ev.SenderKind == domain.SenderSelfOut || ev.IsOut {
		s.supportQuotes.mark(ev.ChatID, ev.ReplyToMsgID)
		processSelf := s.pack != nil && s.pack.FeatureEnabled(core.FeatureProcessSelf)
		if !processSelf || s.selfOutboundEcho(ctx, ev) {
			s.supportSpeech.mark(ev.ChatID, t0, true, ev.ReplyToMsgID, ev.Text)
			s.chatRecent.push(ev.ChatID, chatRecentEntry{
				msgID: ev.MsgID, tsMs: t0, text: ev.Text, replyToMsgID: ev.ReplyToMsgID, isSelfOut: true,
			})
			reason := "self_or_channel"
			if processSelf {
				reason = "self_echo"
			}
			if err := s.logSkip(ctx, ev, reason, t0); err != nil {
				return IntakeResult{}, err
			}
			return IntakeResult{Action: IntakeIgnored, Reason: reason}, nil
		}
	}
	if ev.SenderKind == domain.SenderChannel {
		if err := s.logSkip(ctx, ev, "self_or_channel", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "self_or_channel"}, nil
	}
	if !ev.FromBot && ev.SenderKind != domain.SenderBot && policy.MaxMessageAgeSec > 0 && ev.MsgTsMs > 0 &&
		s.nowMs()-ev.MsgTsMs > int64(policy.MaxMessageAgeSec)*1000 {
		if err := s.logSkip(ctx, ev, "message_too_old", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "message_too_old"}, nil
	}

	snapshot, err := s.settings.Get(ctx)
	if err != nil {
		return IntakeResult{}, err
	}

	// L0-3：运营客服 → 记发言；引用工单则消单；不进业务
	roles := s.policyWithOpsRoles(*policy)
	if l0IsSupportSender(ev, roles, s.supportNickPrefixes()) {
		s.supportQuotes.mark(ev.ChatID, ev.ReplyToMsgID)
		s.supportSpeech.mark(ev.ChatID, t0, false, ev.ReplyToMsgID, ev.Text)
		s.chatRecent.push(ev.ChatID, chatRecentEntry{
			msgID: ev.MsgID, tsMs: t0, text: ev.Text, replyToMsgID: ev.ReplyToMsgID, isSupport: true,
		})
		if ev.ReplyToMsgID > 0 {
			if err := s.repo.ResolveTicketsByAnchor(ctx, ev.ChatID, ev.ReplyToMsgID, "support"); err != nil {
				return IntakeResult{}, err
			}
		}
		if err := s.logSkip(ctx, ev, "support_speech", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "support_speech"}, nil
	}

	isBot := ev.FromBot || ev.SenderKind == domain.SenderBot

	// L0-5：来源询问机器人四按钮捕获（先于查询机器人，避免空 query_bots 时被吞掉）
	if isBot && l0IsSourceAskBot(ev, roles) && l0SourceAskKeyboardHit(ev.Keyboard) {
		s.sourceAsk.put(ev.ChatID, sourceAskMark{
			msgID: ev.MsgID, buttons: append([]string(nil), ev.Keyboard...), atMs: t0,
		})
		if err := s.logSkip(ctx, ev, "source_ask_keyboard", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "source_ask_keyboard"}, nil
	}

	// L0-4：查询机器人 0 延迟直通裁决（永不进防抖）
	if isBot && l0IsQueryBot(ev, roles) {
		return s.handleBot(ctx, ev, *policy, snapshot, t0)
	}

	skipSendCmd := false
	if isBot {
		// L0-9：普通 bot — 先尝试挂靠等待任务；否则有图继续（禁发命令）
		waiting, err := s.findWaiting(ctx, ev, "")
		if err != nil {
			return IntakeResult{}, err
		}
		if waiting != nil {
			return s.decideBotReply(ctx, ev, *policy, snapshot, waiting, t0)
		}
		if !l0HasImage(ev) {
			if err := s.logSkip(ctx, ev, "other_bot", t0); err != nil {
				return IntakeResult{}, err
			}
			return IntakeResult{Action: IntakeIgnored, Reason: "other_bot"}, nil
		}
		skipSendCmd = true
	}

	// L0-6：用户纯 / 命令直接跳过
	if !isBot && l0IsSlashCommand(ev.Text) {
		if err := s.logSkip(ctx, ev, "slash_command", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "slash_command"}, nil
	}

	// L0-7：补单号唤醒（0 延迟）
	if !isBot {
		followUp, err := s.tryOrderNoFollowUp(ctx, ev, *policy, snapshot, t0)
		if err != nil {
			return IntakeResult{}, err
		}
		if followUp != nil {
			return *followUp, nil
		}
	}

	// L0-8：客服抢先门闸（正式模式；影子跳过）
	lookAhead := policy.HandledLookAhead
	if lookAhead <= 0 {
		lookAhead = 5
	}
	speech, speechOK := s.supportSpeech.recent(ev.ChatID, t0, l0SupportSpeechWindow)
	if s.quotedBySupport(ev) || l0SupportAlreadyHandled(ev, *policy, speech, speechOK, s.chatRecent.after(ev.ChatID, ev.MsgID, lookAhead), s.pack) {
		if err := s.logSkip(ctx, ev, "support_already_handled", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "support_already_handled"}, nil
	}

	s.chatRecent.push(ev.ChatID, chatRecentEntry{
		msgID: ev.MsgID, tsMs: t0, text: ev.Text, replyToMsgID: ev.ReplyToMsgID,
	})

	// 抖动：同一用户在窗口内的消息先缓冲，到期后合并成一条。0 秒表示立即处理。
	if wait := s.debounceWaitMs(); wait > 0 && !isBot {
		if buffered, key := s.debounce.push(ev, t0, wait); buffered {
			s.scheduleDebounceFlush(key)
			return IntakeResult{Action: IntakeBuffered, Reason: "debouncing"}, nil
		}
	}
	return s.handleBusiness(ctx, ev, *policy, snapshot, t0, skipSendCmd)
}

func (s *IntakeService) publishMergedLive(ev domain.InboundEvent, kept []debounceItem, nowMs int64) {
	if s.liveFeed == nil || len(kept) < 2 {
		return
	}
	msg := LiveMessageFromEvent(ev, nowMs)
	var latestTs int64
	for _, it := range kept {
		if it.ev.MsgTsMs > latestTs {
			latestTs = it.ev.MsgTsMs
		}
	}
	if latestTs > 0 {
		msg.MsgTsMs = latestTs
	}
	s.liveFeed.Push(msg)
}

func (s *IntakeService) debounceSec() int {
	if s.pack == nil {
		return debounceDefaultSec
	}
	return s.pack.DebounceSec()
}

func mergeNameLists(base, extra []string) []string {
	out := append([]string{}, base...)
	seen := map[string]struct{}{}
	for _, item := range out {
		seen[l0NormalizeUsername(item)] = struct{}{}
	}
	for _, item := range extra {
		key := l0NormalizeUsername(item)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}

func (s *IntakeService) policyWithOpsRoles(policy domain.GroupPolicy) domain.GroupPolicy {
	if s.pack == nil {
		return policy
	}
	policy.SupportAccounts = mergeNameLists(policy.SupportAccounts, s.pack.SupportAccounts())
	policy.QueryBots = mergeNameLists(policy.QueryBots, s.pack.QueryBots())
	return policy
}

func (s *IntakeService) supportNickPrefixes() []string {
	if s.pack == nil {
		return []string{l0DefaultSupportPrefix}
	}
	return s.pack.SupportNickPrefixes()
}

func (s *IntakeService) botReplyTimeoutSec() int {
	if s.pack != nil {
		if sec := s.pack.BotReplyTimeoutSec(); sec > 0 {
			return sec
		}
	}
	if s.opts.BotReplyTimeoutSec > 0 {
		return s.opts.BotReplyTimeoutSec
	}
	return 90
}

func (s *IntakeService) debounceWaitMs() int64 {
	sec := s.debounceSec()
	if sec <= 0 {
		return 0
	}
	return int64(sec) * 1000
}

func (s *IntakeService) quotedBySupport(ev domain.InboundEvent) bool {
	if s.supportQuotes.has(ev.ChatID, ev.MsgID) {
		return true
	}
	for _, id := range ev.RelatedMsgIDs {
		if s.supportQuotes.has(ev.ChatID, id) {
			return true
		}
	}
	return false
}

// FlushDebounce 弹出所有已到期的防抖批次（单测用可控时钟推进后调用）。
func (s *IntakeService) FlushDebounce(ctx context.Context) (int, error) {
	n := 0
	for _, key := range s.debounce.dueKeys(s.nowMs()) {
		if _, err := s.flushDebounceKey(ctx, key); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (s *IntakeService) flushDebounceDueForChat(ctx context.Context, chatID int64) (int, error) {
	n := 0
	for _, key := range s.debounce.dueKeysForChat(chatID, s.nowMs()) {
		if _, err := s.flushDebounceKey(ctx, key); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (s *IntakeService) scheduleDebounceFlush(key string) {
	dueAt, ok := s.debounce.dueAt(key)
	if !ok {
		return
	}
	wait := dueAt - s.nowMs()
	if wait < 0 {
		wait = 0
	}
	time.AfterFunc(time.Duration(wait)*time.Millisecond, func() {
		due, still := s.debounce.dueAt(key)
		if !still || due > s.nowMs() {
			return
		}
		// 解析 chatId：key 形如 "{chatId}:..."
		chatID := int64(0)
		fmt.Sscanf(key, "%d:", &chatID)
		if chatID == 0 {
			return
		}
		l := s.acquireChat(chatID)
		defer s.releaseChat(chatID, l)
		_, _ = s.flushDebounceKey(context.Background(), key)
	})
}

func (s *IntakeService) flushDebounceKey(ctx context.Context, key string) (IntakeResult, error) {
	sess := s.debounce.take(key)
	if sess == nil || len(sess.items) == 0 {
		return IntakeResult{Action: IntakeIgnored, Reason: "debounce_empty"}, nil
	}
	kept := make([]debounceItem, 0, len(sess.items))
	for _, it := range sess.items {
		if s.supportQuotes.has(it.ev.ChatID, it.ev.MsgID) {
			continue
		}
		kept = append(kept, it)
	}
	t0 := s.nowMs()
	if len(kept) == 0 {
		ev := mergeDebounceSession(sess)
		if err := s.logSkip(ctx, ev, "support_already_handled", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "support_already_handled"}, nil
	}
	sess.items = kept
	ev := mergeDebounceSession(sess)
	s.publishMergedLive(ev, kept, t0)
	policy, err := s.policyFor(ctx, ev)
	if err != nil {
		return IntakeResult{}, err
	}
	if policy == nil || !policy.Enabled {
		if err := s.logSkip(ctx, ev, "group_disabled", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "group_disabled"}, nil
	}
	snapshot, err := s.settings.Get(ctx)
	if err != nil {
		return IntakeResult{}, err
	}
	lookAhead := policy.HandledLookAhead
	if lookAhead <= 0 {
		lookAhead = 5
	}
	speech, speechOK := s.supportSpeech.recent(ev.ChatID, t0, l0SupportSpeechWindow)
	if s.quotedBySupport(ev) || l0SupportAlreadyHandled(ev, *policy, speech, speechOK, s.chatRecent.after(ev.ChatID, ev.MsgID, lookAhead), s.pack) {
		if err := s.logSkip(ctx, ev, "support_already_handled", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "support_already_handled"}, nil
	}
	skipSendCmd := ev.FromBot || ev.SenderKind == domain.SenderBot
	return s.handleBusiness(ctx, ev, *policy, snapshot, t0, skipSendCmd)
}

func (s *IntakeService) handleBusiness(
	ctx context.Context,
	ev domain.InboundEvent,
	policy domain.GroupPolicy,
	snapshot domain.SettingsData,
	t0 int64,
	skipSendCmd bool,
) (IntakeResult, error) {
	if plan := planQuickResponse(ev, snapshot, s.pack); plan != nil {
		return s.applyQuickPlan(ctx, ev, policy, snapshot, plan, t0)
	}

	// 带图消息一律进图片流水线：纯图只做 OCR，文字+图先理解文字。
	if !l0HasImage(ev) {
		textQuery, err := s.planTextQuery(ctx, ev, policy, snapshot, t0)
		if err != nil {
			return IntakeResult{}, err
		}
		if textQuery != nil {
			return *textQuery, nil
		}
		reason := "chitchat"
		if l0LooksLikeBusiness(ev.Text, s.pack) {
			reason = "no_rule_matched"
		}
		if err := s.logSkip(ctx, ev, reason, t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: reason}, nil
	}
	task := s.newTask(ev, map[string]any{
		"intent":       "GENERAL",
		"userText":     ev.Text,
		"media":        ev.Media,
		"msgType":      string(ev.MsgType),
		"replyToMsgId": ev.ReplyToMsgID,
		"replyToText":  ev.ReplyToText,
		"mediaGroupId": ev.MediaGroupID,
	}, domain.StateNew, skipSendCmd)
	if err := s.repo.SaveTask(ctx, task); err != nil {
		return IntakeResult{}, err
	}
	return IntakeResult{Action: IntakeDeferred, TaskID: task.TaskID, Reason: "needs_l1_l2"}, nil
}

// ============================ 机器人消息 ============================

func (s *IntakeService) handleBot(ctx context.Context, ev domain.InboundEvent, policy domain.GroupPolicy, snapshot domain.SettingsData, t0 int64) (IntakeResult, error) {
	// 1) 场景 C：下发回执
	plan := planQuickResponse(ev, snapshot, s.pack)
	if plan != nil && plan.Kind == QuickKindPayoutReceipt {
		return s.applyQuickPlan(ctx, ev, policy, snapshot, plan, t0)
	}

	// 2) 场景 D：/cu 汇率回包
	if cu := core.ParseCuReply(ev.Text); cu != nil {
		waiting, err := s.findWaiting(ctx, ev, "cu")
		if err != nil {
			return IntakeResult{}, err
		}
		if waiting != nil {
			return s.completeCuTask(ctx, ev, policy, snapshot, *waiting, cu.Rate, t0)
		}
	}

	// 3) 场景 A/B：/trx /query 回包裁决
	task, err := s.findWaiting(ctx, ev, "")
	if err != nil {
		return IntakeResult{}, err
	}
	if task == nil {
		if err := s.logSkip(ctx, ev, "no_waiting_task", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeIgnored, Reason: "no_waiting_task"}, nil
	}

	if payloadString(task.Payload, "cmd") == "cu" {
		// /cu 命令的等待任务但回包不是汇率格式 → 按机器人异常处理
		abnormal := templateText(snapshot, s.pack, "bot_abnormal")
		if policy.TestRecognize {
			st := domain.StateSkipped
			if err := s.patch(ctx, task.TaskID, intakeTaskPatch{state: &st, setDeadline: true}); err != nil {
				return IntakeResult{}, err
			}
			if err := s.log(ctx, ev, intakeLogPartial{
				taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogShadow,
				botReplyText: ev.Text, finalReply: abnormal, reason: "cu_reply_unparsed_shadow", startedAt: t0,
			}); err != nil {
				return IntakeResult{}, err
			}
			return IntakeResult{Action: IntakeShadow, TaskID: task.TaskID, ReplyKey: "bot_abnormal", ReplyText: abnormal}, nil
		}
		if policy.ReplyBotAbnormalEnabled {
			outboundKey, err := s.enqueueReply(ctx, *task, fmt.Sprintf("reply:%s:bot_abnormal", task.TaskID), abnormal, ev.MsgID, nil)
			if err != nil {
				return IntakeResult{}, err
			}
			st := domain.StateReplied
			if err := s.patch(ctx, task.TaskID, intakeTaskPatch{
				state: &st, setDeadline: true,
				payload: map[string]any{"replyKey": "bot_abnormal", "replyText": abnormal},
			}); err != nil {
				return IntakeResult{}, err
			}
			if err := s.log(ctx, ev, intakeLogPartial{
				taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogReplied,
				botReplyText: ev.Text, finalReply: abnormal, reason: "cu_reply_unparsed", startedAt: t0,
			}); err != nil {
				return IntakeResult{}, err
			}
			return IntakeResult{
				Action: IntakeBotDecided, TaskID: task.TaskID, RuleID: "R03", ReplyKey: "bot_abnormal",
				ReplyText: abnormal, OutboundKey: outboundKey, NextState: domain.StateReplied, DecisionAction: "REPLY",
			}, nil
		}
		st := domain.StateHuman
		if err := s.patch(ctx, task.TaskID, intakeTaskPatch{
			state: &st, setDeadline: true,
			payload: map[string]any{"reason": "cu_reply_unparsed"},
		}); err != nil {
			return IntakeResult{}, err
		}
		if err := s.repo.InsertTicket(ctx, domain.HumanTicketInput{
			ChatID: ev.ChatID, AnchorMsgID: task.AnchorMsgID, TaskID: task.TaskID,
			Reason: "cu_reply_unparsed", Detail: truncateRunes(ev.Text, 500),
		}); err != nil {
			return IntakeResult{}, err
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogHuman,
			botReplyText: ev.Text, reason: "cu_reply_unparsed", startedAt: t0,
		}); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{
			Action: IntakeBotDecided, TaskID: task.TaskID, RuleID: "R03",
			DecisionAction: "HUMAN", NextState: domain.StateHuman,
		}, nil
	}

	return s.decideBotReply(ctx, ev, policy, snapshot, task, t0)
}

// findWaiting 找等待机器人回包的任务；cmdKind 为空串表示不限定命令类型（对应 TS 的 null）。
func (s *IntakeService) findWaiting(ctx context.Context, ev domain.InboundEvent, cmdKind string) (*domain.TaskRecord, error) {
	var t *domain.TaskRecord
	var err error
	if ev.ReplyToMsgID > 0 {
		if t, err = s.repo.FindWaitingTaskByCmdMsg(ctx, ev.ChatID, ev.ReplyToMsgID); err != nil {
			return nil, err
		}
	}
	if t == nil && cmdKind != "" {
		if t, err = s.repo.FindWaitingTask(ctx, ev.ChatID, cmdKind); err != nil {
			return nil, err
		}
	}
	if t == nil {
		if t, err = s.repo.FindLatestTaskInState(ctx, ev.ChatID, domain.StateWaitingBotReply); err != nil {
			return nil, err
		}
	}
	if t == nil {
		if t, err = s.repo.FindLatestTaskInState(ctx, ev.ChatID, domain.StateCmdPending); err != nil {
			return nil, err
		}
	}
	if t == nil {
		return nil, nil
	}
	if cmdKind != "" && payloadString(t.Payload, "cmd") != cmdKind {
		return nil, nil
	}
	return t, nil
}

// toDeciding 让任务从任意等待态进入 DECIDING（容错：命令回执丢失时直接视为已到 WAITING_BOT_REPLY）。
func (s *IntakeService) toDeciding(ctx context.Context, task *domain.TaskRecord) error {
	if task.State == domain.StateCmdPending {
		if s1, ok := core.TryTransition(task.State, core.EventCmdSent); ok {
			task.State = s1
		}
	}
	if s2, ok := core.TryTransition(task.State, core.EventReplyCaptured); ok {
		task.State = s2
		st := s2
		return s.patch(ctx, task.TaskID, intakeTaskPatch{state: &st, setDeadline: true, deadlineAt: nil})
	}
	return nil
}

func (s *IntakeService) completeCuTask(ctx context.Context, ev domain.InboundEvent, policy domain.GroupPolicy, snapshot domain.SettingsData, task domain.TaskRecord, rateRaw string, t0 int64) (IntakeResult, error) {
	isVip, _ := task.Payload["isVip"].(bool)
	replyKey := "rate_reply"
	if isVip {
		replyKey = "vip_rate_reply"
	}
	rateNum, _ := strconv.ParseFloat(rateRaw, 64)
	replyText := core.RenderTemplate(templateText(snapshot, s.pack, replyKey), core.TemplateVars{
		"rate": formatRate(rateNum),
	})
	if policy.TestRecognize {
		st := domain.StateSkipped
		if err := s.patch(ctx, task.TaskID, intakeTaskPatch{
			state: &st, setDeadline: true,
			payload: map[string]any{"rate": rateRaw},
		}); err != nil {
			return IntakeResult{}, err
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogShadow,
			botReplyText: ev.Text, finalReply: replyText, reason: "cu_rate_shadow", startedAt: t0,
		}); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeShadow, TaskID: task.TaskID, Intent: "RATE_QUERY", ReplyKey: replyKey, ReplyText: replyText}, nil
	}
	if err := s.toDeciding(ctx, &task); err != nil {
		return IntakeResult{}, err
	}
	outboundKey, err := s.enqueueReply(ctx, task, fmt.Sprintf("reply:%s:cu_rate", task.TaskID), replyText, ev.MsgID, nil)
	if err != nil {
		return IntakeResult{}, err
	}
	st := domain.StateReplied
	if err := s.patch(ctx, task.TaskID, intakeTaskPatch{
		state: &st, setDeadline: true,
		payload: map[string]any{"replyKey": replyKey, "rate": rateRaw, "replyText": replyText},
	}); err != nil {
		return IntakeResult{}, err
	}
	if err := s.log(ctx, ev, intakeLogPartial{
		taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogReplied,
		botReplyText: ev.Text, finalReply: replyText, reason: "cu_rate", startedAt: t0,
	}); err != nil {
		return IntakeResult{}, err
	}
	return IntakeResult{
		Action: IntakeCuReplied, TaskID: task.TaskID, Intent: "RATE_QUERY",
		ReplyKey: replyKey, ReplyText: replyText, OutboundKey: outboundKey, NextState: domain.StateReplied,
	}, nil
}

func (s *IntakeService) decideBotReply(ctx context.Context, ev domain.InboundEvent, policy domain.GroupPolicy, snapshot domain.SettingsData, task *domain.TaskRecord, t0 int64) (IntakeResult, error) {
	parsed := core.ParseReplyWithConfig(ev.Text, s.pack.Config.ReplyParser)
	p := task.Payload
	source := domain.Source(payloadString(p, "source"))
	imageState := domain.ImageNone
	if v, ok := p["imageState"].(string); ok {
		imageState = domain.ImageState(v)
	}
	imageConfident := true
	if v, ok := p["imageConfident"].(bool); ok && !v {
		imageConfident = false
	}
	imageEid := payloadString(p, "imageEid")
	payloadOrderType := domain.OrderUnknown
	if v, ok := p["orderType"].(string); ok {
		payloadOrderType = domain.OrderType(v)
	}
	orderType := parsed.OrderType
	if orderType == domain.OrderUnknown {
		orderType = payloadOrderType
	}
	eidMatch := domain.EidMatchNotApplicable
	if imageEid != "" && parsed.BankFlow != "" {
		eidMatch = core.EidMatchVerdict(imageEid, parsed.BankFlow, imageConfident, s.pack.Config.Eid)
	}

	res := s.engine.Decide(core.DecisionContext{
		Source: source,
		Reply: core.DecisionReply{
			Kind:            parsed.Kind,
			CallbackOk:      parsed.Flags.CallbackOk,
			BankFlow:        parsed.BankFlow,
			MerchantOrderNo: parsed.MerchantOrderNo,
		},
		OrderType:      orderType,
		ImageState:     imageState,
		ImageConfident: imageConfident,
		EidMatch:       eidMatch,
		Cfg: core.DecisionCfg{
			ReplyBotAbnormalEnabled: policy.ReplyBotAbnormalEnabled,
			ReplyBlurryEnabled:      policy.ReplyBlurryEnabled,
			ReplyNoEidEnabled:       policy.ReplyNoEidEnabled,
		},
	})

	// 影子模式：只记录，不发送
	if policy.TestRecognize {
		if err := s.toDeciding(ctx, task); err != nil {
			return IntakeResult{}, err
		}
		st := domain.StateSkipped
		if err := s.patch(ctx, task.TaskID, intakeTaskPatch{
			state: &st, setDeadline: true,
			payload: map[string]any{"ruleId": res.RuleID, "decision": res},
		}); err != nil {
			return IntakeResult{}, err
		}
		text := ""
		if res.ReplyKey != "" {
			text = s.renderDecisionReply(snapshot, res, parsed.BankFlow, parsed.MerchantOrderNo)
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogShadow,
			botReplyText: ev.Text, finalReply: text, reason: "rule:" + res.RuleID, startedAt: t0,
		}); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{
			Action: IntakeShadow, TaskID: task.TaskID, Intent: payloadString(p, "intent"),
			RuleID: res.RuleID, ReplyKey: res.ReplyKey, ReplyText: text, DecisionAction: string(res.Action),
		}, nil
	}

	if err := s.toDeciding(ctx, task); err != nil {
		return IntakeResult{}, err
	}

	if res.Action == domain.ActionHuman {
		humanReason := res.Reason
		if humanReason == "" {
			humanReason = res.ReplyKey
		}
		if humanReason == "" {
			humanReason = res.RuleID
		}
		st := domain.StateHuman
		if err := s.patch(ctx, task.TaskID, intakeTaskPatch{
			state: &st, setDeadline: true,
			payload: map[string]any{
				"ruleId": res.RuleID, "decision": res, "replyKind": string(parsed.Kind), "reason": humanReason,
			},
		}); err != nil {
			return IntakeResult{}, err
		}
		if err := s.repo.InsertTicket(ctx, domain.HumanTicketInput{
			ChatID: ev.ChatID, AnchorMsgID: task.AnchorMsgID, TaskID: task.TaskID,
			Reason: humanReason, Detail: truncateRunes(ev.Text, 1000),
		}); err != nil {
			return IntakeResult{}, err
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogHuman,
			botReplyText: ev.Text, reason: humanReason, startedAt: t0,
		}); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{
			Action: IntakeBotDecided, TaskID: task.TaskID, Intent: payloadString(p, "intent"),
			RuleID: res.RuleID, DecisionAction: "HUMAN", NextState: domain.StateHuman,
		}, nil
	}

	if res.Action == domain.ActionSkip {
		st := domain.StateSkipped
		if err := s.patch(ctx, task.TaskID, intakeTaskPatch{
			state: &st, setDeadline: true,
			payload: map[string]any{"ruleId": res.RuleID, "decision": res},
		}); err != nil {
			return IntakeResult{}, err
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogSkipped,
			botReplyText: ev.Text, reason: res.RuleID, startedAt: t0,
		}); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{
			Action: IntakeBotDecided, TaskID: task.TaskID, RuleID: res.RuleID,
			DecisionAction: "SKIP", NextState: domain.StateSkipped,
		}, nil
	}

	text := s.renderDecisionReply(snapshot, res, parsed.BankFlow, parsed.MerchantOrderNo)

	if res.Action == domain.ActionAskOrderNo {
		next, ok := core.TryTransition(task.State, core.EventDecidedAsk)
		if !ok {
			return IntakeResult{}, fmt.Errorf("状态迁移失败: %s --DECIDED_ASK--> ?", task.State)
		}
		deadline := s.deadlineFromNow(s.opts.AskTimeoutSec)
		key := fmt.Sprintf("reply:%s:%s:ask", task.TaskID, res.RuleID)
		outboundKey, err := s.enqueueReply(ctx, *task, key, text, ev.MsgID, map[string]any{"ask": true})
		if err != nil {
			return IntakeResult{}, err
		}
		if err := s.patch(ctx, task.TaskID, intakeTaskPatch{
			state: &next, setDeadline: true, deadlineAt: deadline,
			payload: map[string]any{
				"ruleId": res.RuleID, "decision": res, "replyKey": res.ReplyKey,
				"replyKind": string(parsed.Kind), "askPending": true,
			},
		}); err != nil {
			return IntakeResult{}, err
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogReplied,
			botReplyText: ev.Text, finalReply: text, reason: "rule:" + res.RuleID, startedAt: t0,
		}); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{
			Action: IntakeBotDecided, TaskID: task.TaskID, Intent: payloadString(p, "intent"),
			RuleID: res.RuleID, ReplyKey: res.ReplyKey, ReplyText: text, OutboundKey: outboundKey,
			NextState: next, DecisionAction: string(res.Action),
		}, nil
	}

	// REPLY / REPLY_WITH_FLOW / REPLY_WITH_TEXT
	next, ok := core.TryTransition(task.State, core.EventDecidedReply)
	if !ok {
		return IntakeResult{}, fmt.Errorf("状态迁移失败: %s --DECIDED_REPLY--> ?", task.State)
	}
	key := fmt.Sprintf("reply:%s:%s", task.TaskID, res.RuleID)
	outboundKey, err := s.enqueueReply(ctx, *task, key, text, ev.MsgID, nil)
	if err != nil {
		return IntakeResult{}, err
	}
	s.maybeEnqueueSourceClick(ctx, *task, policy, parsed.Kind, parsed.Flags.CallbackOk)
	if err := s.patch(ctx, task.TaskID, intakeTaskPatch{
		state: &next, setDeadline: true, deadlineAt: nil,
		payload: map[string]any{
			"ruleId": res.RuleID, "decision": res, "replyKey": res.ReplyKey,
			"replyKind": string(parsed.Kind), "replyText": text,
		},
	}); err != nil {
		return IntakeResult{}, err
	}
	if err := s.log(ctx, ev, intakeLogPartial{
		taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogReplied,
		botReplyText: ev.Text, finalReply: text, reason: "rule:" + res.RuleID, startedAt: t0,
	}); err != nil {
		return IntakeResult{}, err
	}
	return IntakeResult{
		Action: IntakeBotDecided, TaskID: task.TaskID, Intent: payloadString(p, "intent"),
		RuleID: res.RuleID, ReplyKey: res.ReplyKey, ReplyText: text, OutboundKey: outboundKey,
		NextState: next, DecisionAction: string(res.Action),
	}, nil
}

func (s *IntakeService) renderDecisionReply(snapshot domain.SettingsData, res core.DecisionResult, bankFlow, merchantOrderNo string) string {
	tpl := templateText(snapshot, s.pack, res.ReplyKey)
	return core.RenderTemplate(tpl, core.TemplateVars{
		"bank_flow":         bankFlow,
		"merchant_order_no": merchantOrderNo,
	})
}

// ============================ 快速场景 C~F ============================

func (s *IntakeService) applyQuickPlan(ctx context.Context, ev domain.InboundEvent, policy domain.GroupPolicy, snapshot domain.SettingsData, plan *QuickPlan, t0 int64) (IntakeResult, error) {
	if plan.Kind == QuickKindSendCuCmd {
		task := s.newTask(ev, map[string]any{
			"intent": "RATE_QUERY", "isVip": plan.IsVip, "cmd": "cu", "userText": ev.Text, "command": plan.Command,
		}, domain.StateCmdPending, false)
		if s.inCooldown(ev.ChatID, policy) {
			if err := s.logSkip(ctx, ev, "chat_cooldown", t0); err != nil {
				return IntakeResult{}, err
			}
			return IntakeResult{Action: IntakeCooldown, Reason: "chat_cooldown"}, nil
		}
		if policy.TestRecognize {
			shadow := task
			shadow.State = domain.StateSkipped
			if err := s.repo.SaveTask(ctx, shadow); err != nil {
				return IntakeResult{}, err
			}
			if err := s.log(ctx, ev, intakeLogPartial{
				taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogShadow,
				commandSent: plan.Command, reason: "rate_bot_shadow", startedAt: t0,
			}); err != nil {
				return IntakeResult{}, err
			}
			return IntakeResult{Action: IntakeShadow, TaskID: task.TaskID, Intent: "RATE_QUERY"}, nil
		}
		task.DeadlineAt = s.deadlineFromNow(s.opts.CuReplyTimeoutSec)
		if err := s.repo.SaveTask(ctx, task); err != nil {
			return IntakeResult{}, err
		}
		outboundKey, err := s.enqueueCmd(ctx, task, plan.Command, ev.MsgID)
		if err != nil {
			return IntakeResult{}, err
		}
		s.markCooldown(ev.ChatID)
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogReplied,
			commandSent: plan.Command, reason: "rate_bot_cmd", startedAt: t0,
		}); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{
			Action: IntakeCuCmdQueued, TaskID: task.TaskID, Intent: "RATE_QUERY",
			OutboundKey: outboundKey, NextState: domain.StateCmdPending,
		}, nil
	}

	// PAYOUT_RECEIPT（机器人回执）/ QUICK_REPLY（汇率手工、费率、通道话术）
	isBotReceipt := plan.Kind == QuickKindPayoutReceipt
	if !isBotReceipt && s.inCooldown(ev.ChatID, policy) {
		if err := s.logSkip(ctx, ev, "chat_cooldown", t0); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeCooldown, Reason: "chat_cooldown"}, nil
	}

	payload := map[string]any{
		"intent":         plan.Intent,
		"replyKey":       plan.ReplyKey,
		"replyText":      plan.ReplyText,
		"userText":       ev.Text,
		"groupKey":       "",
		"matchedKeyword": "",
		"receiptKind":    "",
	}
	if plan.Kind == QuickKindQuickReply {
		payload["groupKey"] = plan.GroupKey
		payload["matchedKeyword"] = plan.MatchedKeyword
	}
	if plan.Kind == QuickKindPayoutReceipt {
		payload["receiptKind"] = plan.ReceiptKind
	}
	task := s.newTask(ev, payload, domain.StateReplied, false)

	if policy.TestRecognize {
		shadow := task
		shadow.State = domain.StateSkipped
		if err := s.repo.SaveTask(ctx, shadow); err != nil {
			return IntakeResult{}, err
		}
		botReplyText := ""
		if isBotReceipt {
			botReplyText = ev.Text
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogShadow,
			botReplyText: botReplyText, finalReply: plan.ReplyText, reason: "quick:" + plan.ReplyKey, startedAt: t0,
		}); err != nil {
			return IntakeResult{}, err
		}
		return IntakeResult{Action: IntakeShadow, TaskID: task.TaskID, Intent: plan.Intent, ReplyKey: plan.ReplyKey, ReplyText: plan.ReplyText}, nil
	}

	if err := s.repo.SaveTask(ctx, task); err != nil {
		return IntakeResult{}, err
	}
	outboundKey, err := s.enqueueReply(ctx, task, fmt.Sprintf("reply:%s:quick", task.TaskID), plan.ReplyText, ev.MsgID, nil)
	if err != nil {
		return IntakeResult{}, err
	}
	if !isBotReceipt {
		s.markCooldown(ev.ChatID)
	}
	botReplyText := ""
	if isBotReceipt {
		botReplyText = ev.Text
	}
	if err := s.log(ctx, ev, intakeLogPartial{
		taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogReplied,
		botReplyText: botReplyText, finalReply: plan.ReplyText, reason: "quick:" + plan.ReplyKey, startedAt: t0,
	}); err != nil {
		return IntakeResult{}, err
	}
	return IntakeResult{
		Action: IntakeQuickReplied, TaskID: task.TaskID, Intent: plan.Intent,
		ReplyKey: plan.ReplyKey, ReplyText: plan.ReplyText, OutboundKey: outboundKey, NextState: domain.StateReplied,
	}, nil
}

func (s *IntakeService) inCooldown(chatID int64, policy domain.GroupPolicy) bool {
	if !s.cooldownEnabled() || policy.CooldownSec <= 0 {
		return false
	}
	s.lastQuickMu.Lock()
	last, ok := s.lastQuickAt[chatID]
	s.lastQuickMu.Unlock()
	if !ok {
		return false
	}
	return s.nowMs()-last < int64(policy.CooldownSec)*1000
}

func (s *IntakeService) markCooldown(chatID int64) {
	if !s.cooldownEnabled() {
		return
	}
	s.lastQuickMu.Lock()
	s.lastQuickAt[chatID] = s.nowMs()
	s.lastQuickMu.Unlock()
}

// ============================ 补单号（ASK_ORDER_NO 后续） ============================

func (s *IntakeService) tryOrderNoFollowUp(ctx context.Context, ev domain.InboundEvent, policy domain.GroupPolicy, snapshot domain.SettingsData, t0 int64) (*IntakeResult, error) {
	_ = snapshot
	// 补单号后发 /query，属 query 功能
	if s.pack == nil || !s.pack.FeatureEnabled(core.FeatureQuery) {
		return nil, nil
	}
	candidates := core.ExtractOrderNoCandidates(ev.Text, s.pack.Config.OrderNo)
	if len(candidates) == 0 {
		return nil, nil
	}

	awaiting, err := s.repo.FindLatestTaskInState(ctx, ev.ChatID, domain.StateAwaitingOrderNo)
	if err != nil {
		return nil, err
	}
	if awaiting == nil {
		return nil, nil
	}
	// 引用了别的消息且既不是我们的提问消息也不是原消息 → 不认领
	if ev.ReplyToMsgID > 0 {
		askMsgID := payloadInt64(awaiting.Payload["askMsgId"])
		if askMsgID > 0 && ev.ReplyToMsgID != askMsgID && ev.ReplyToMsgID != awaiting.AnchorMsgID {
			return nil, nil
		}
	}

	orderNo := candidates[0].Value
	next, ok := core.TryTransition(awaiting.State, core.EventOrderProvided)
	if !ok {
		return nil, nil
	}
	cmd := s.pack.Config.Quick.Commands.Query + " " + orderNo

	if policy.TestRecognize {
		st := domain.StateSkipped
		if err := s.patch(ctx, awaiting.TaskID, intakeTaskPatch{
			state: &st, setDeadline: true,
			payload: map[string]any{"orderNo": orderNo},
		}); err != nil {
			return nil, err
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: awaiting.TaskID, tierUsed: "QUICK", status: domain.LogShadow,
			commandSent: cmd, reason: "order_provided_shadow", startedAt: t0,
		}); err != nil {
			return nil, err
		}
		return &IntakeResult{
			Action: IntakeShadow, TaskID: awaiting.TaskID, Intent: payloadString(awaiting.Payload, "intent"),
			ReplyKey: "query_cmd", ReplyText: cmd,
		}, nil
	}

	// 「仅 D 号先要订单号」的任务补到订单号后，来源切换为 OrderNumber（后续按 R10* 裁决），避免再命中 R01 循环追问
	prevSource := payloadString(awaiting.Payload, "source")
	nextSource := prevSource
	if prevSource == "RefundAskOrderNumber" {
		nextSource = "OrderNumber"
	}

	if err := s.patch(ctx, awaiting.TaskID, intakeTaskPatch{
		state: &next, setDeadline: true, deadlineAt: s.deadlineFromNow(s.botReplyTimeoutSec()),
		payload: map[string]any{"orderNo": orderNo, "cmd": "query", "command": cmd, "source": nextSource},
	}); err != nil {
		return nil, err
	}
	updated, err := s.repo.GetTask(ctx, awaiting.TaskID)
	if err != nil {
		return nil, err
	}
	target := *awaiting
	if updated != nil {
		target = *updated
	}
	outboundKey, err := s.enqueueCmd(ctx, target, cmd, ev.MsgID)
	if err != nil {
		return nil, err
	}
	if err := s.log(ctx, ev, intakeLogPartial{
		taskID: awaiting.TaskID, tierUsed: "QUICK", status: domain.LogReplied,
		commandSent: cmd, reason: "order_provided", startedAt: t0,
	}); err != nil {
		return nil, err
	}
	return &IntakeResult{
		Action: IntakeOrderProvided, TaskID: awaiting.TaskID, Intent: payloadString(awaiting.Payload, "intent"),
		OutboundKey: outboundKey, NextState: next,
	}, nil
}

// ============================ 文本确定性 L1：订单号 / 流水号 ============================

func (s *IntakeService) planTextQuery(ctx context.Context, ev domain.InboundEvent, policy domain.GroupPolicy, snapshot domain.SettingsData, t0 int64) (*IntakeResult, error) {
	text := ev.Text
	orderNo := ""
	if candidates := core.ExtractOrderNoCandidates(text, s.pack.Config.OrderNo); len(candidates) > 0 {
		orderNo = candidates[0].Value
	}
	eids := make([]string, 0, 2)
	for _, e := range core.FindEidsInText(text) {
		if core.ValidateEid(e).OK {
			eids = append(eids, e)
		}
	}
	eidE, eidD := "", ""
	for _, e := range eids {
		if eidE == "" && strings.HasPrefix(e, "E") {
			eidE = e
		}
		if eidD == "" && strings.HasPrefix(e, "D") {
			eidD = e
		}
	}

	if orderNo == "" && eidE == "" && eidD == "" {
		return nil, nil
	}

	// 按功能开关裁剪：当前默认仅 trx（E 流水）
	if orderNo != "" && (s.pack == nil || !s.pack.FeatureEnabled(core.FeatureQuery)) {
		orderNo = ""
	}
	if eidE != "" && (s.pack == nil || !s.pack.FeatureEnabled(core.FeatureTrx)) {
		eidE = ""
	}
	if eidD != "" && (s.pack == nil || !s.pack.FeatureEnabled(core.FeatureAskOrder)) {
		eidD = ""
	}
	if orderNo == "" && eidE == "" && eidD == "" {
		return nil, nil
	}

	commands := s.pack.Config.Quick.Commands

	// 仅 D 号：先要订单号（R01 / R11b 的入口）
	if orderNo == "" && eidE == "" && eidD != "" {
		textAsk := templateText(snapshot, s.pack, "ask_order_number")
		task := s.newTask(ev, map[string]any{
			"intent":         "ORDER_MATCH_QUERY",
			"source":         string(domain.SourceRefundAskOrderNumber),
			"refundEid":      eidD,
			"imageState":     string(domain.ImageOnlyD),
			"imageConfident": true,
			"userText":       text,
		}, domain.StateAwaitingOrderNo, false)
		task.DeadlineAt = s.deadlineFromNow(s.opts.AskTimeoutSec)
		if policy.TestRecognize {
			shadow := task
			shadow.State = domain.StateSkipped
			shadow.DeadlineAt = nil
			if err := s.repo.SaveTask(ctx, shadow); err != nil {
				return nil, err
			}
			if err := s.log(ctx, ev, intakeLogPartial{
				taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogShadow,
				finalReply: textAsk, reason: "rule:R01", startedAt: t0,
			}); err != nil {
				return nil, err
			}
			return &IntakeResult{
				Action: IntakeShadow, TaskID: task.TaskID, RuleID: "R01",
				ReplyKey: "ask_order_number", ReplyText: textAsk,
			}, nil
		}
		if err := s.repo.SaveTask(ctx, task); err != nil {
			return nil, err
		}
		outboundKey, err := s.enqueueReply(ctx, task, fmt.Sprintf("reply:%s:ask", task.TaskID), textAsk, ev.MsgID, map[string]any{"ask": true})
		if err != nil {
			return nil, err
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogReplied,
			finalReply: textAsk, reason: "rule:R01", startedAt: t0,
		}); err != nil {
			return nil, err
		}
		return &IntakeResult{
			Action: IntakeQueryCmdQueued, TaskID: task.TaskID, Intent: "ORDER_MATCH_QUERY", RuleID: "R01",
			ReplyKey: "ask_order_number", ReplyText: textAsk, OutboundKey: outboundKey, NextState: domain.StateAwaitingOrderNo,
		}, nil
	}

	var source domain.Source
	var intent string
	var cmdKind, command string
	imageState := domain.ImageNone
	imageEid := ""
	orderType := domain.OrderUnknown
	if orderNo != "" && eidE != "" {
		source = domain.SourceBothFlows
		intent = "ORDER_MATCH_QUERY"
		cmdKind = "query"
		command = commands.Query + " " + orderNo
		imageState = domain.ImageHasE
		imageEid = eidE
	} else if orderNo != "" {
		source = domain.SourceOrderNumber
		intent = "ORDER_MATCH_QUERY"
		cmdKind = "query"
		command = commands.Query + " " + orderNo
		imageState = domain.ImageNone
	} else {
		source = domain.SourceBankFlow
		intent = "TRX_IMAGE_QUERY"
		cmdKind = "trx"
		command = commands.Trx + " " + eidE
		imageState = domain.ImageHasE
		imageEid = eidE
		orderType = domain.OrderUnknown
	}

	task := s.newTask(ev, map[string]any{
		"intent":         intent,
		"source":         string(source),
		"cmd":            cmdKind,
		"command":        command,
		"orderNo":        orderNo,
		"imageState":     string(imageState),
		"imageEid":       imageEid,
		"imageConfident": true,
		"orderType":      string(orderType),
		"userText":       text,
	}, domain.StateCmdPending, false)

	if policy.TestRecognize {
		shadow := task
		shadow.State = domain.StateSkipped
		shadow.DeadlineAt = nil
		if err := s.repo.SaveTask(ctx, shadow); err != nil {
			return nil, err
		}
		if err := s.log(ctx, ev, intakeLogPartial{
			taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogShadow,
			commandSent: command, reason: "text_query_shadow:" + string(source), startedAt: t0,
		}); err != nil {
			return nil, err
		}
		return &IntakeResult{
			Action: IntakeShadow, TaskID: task.TaskID, Intent: intent, RuleID: "TEXT_QUERY", ReplyText: command,
		}, nil
	}

	task.DeadlineAt = s.deadlineFromNow(s.botReplyTimeoutSec())
	if err := s.repo.SaveTask(ctx, task); err != nil {
		return nil, err
	}
	outboundKey, err := s.enqueueCmd(ctx, task, command, ev.MsgID)
	if err != nil {
		return nil, err
	}
	if err := s.log(ctx, ev, intakeLogPartial{
		taskID: task.TaskID, tierUsed: "QUICK", status: domain.LogReplied,
		commandSent: command, reason: "text_query:" + string(source), startedAt: t0,
	}); err != nil {
		return nil, err
	}
	return &IntakeResult{
		Action: IntakeQueryCmdQueued, TaskID: task.TaskID, Intent: intent,
		OutboundKey: outboundKey, NextState: domain.StateCmdPending,
	}, nil
}
