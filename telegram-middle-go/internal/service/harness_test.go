package service

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/scenario"
)

// harness 对应 TS tests/_harness.ts：内存仓储 + 配置/接入/下行/调度服务，统一可控时钟。
type harness struct {
	pack      *scenario.ScenarioPack
	repo      *repo.MemoryRepository
	settings  *SettingsService
	intake    *IntakeService
	outbound  *OutboundService
	scheduler *SchedulerService
	liveFeed  *LiveFeed
	clock     *harnessClock
	seq       int
}

type harnessClock struct{ t time.Time }

func (c *harnessClock) now() time.Time { return c.t }

func (c *harnessClock) advance(ms int64) { c.t = c.t.Add(time.Duration(ms) * time.Millisecond) }

type harnessOpts struct {
	// Policy 非 nil：以 newGroupPolicy(1001, "acc1") 为底（Enabled=true, CooldownSec=0）应用 fn 后写入仓储。
	// intake 的 DefaultPolicy 与 TS 一致始终为 {enabled:true, cooldownSec:0, ...policy}（Policy 为 nil 时不应用 fn）。
	Policy  func(p *domain.GroupPolicy)
	StartMs int64 // 0 → 2026-01-05T10:00:00.000Z
}

// harnessBasePolicy 对应 TS newGroupPolicy(chatId, accountId, { enabled: true, cooldownSec: 0, ...opts.policy })。
func harnessBasePolicy(chatID int64, accountID string, fn func(p *domain.GroupPolicy)) domain.GroupPolicy {
	p := domain.NewGroupPolicy(chatID, accountID)
	p.Enabled = true
	p.CooldownSec = 0
	if fn != nil {
		fn(&p)
	}
	return p
}

func makeHarness(opts ...harnessOpts) *harness {
	var o harnessOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	pack, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		panic(fmt.Sprintf("makeHarness: 加载场景包失败: %v", err))
	}
	// 单测覆盖 A~F；生产包默认仅 trx。抖动默认关掉，专项用例再打开。
	pack.Config.Features = core.FeaturesAllOn()
	_ = pack.SetDebounceSec(0, false)
	start := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	if o.StartMs != 0 {
		start = time.UnixMilli(o.StartMs).UTC()
	}
	clk := &harnessClock{t: start}

	r := repo.NewMemory(pack, &repo.MemoryOptions{Now: clk.now})
	if o.Policy != nil {
		if err := r.UpsertPolicy(context.Background(), harnessBasePolicy(1001, "acc1", o.Policy)); err != nil {
			panic(fmt.Sprintf("makeHarness: 写入群策略失败: %v", err))
		}
	}
	settings := NewSettingsService(r, &SettingsOptions{Now: clk.now})
	defaultPolicy := harnessBasePolicy(0, "", o.Policy)
	feed := NewLiveFeed(50)
	intake, err := NewIntakeService(IntakeOptions{
		Repo:          r,
		Settings:      settings,
		Pack:          pack,
		Now:           clk.now,
		DefaultPolicy: &defaultPolicy,
		LiveFeed:      feed,
	})
	if err != nil {
		panic(fmt.Sprintf("makeHarness: 创建 intake 失败: %v", err))
	}
	outbound := NewOutboundService(r, &OutboundOptions{Now: clk.now})
	scheduler := NewSchedulerService(SchedulerOptions{Repo: r, Settings: settings, Pack: pack, LiveFeed: feed, Now: clk.now})
	return &harness{
		pack:      pack,
		repo:      r,
		settings:  settings,
		intake:    intake,
		outbound:  outbound,
		scheduler: scheduler,
		liveFeed:  feed,
		clock:     clk,
	}
}

func (h *harness) advance(ms int64) { h.clock.advance(ms) }

func (h *harness) userEvent(mods ...func(*domain.InboundEvent)) domain.InboundEvent {
	h.seq++
	ev := domain.InboundEvent{
		TenantID:     "default",
		EventID:      "evt-" + strconv.Itoa(h.seq),
		AccountID:    "acc1",
		ChatID:       1001,
		MsgID:        int64(5000 + h.seq),
		TopicRootID:  0,
		UserID:       777,
		SenderKind:   domain.SenderUser,
		FromBot:      false,
		IsOut:        false,
		MsgType:      domain.MsgText,
		Text:         "",
		ReplyToMsgID: 0,
		GroupID:      "1001",
		Media:        []domain.MediaRef{},
		Keyboard:     []string{},
		MsgTsMs:      h.clock.now().UnixMilli(),
	}
	for _, m := range mods {
		if m != nil {
			m(&ev)
		}
	}
	return ev
}

func (h *harness) botEvent(mods ...func(*domain.InboundEvent)) domain.InboundEvent {
	defaults := func(e *domain.InboundEvent) {
		e.FromBot = true
		e.SenderKind = domain.SenderBot
		e.SenderName = "QueryBot"
		e.MsgType = domain.MsgText
	}
	return h.userEvent(append([]func(*domain.InboundEvent){defaults}, mods...)...)
}

func (h *harness) handle(t *testing.T, ev domain.InboundEvent) IntakeResult {
	t.Helper()
	res, err := h.intake.Handle(context.Background(), ev)
	if err != nil {
		t.Fatalf("intake.Handle(%s): %v", ev.EventID, err)
	}
	return res
}

func (h *harness) tick(t *testing.T) SchedulerTickResult {
	t.Helper()
	res, err := h.scheduler.Tick(context.Background())
	if err != nil {
		t.Fatalf("scheduler.Tick: %v", err)
	}
	return res
}

func pullAll(t *testing.T, h *harness, accountID string) []domain.OutboundRecord {
	t.Helper()
	recs, err := h.outbound.Pull(context.Background(), accountID, 50)
	if err != nil {
		t.Fatalf("outbound.Pull(%s): %v", accountID, err)
	}
	return recs
}

func pullAndAck(t *testing.T, h *harness, accountID string, startMsgID int64) []domain.OutboundRecord {
	t.Helper()
	recs := pullAll(t, h, accountID)
	msgID := startMsgID
	for _, rec := range recs {
		msgID++
		id := msgID
		if _, err := h.outbound.Ack(context.Background(), rec.IdempotencyKey, OutboundAckInput{OK: true, SentMsgID: &id}); err != nil {
			t.Fatalf("outbound.Ack(%s): %v", rec.IdempotencyKey, err)
		}
	}
	return recs
}
