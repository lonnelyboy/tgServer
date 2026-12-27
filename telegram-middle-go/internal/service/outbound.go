// 下行发送服务：分片拉起 → 发送 → 回执。
// 回执分类：成功 → SENT 并推进任务状态；FLOOD_WAIT_x → RETRY（按 x 秒退避）；
// 其余错误 → 指数退避 RETRY，达到 max_attempts → FAILED，并推进任务到 HUMAN + 建工单。
//
// 对应 TS src/services/outbound.ts。
package service

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
)

// outboundTerminalErrors 不可重试的终态错误码（与 TS TERMINAL_ERRORS 一致）。
var outboundTerminalErrors = map[string]bool{
	"CHAT_WRITE_FORBIDDEN":      true,
	"CHAT_SEND_PLAIN_FORBIDDEN": true,
	"USER_BANNED_IN_CHANNEL":    true,
	"USER_IS_BLOCKED":           true,
	"CHAT_ID_INVALID":           true,
	"PEER_ID_INVALID":           true,
	"CHANNEL_PRIVATE":           true,
	"YOU_BLOCKED_USER":          true,
	"MESSAGE_TOO_LONG":          true,
	"CHAT_RESTRICTED":           true,
}

// outboundFloodWaitRe 匹配 Telegram FLOOD_WAIT_x（对应 TS /FLOOD_WAIT_(\d+)/）。
var outboundFloodWaitRe = regexp.MustCompile(`FLOOD_WAIT_(\d+)`)

// outboundMaxFloodN 保证 (n+1)*1000 不溢出 int。
var outboundMaxFloodN = (int(^uint(0)>>1) - 1) / 1000

// classifySendError 回执错误分类（对应 TS classifySendError）：
//   - 含 FLOOD_WAIT_n → RETRY，retryAfterMs = (n+1)*1000
//   - 冒号前错误码属于终态错误 → FAILED（retryAfterMs = nil）
//   - 其余 → RETRY，指数退避 min(60000, 1000 * 2^max(0, attempt-1))
func classifySendError(errMsg string, attempt int) (outcome domain.OutboundOutcome, retryAfterMs *int) {
	if m := outboundFloodWaitRe.FindStringSubmatch(errMsg); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			if n > outboundMaxFloodN {
				n = outboundMaxFloodN
			}
			ms := (n + 1) * 1000
			return domain.OutcomeRetry, &ms
		}
		// 数字超出 int 范围（Atoi 失败）时按普通错误走指数退避。
	}
	code := strings.TrimSpace(strings.SplitN(errMsg, ":", 2)[0])
	if outboundTerminalErrors[code] {
		return domain.OutcomeFailed, nil
	}
	exp := attempt - 1
	if exp < 0 {
		exp = 0
	}
	var backoff int
	if exp >= 6 { // 1000 * 2^6 = 64000 > 60000，封顶
		backoff = 60000
	} else {
		backoff = 1000 << uint(exp)
		if backoff > 60000 {
			backoff = 60000
		}
	}
	return domain.OutcomeRetry, &backoff
}

// OutboundService 下行发送服务（对应 TS OutboundService）。
type OutboundService struct {
	repo repo.Repository
	opts OutboundOptions
}

// NewOutboundService 创建下行服务；opts 为 nil 或零值字段取默认（lease 30s / botReply 90s / ask 120s / now time.Now）。
func NewOutboundService(r repo.Repository, opts *OutboundOptions) *OutboundService {
	var o OutboundOptions
	if opts != nil {
		o = *opts
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Lease <= 0 {
		o.Lease = 30 * time.Second
	}
	if o.BotReplyTimeoutSec == 0 {
		o.BotReplyTimeoutSec = 90
	}
	if o.AskTimeoutSec == 0 {
		o.AskTimeoutSec = 120
	}
	return &OutboundService{repo: r, opts: o}
}

func (s *OutboundService) now() time.Time {
	if s.opts.Now != nil {
		return s.opts.Now()
	}
	return time.Now()
}

func (s *OutboundService) botReplyTimeoutSec() int {
	if s.opts.Pack != nil {
		if sec := s.opts.Pack.BotReplyTimeoutSec(); sec > 0 {
			return sec
		}
	}
	if s.opts.BotReplyTimeoutSec > 0 {
		return s.opts.BotReplyTimeoutSec
	}
	return 90
}

// Pull 拉取某账号待发下行（抢占为 DISPATCHED + 租约）。limit <= 0 → 20（对应 TS 默认参数 limit = 20）。
func (s *OutboundService) Pull(ctx context.Context, accountID string, limit int) ([]domain.OutboundRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	lease := s.opts.Lease
	if lease <= 0 {
		lease = 30 * time.Second
	}
	return s.repo.PullOutbound(ctx, accountID, limit, lease)
}

// Ack 处理发送回执（对应 TS ack）。
func (s *OutboundService) Ack(ctx context.Context, idempotencyKey string, input OutboundAckInput) (OutboundAckResult, error) {
	rec, err := s.repo.GetOutbound(ctx, idempotencyKey)
	if err != nil {
		return OutboundAckResult{}, err
	}
	if rec == nil {
		return OutboundAckResult{Outcome: "NOT_FOUND"}, nil
	}
	// ack 幂等：重复 ack 终态消息直接返回当前状态，不再推进任务/建工单
	switch rec.State {
	case domain.OutboundSent, domain.OutboundFailed, domain.OutboundAborted:
		state := string(rec.State)
		return OutboundAckResult{Outcome: state, State: state}, nil
	}

	if input.OK {
		if err := s.repo.AckOutbound(ctx, idempotencyKey, domain.OutboundAck{
			Outcome:   domain.OutcomeSent,
			SentMsgID: input.SentMsgID,
		}); err != nil {
			return OutboundAckResult{}, err
		}
		if err := s.onSent(ctx, *rec, input.SentMsgID); err != nil {
			return OutboundAckResult{}, err
		}
		return OutboundAckResult{Outcome: "SENT", State: "SENT"}, nil
	}

	errMsg := input.Error
	if errMsg == "" {
		errMsg = "UNKNOWN_ERROR"
	}
	outcome, retryAfterMs := classifySendError(errMsg, rec.Attempts)
	if err := s.repo.AckOutbound(ctx, idempotencyKey, domain.OutboundAck{
		Outcome:      outcome,
		Error:        errMsg,
		RetryAfterMs: retryAfterMs,
	}); err != nil {
		return OutboundAckResult{}, err
	}
	after, err := s.repo.GetOutbound(ctx, idempotencyKey)
	if err != nil {
		return OutboundAckResult{}, err
	}
	if after != nil && after.State == domain.OutboundFailed {
		if err := s.onFailed(ctx, *rec, errMsg); err != nil {
			return OutboundAckResult{}, err
		}
		return OutboundAckResult{Outcome: "FAILED", State: "FAILED"}, nil
	}
	return OutboundAckResult{Outcome: "RETRY", RetryAfterMs: retryAfterMs, State: "RETRY"}, nil
}

// outboundSentMsgIDValue 生成 payload 中的消息 id 值：nil → 无类型 nil（JSON null），
// 非 nil → 复制的 *int64（避免与调用方共享指针）。
func outboundSentMsgIDValue(v *int64) any {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}

// outboundPayloadAsk 判断下行 payload 是否为询问消息（rec.payload['ask'] === true）。
func outboundPayloadAsk(payload map[string]any) bool {
	if payload == nil {
		return false
	}
	v, ok := payload["ask"].(bool)
	return ok && v
}

// onSent 分片发送成功后推进任务状态（对应 TS onSent）。
func (s *OutboundService) onSent(ctx context.Context, rec domain.OutboundRecord, sentMsgID *int64) error {
	task, err := s.repo.GetTask(ctx, rec.TaskID)
	if err != nil {
		return err
	}
	if task == nil {
		return nil
	}
	now := s.now()
	nowMs := now.UnixMilli()
	nowISO := domain.FormatISO(now)

	if rec.ActionType == domain.OutboundSendCmd {
		if task.State != domain.StateCmdPending {
			return nil
		}
		botTimeout := s.botReplyTimeoutSec()
		deadline := now.Add(time.Duration(botTimeout) * time.Second)
		state := domain.StateWaitingBotReply
		return s.repo.PatchTask(ctx, task.TaskID, domain.TaskPatch{
			State: &state,
			Payload: map[string]any{
				"cmdMsgId":    outboundSentMsgIDValue(sentMsgID),
				"updatedAtMs": nowMs,
			},
			SetDeadline: true,
			DeadlineAt:  &deadline,
		})
	}

	if rec.ActionType == domain.OutboundSendReply && outboundPayloadAsk(rec.Payload) {
		askTimeout := s.opts.AskTimeoutSec
		if askTimeout == 0 {
			askTimeout = 120
		}
		if task.State == domain.StateAwaitingOrderNo {
			deadline := now.Add(time.Duration(askTimeout) * time.Second)
			return s.repo.PatchTask(ctx, task.TaskID, domain.TaskPatch{
				Payload: map[string]any{
					"askMsgId":    outboundSentMsgIDValue(sentMsgID),
					"askPending":  false,
					"updatedAtMs": nowMs,
				},
				SetDeadline: true,
				DeadlineAt:  &deadline,
			})
		}
		return nil
	}

	return s.repo.PatchTask(ctx, task.TaskID, domain.TaskPatch{
		Payload: map[string]any{
			"sentMsgId":   outboundSentMsgIDValue(sentMsgID),
			"sentAt":      nowISO,
			"updatedAtMs": nowMs,
		},
	})
}

// onFailed 命令/询问消息彻底发不出去 → 任务转人工并建工单（对应 TS onFailed）。
func (s *OutboundService) onFailed(ctx context.Context, rec domain.OutboundRecord, errMsg string) error {
	task, err := s.repo.GetTask(ctx, rec.TaskID)
	if err != nil {
		return err
	}
	if task == nil {
		return nil
	}
	nowMs := s.now().UnixMilli()

	if rec.ActionType == domain.OutboundSendCmd && task.State == domain.StateCmdPending {
		state := domain.StateHuman
		if err := s.repo.PatchTask(ctx, task.TaskID, domain.TaskPatch{
			State: &state,
			Payload: map[string]any{
				"reason":      "cmd_send_failed",
				"lastError":   errMsg,
				"updatedAtMs": nowMs,
			},
			SetDeadline: true,
			DeadlineAt:  nil, // 置 NULL
		}); err != nil {
			return err
		}
		return s.repo.InsertTicket(ctx, domain.HumanTicketInput{
			ChatID:      task.ChatID,
			AnchorMsgID: task.AnchorMsgID,
			TaskID:      task.TaskID,
			Reason:      "cmd_send_failed",
			Detail:      errMsg,
		})
	}

	if rec.ActionType == domain.OutboundSendReply && outboundPayloadAsk(rec.Payload) && task.State == domain.StateAwaitingOrderNo {
		state := domain.StateHuman
		if err := s.repo.PatchTask(ctx, task.TaskID, domain.TaskPatch{
			State: &state,
			Payload: map[string]any{
				"reason":      "ask_send_failed",
				"lastError":   errMsg,
				"updatedAtMs": nowMs,
			},
			SetDeadline: true,
			DeadlineAt:  nil, // 置 NULL
		}); err != nil {
			return err
		}
		return s.repo.InsertTicket(ctx, domain.HumanTicketInput{
			ChatID:      task.ChatID,
			AnchorMsgID: task.AnchorMsgID,
			TaskID:      task.TaskID,
			Reason:      "ask_send_failed",
			Detail:      errMsg,
		})
	}
	return nil
}
