package core_test

import (
	"errors"
	"testing"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
)

func mustTransition(t *testing.T, from domain.TaskState, ev core.TaskEvent, want domain.TaskState) {
	t.Helper()
	got, err := core.Transition(from, ev)
	if err != nil {
		t.Fatalf("%s --(%s)--> error: %v", from, ev, err)
	}
	if got != want {
		t.Fatalf("%s --(%s)--> %s, want %s", from, ev, got, want)
	}
}

func TestStateMachineMainChain(t *testing.T) {
	mustTransition(t, domain.StateNew, core.EventDebounceStart, domain.StateDebouncing)
	mustTransition(t, domain.StateDebouncing, core.EventStartL1, domain.StateL1Processing)
	mustTransition(t, domain.StateL1Processing, core.EventToL2, domain.StateL2Queued)
	mustTransition(t, domain.StateL2Queued, core.EventL2Start, domain.StateL2Processing)
	mustTransition(t, domain.StateL2Processing, core.EventToCmd, domain.StateCmdPending)
	mustTransition(t, domain.StateCmdPending, core.EventCmdSent, domain.StateWaitingBotReply)
	mustTransition(t, domain.StateWaitingBotReply, core.EventReplyCaptured, domain.StateDeciding)
	mustTransition(t, domain.StateDeciding, core.EventDecidedReply, domain.StateReplied)
}

func TestStateMachineWaitingStates(t *testing.T) {
	mustTransition(t, domain.StateAwaitingOrderNo, core.EventOrderProvided, domain.StateCmdPending)
	mustTransition(t, domain.StateAwaitingOrderNo, core.EventTimeoutHuman, domain.StateHuman)
	mustTransition(t, domain.StateWaitingBotReply, core.EventTimeout, domain.StateReplied)
	mustTransition(t, domain.StateWaitingBotReply, core.EventTimeoutHuman, domain.StateHuman)
}

func TestStateMachineHumanResolved(t *testing.T) {
	mustTransition(t, domain.StateHuman, core.EventTicketResolved, domain.StateSkipped)
}

func TestStateMachineInvalidTransition(t *testing.T) {
	_, err := core.Transition(domain.StateReplied, core.EventStartL1)
	var ite *core.InvalidTransitionError
	if !errors.As(err, &ite) {
		t.Fatalf("err = %v, want *InvalidTransitionError", err)
	}
	if ite.From != domain.StateReplied || ite.Event != core.EventStartL1 {
		t.Fatalf("err fields = %+v", ite)
	}
	if ite.Error() != "非法状态迁移: REPLIED --(START_L1)--> ?" {
		t.Fatalf("err msg = %q", ite.Error())
	}
	if _, ok := core.TryTransition(domain.StateReplied, core.EventStartL1); ok {
		t.Fatal("REPLIED --START_L1--> should be invalid")
	}
	if _, ok := core.TryTransition(domain.StateNew, core.EventCmdSent); ok {
		t.Fatal("NEW --CMD_SENT--> should be invalid")
	}
}

func TestStateMachineTerminal(t *testing.T) {
	for _, s := range []domain.TaskState{domain.StateReplied, domain.StateSkipped, domain.StateFailed} {
		if !core.IsTerminal(s) {
			t.Fatalf("%s should be terminal", s)
		}
	}
	for _, s := range []domain.TaskState{domain.StateHuman, domain.StateWaitingBotReply} {
		if core.IsTerminal(s) {
			t.Fatalf("%s should not be terminal", s)
		}
	}
}

// TestStateMachineTableComplete 对照 TS 迁移表：每个合法迁移对都能命中，其余组合全部非法。
func TestStateMachineTableComplete(t *testing.T) {
	type tr struct {
		from domain.TaskState
		ev   core.TaskEvent
		to   domain.TaskState
	}
	all := []tr{
		{domain.StateNew, core.EventL0Skip, domain.StateSkipped},
		{domain.StateNew, core.EventDebounceStart, domain.StateDebouncing},
		{domain.StateNew, core.EventStartL1, domain.StateL1Processing},
		{domain.StateDebouncing, core.EventStartL1, domain.StateL1Processing},
		{domain.StateDebouncing, core.EventToSkip, domain.StateSkipped},
		{domain.StateDebouncing, core.EventToHuman, domain.StateHuman},
		{domain.StateL1Processing, core.EventToCmd, domain.StateCmdPending},
		{domain.StateL1Processing, core.EventToAskOrder, domain.StateAwaitingOrderNo},
		{domain.StateL1Processing, core.EventToL2, domain.StateL2Queued},
		{domain.StateL1Processing, core.EventToHuman, domain.StateHuman},
		{domain.StateL1Processing, core.EventToSkip, domain.StateSkipped},
		{domain.StateL2Queued, core.EventL2Start, domain.StateL2Processing},
		{domain.StateL2Queued, core.EventToHuman, domain.StateHuman},
		{domain.StateL2Queued, core.EventToSkip, domain.StateSkipped},
		{domain.StateL2Processing, core.EventToCmd, domain.StateCmdPending},
		{domain.StateL2Processing, core.EventToAskOrder, domain.StateAwaitingOrderNo},
		{domain.StateL2Processing, core.EventToHuman, domain.StateHuman},
		{domain.StateL2Processing, core.EventToSkip, domain.StateSkipped},
		{domain.StateL2Processing, core.EventL2Requeue, domain.StateL2Queued},
		{domain.StateAwaitingOrderNo, core.EventOrderProvided, domain.StateCmdPending},
		{domain.StateAwaitingOrderNo, core.EventTimeoutHuman, domain.StateHuman},
		{domain.StateAwaitingOrderNo, core.EventToSkip, domain.StateSkipped},
		{domain.StateCmdPending, core.EventCmdSent, domain.StateWaitingBotReply},
		{domain.StateCmdPending, core.EventCmdFailed, domain.StateHuman},
		{domain.StateCmdPending, core.EventToSkip, domain.StateSkipped},
		{domain.StateWaitingBotReply, core.EventReplyCaptured, domain.StateDeciding},
		{domain.StateWaitingBotReply, core.EventTimeout, domain.StateReplied},
		{domain.StateWaitingBotReply, core.EventTimeoutHuman, domain.StateHuman},
		{domain.StateWaitingBotReply, core.EventToSkip, domain.StateSkipped},
		{domain.StateDeciding, core.EventDecidedReply, domain.StateReplied},
		{domain.StateDeciding, core.EventDecidedAsk, domain.StateAwaitingOrderNo},
		{domain.StateDeciding, core.EventDecidedHuman, domain.StateHuman},
		{domain.StateDeciding, core.EventToSkip, domain.StateSkipped},
		{domain.StateHuman, core.EventTicketResolved, domain.StateSkipped},
	}
	allowed := map[[2]string]bool{}
	for _, x := range all {
		allowed[[2]string{string(x.from), string(x.ev)}] = true
		if got, ok := core.TryTransition(x.from, x.ev); !ok || got != x.to {
			t.Fatalf("%s --(%s)--> %s/%v, want %s", x.from, x.ev, got, ok, x.to)
		}
	}
	states := []domain.TaskState{
		domain.StateNew, domain.StateDebouncing, domain.StateL1Processing, domain.StateL2Queued, domain.StateL2Processing,
		domain.StateCmdPending, domain.StateAwaitingOrderNo, domain.StateWaitingBotReply, domain.StateDeciding,
		domain.StateReplied, domain.StateHuman, domain.StateSkipped, domain.StateFailed,
	}
	events := []core.TaskEvent{
		core.EventL0Skip, core.EventDebounceStart, core.EventStartL1, core.EventToCmd, core.EventToAskOrder, core.EventToL2,
		core.EventToHuman, core.EventToSkip, core.EventL2Start, core.EventL2Requeue, core.EventOrderProvided, core.EventTimeout,
		core.EventTimeoutHuman, core.EventCmdSent, core.EventCmdFailed, core.EventReplyCaptured, core.EventDecidedReply,
		core.EventDecidedAsk, core.EventDecidedHuman, core.EventTicketResolved,
	}
	for _, s := range states {
		for _, ev := range events {
			_, ok := core.TryTransition(s, ev)
			if ok != allowed[[2]string{string(s), string(ev)}] {
				t.Fatalf("%s --(%s)--> ok=%v, table says %v", s, ev, ok, allowed[[2]string{string(s), string(ev)}])
			}
		}
	}
}
