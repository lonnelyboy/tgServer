// 任务状态机：唯一允许的状态迁移表（与 docs/OpsBot-商用框架-v2.md §5.3 一一对应）。
// 对应 TS src/core/stateMachine.ts。
package core

import (
	"fmt"

	"telegram-cs-go/internal/domain"
)

// TaskEvent 任务事件。
type TaskEvent string

const (
	EventL0Skip         TaskEvent = "L0_SKIP"
	EventDebounceStart  TaskEvent = "DEBOUNCE_START"
	EventStartL1        TaskEvent = "START_L1"
	EventToCmd          TaskEvent = "TO_CMD"
	EventToAskOrder     TaskEvent = "TO_ASK_ORDER"
	EventToL2           TaskEvent = "TO_L2"
	EventToHuman        TaskEvent = "TO_HUMAN"
	EventToSkip         TaskEvent = "TO_SKIP"
	EventL2Start        TaskEvent = "L2_START"
	EventL2Requeue      TaskEvent = "L2_REQUEUE"
	EventOrderProvided  TaskEvent = "ORDER_PROVIDED"
	EventTimeout        TaskEvent = "TIMEOUT"
	EventTimeoutHuman   TaskEvent = "TIMEOUT_HUMAN"
	EventCmdSent        TaskEvent = "CMD_SENT"
	EventCmdFailed      TaskEvent = "CMD_FAILED"
	EventReplyCaptured  TaskEvent = "REPLY_CAPTURED"
	EventDecidedReply   TaskEvent = "DECIDED_REPLY"
	EventDecidedAsk     TaskEvent = "DECIDED_ASK"
	EventDecidedHuman   TaskEvent = "DECIDED_HUMAN"
	EventTicketResolved TaskEvent = "TICKET_RESOLVED"
)

var taskTransitions = map[domain.TaskState]map[TaskEvent]domain.TaskState{
	domain.StateNew: {
		EventL0Skip:        domain.StateSkipped,
		EventDebounceStart: domain.StateDebouncing,
		EventStartL1:       domain.StateL1Processing,
	},
	domain.StateDebouncing: {
		EventStartL1: domain.StateL1Processing,
		EventToSkip:  domain.StateSkipped,
		EventToHuman: domain.StateHuman,
	},
	domain.StateL1Processing: {
		EventToCmd:      domain.StateCmdPending,
		EventToAskOrder: domain.StateAwaitingOrderNo,
		EventToL2:       domain.StateL2Queued,
		EventToHuman:    domain.StateHuman,
		EventToSkip:     domain.StateSkipped,
	},
	domain.StateL2Queued: {
		EventL2Start: domain.StateL2Processing,
		EventToHuman: domain.StateHuman,
		EventToSkip:  domain.StateSkipped,
	},
	domain.StateL2Processing: {
		EventToCmd:      domain.StateCmdPending,
		EventToAskOrder: domain.StateAwaitingOrderNo,
		EventToHuman:    domain.StateHuman,
		EventToSkip:     domain.StateSkipped,
		EventL2Requeue:  domain.StateL2Queued,
	},
	domain.StateAwaitingOrderNo: {
		EventOrderProvided: domain.StateCmdPending,
		EventTimeoutHuman:  domain.StateHuman,
		EventToSkip:        domain.StateSkipped,
	},
	domain.StateCmdPending: {
		EventCmdSent:   domain.StateWaitingBotReply,
		EventCmdFailed: domain.StateHuman,
		EventToSkip:    domain.StateSkipped,
	},
	domain.StateWaitingBotReply: {
		EventReplyCaptured: domain.StateDeciding,
		EventTimeout:       domain.StateReplied, // 机器人异常话术开启时的超时出口
		EventTimeoutHuman:  domain.StateHuman,
		EventToSkip:        domain.StateSkipped,
	},
	domain.StateDeciding: {
		EventDecidedReply: domain.StateReplied,
		EventDecidedAsk:   domain.StateAwaitingOrderNo,
		EventDecidedHuman: domain.StateHuman,
		EventToSkip:       domain.StateSkipped,
	},
	domain.StateHuman: {
		EventTicketResolved: domain.StateSkipped,
	},
	domain.StateReplied: {},
	domain.StateSkipped: {},
	domain.StateFailed:  {},
}

// InvalidTransitionError 非法状态迁移。
type InvalidTransitionError struct {
	From  domain.TaskState
	Event TaskEvent
}

func (e *InvalidTransitionError) Error() string {
	return fmt.Sprintf("非法状态迁移: %s --(%s)--> ?", e.From, e.Event)
}

// IsTerminal 终态判定（REPLIED / SKIPPED / FAILED）。
func IsTerminal(state domain.TaskState) bool { return state.IsTerminal() }

// TryTransition 计算目标状态；非法迁移返回 ("", false)。
func TryTransition(from domain.TaskState, event TaskEvent) (domain.TaskState, bool) {
	next, ok := taskTransitions[from][event]
	return next, ok
}

// Transition 计算目标状态；非法迁移返回 *InvalidTransitionError。
func Transition(from domain.TaskState, event TaskEvent) (domain.TaskState, error) {
	next, ok := TryTransition(from, event)
	if !ok {
		return "", &InvalidTransitionError{From: from, Event: event}
	}
	return next, nil
}
