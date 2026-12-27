// 定时巡检：超时任务处理 + 过期下行租约回收（对应 TS src/services/scheduler.ts）。
//   - AWAITING_ORDER_NO 超时 → HUMAN + 工单
//   - WAITING_BOT_REPLY / CMD_PENDING 超时：群开启「机器人异常自动回复」→ 回 bot_abnormal 并 REPLIED；否则 → HUMAN + 工单
//   - DISPATCHED 租约过期 → 回到 RETRY（由分片重新拉取，幂等由 idempotency_key 保证）
package service

import (
	"context"
	"fmt"
	"math"
	"time"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
)

// SchedulerService 定时巡检服务。
type SchedulerService struct {
	repo      repo.Repository
	settings  *SettingsService
	pack      *scenario.ScenarioPack
	liveFeed  *LiveFeed
	nowFn     func() time.Time
	batchSize int
}

// NewSchedulerService 创建巡检服务（对应 TS new SchedulerService(opts)）。
func NewSchedulerService(opts SchedulerOptions) *SchedulerService {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = 200
	}
	return &SchedulerService{
		repo:      opts.Repo,
		settings:  opts.Settings,
		pack:      opts.Pack,
		liveFeed:  opts.LiveFeed,
		nowFn:     nowFn,
		batchSize: batchSize,
	}
}

// Tick 执行一轮巡检（对应 TS tick()）。
func (s *SchedulerService) Tick(ctx context.Context) (SchedulerTickResult, error) {
	now := s.nowFn()
	nowMs := now.UnixMilli()
	nowISO := domain.FormatISO(now)
	result := SchedulerTickResult{Details: []SchedulerDetail{}}

	due, err := s.repo.ListDueTasks(ctx, now, s.batchSize)
	if err != nil {
		return result, err
	}
	var snapshot *domain.SettingsData
	if len(due) > 0 {
		snap, err := s.settings.Get(ctx)
		if err != nil {
			return result, err
		}
		snapshot = &snap
	}

	for _, task := range due {
		switch task.State {
		case domain.StateAwaitingOrderNo:
			to, ok := core.TryTransition(task.State, core.EventTimeoutHuman)
			if !ok {
				continue
			}
			if err := s.repo.PatchTask(ctx, task.TaskID, domain.TaskPatch{
				State:       domain.Ptr(to),
				SetDeadline: true,
				DeadlineAt:  nil,
				Payload: map[string]any{
					"reason":      "await_order_no_timeout",
					"timedOutAt":  nowISO,
					"updatedAtMs": nowMs,
				},
			}); err != nil {
				return result, err
			}
			deadlineMs := nowMs
			if task.DeadlineAt != nil {
				deadlineMs = task.DeadlineAt.UnixMilli()
			}
			detail := fmt.Sprintf("等待补订单号超过 %ds", int(math.Round(float64(nowMs-deadlineMs)/1000)))
			if err := s.repo.InsertTicket(ctx, domain.HumanTicketInput{
				ChatID:      task.ChatID,
				AnchorMsgID: task.AnchorMsgID,
				TaskID:      task.TaskID,
				Reason:      "await_order_no_timeout",
				Detail:      detail,
			}); err != nil {
				return result, err
			}
			if err := s.repo.InsertLog(ctx, domain.MessageLogInput{
				TaskID:      task.TaskID,
				ChatID:      task.ChatID,
				AccountID:   task.AccountID,
				UserID:      task.UserID,
				BatchID:     task.BatchID,
				AnchorMsgID: task.AnchorMsgID,
				FromBot:     task.FromBot,
				TierUsed:    "TIMER",
				UserText:    "",
				LatencyMs:   0,
				Status:      domain.LogTimeout,
				Reason:      "await_order_no_timeout",
				MsgTsMs:     payloadInt64(task.Payload["msgTsMs"]),
			}); err != nil {
				return result, err
			}
			result.Humanized++
			result.Details = append(result.Details, SchedulerDetail{
				TaskID: task.TaskID, From: task.State, To: to, Reason: "await_order_no_timeout",
			})

		case domain.StateWaitingBotReply, domain.StateCmdPending:
			policy, err := s.repo.GetPolicy(ctx, task.ChatID)
			if err != nil {
				return result, err
			}
			abnormalEnabled := true
			if policy != nil {
				abnormalEnabled = policy.ReplyBotAbnormalEnabled
			}
			baseState := task.State
			if task.State == domain.StateCmdPending {
				baseState = domain.StateWaitingBotReply
			}

			if abnormalEnabled && snapshot != nil {
				to, ok := core.TryTransition(baseState, core.EventTimeout)
				if !ok {
					continue
				}
				text := templateText(*snapshot, s.pack, "bot_abnormal")
				inserted, err := s.repo.EnqueueOutbound(ctx, domain.NewOutbound(domain.OutboundDraft{
					TaskID:         task.TaskID,
					IdempotencyKey: "reply:" + task.TaskID + ":bot_abnormal_timeout",
					TenantID:       task.TenantID,
					AccountID:      task.AccountID,
					ChatID:         task.ChatID,
					TopicRootID:    task.TopicRootID,
					ReplyToMsgID:   task.AnchorMsgID,
					ActionType:     domain.OutboundSendReply,
					Payload: map[string]any{
						"text":         text,
						"replyToMsgId": task.AnchorMsgID,
					},
				}))
				if err != nil {
					return result, err
				}
				if inserted {
					PushLiveReply(s.liveFeed, task.ChatID, task.AccountID, text, task.AnchorMsgID, nowMs)
				}
				if err := s.repo.PatchTask(ctx, task.TaskID, domain.TaskPatch{
					State:       domain.Ptr(to),
					SetDeadline: true,
					DeadlineAt:  nil,
					Payload: map[string]any{
						"reason":      "bot_reply_timeout",
						"replyKey":    "bot_abnormal",
						"replyText":   text,
						"updatedAtMs": nowMs,
					},
				}); err != nil {
					return result, err
				}
				if err := s.repo.InsertLog(ctx, domain.MessageLogInput{
					TaskID:      task.TaskID,
					ChatID:      task.ChatID,
					AccountID:   task.AccountID,
					UserID:      task.UserID,
					BatchID:     task.BatchID,
					AnchorMsgID: task.AnchorMsgID,
					FromBot:     task.FromBot,
					TierUsed:    "TIMER",
					UserText:    "",
					FinalReply:  text,
					LatencyMs:   0,
					Status:      domain.LogTimeout,
					Reason:      "bot_reply_timeout_abnormal_reply",
					MsgTsMs:     payloadInt64(task.Payload["msgTsMs"]),
				}); err != nil {
					return result, err
				}
				result.RepliedAbnormal++
				result.Details = append(result.Details, SchedulerDetail{
					TaskID: task.TaskID, From: task.State, To: to, Reason: "bot_reply_timeout",
				})
				continue
			}

			to, ok := core.TryTransition(baseState, core.EventTimeoutHuman)
			if !ok {
				continue
			}
			if err := s.repo.PatchTask(ctx, task.TaskID, domain.TaskPatch{
				State:       domain.Ptr(to),
				SetDeadline: true,
				DeadlineAt:  nil,
				Payload: map[string]any{
					"reason":      "bot_reply_timeout",
					"timedOutAt":  nowISO,
					"updatedAtMs": nowMs,
				},
			}); err != nil {
				return result, err
			}
			if err := s.repo.InsertTicket(ctx, domain.HumanTicketInput{
				ChatID:      task.ChatID,
				AnchorMsgID: task.AnchorMsgID,
				TaskID:      task.TaskID,
				Reason:      "bot_reply_timeout",
				Detail:      fmt.Sprintf("等待机器人回包超时（state=%s）", task.State),
			}); err != nil {
				return result, err
			}
			if err := s.repo.InsertLog(ctx, domain.MessageLogInput{
				TaskID:      task.TaskID,
				ChatID:      task.ChatID,
				AccountID:   task.AccountID,
				UserID:      task.UserID,
				BatchID:     task.BatchID,
				AnchorMsgID: task.AnchorMsgID,
				FromBot:     task.FromBot,
				TierUsed:    "TIMER",
				UserText:    "",
				LatencyMs:   0,
				Status:      domain.LogTimeout,
				Reason:      "bot_reply_timeout",
				MsgTsMs:     payloadInt64(task.Payload["msgTsMs"]),
			}); err != nil {
				return result, err
			}
			result.Humanized++
			result.Details = append(result.Details, SchedulerDetail{
				TaskID: task.TaskID, From: task.State, To: to, Reason: "bot_reply_timeout",
			})
		}
	}

	requeued, err := s.repo.RequeueExpiredOutbound(ctx, now)
	if err != nil {
		return result, err
	}
	result.RequeuedOutbound = requeued
	return result, nil
}
