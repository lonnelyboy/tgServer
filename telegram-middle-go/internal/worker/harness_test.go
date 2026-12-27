package worker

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
	"telegram-cs-go/internal/service"
)

// harness 对应 TS tests/_harness.ts（参考 internal/service/harness_test.go）：内存仓储 + 配置/接入/下行服务，统一可控时钟。
type harness struct {
	pack     *scenario.ScenarioPack
	repo     *repo.MemoryRepository
	settings *service.SettingsService
	intake   *service.IntakeService
	outbound *service.OutboundService
	clock    *harnessClock
	seq      int
}

type harnessClock struct{ t time.Time }

func (c *harnessClock) now() time.Time { return c.t }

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

// makeHarness policy 非 nil 时写入群 1001 的策略（对应 TS makeHarness({ policy })）。
func makeHarness(t *testing.T, policy func(p *domain.GroupPolicy)) *harness {
	t.Helper()
	pack, err := scenario.LoadDir("../../scenario-packs/pix")
	if err != nil {
		t.Fatalf("加载场景包失败: %v", err)
	}
	// 单测覆盖 A~F；生产包默认仅 trx。抖动默认关掉，避免图片用例被缓冲。
	pack.Config.Features = core.FeaturesAllOn()
	_ = pack.SetDebounceSec(0, false)
	clk := &harnessClock{t: time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)}
	r := repo.NewMemory(pack, &repo.MemoryOptions{Now: clk.now})
	if policy != nil {
		if err := r.UpsertPolicy(context.Background(), harnessBasePolicy(1001, "acc1", policy)); err != nil {
			t.Fatal(err)
		}
	}
	settings := service.NewSettingsService(r, &service.SettingsOptions{Now: clk.now})
	defaultPolicy := harnessBasePolicy(0, "", policy)
	intake, err := service.NewIntakeService(service.IntakeOptions{
		Repo:          r,
		Settings:      settings,
		Pack:          pack,
		Now:           clk.now,
		DefaultPolicy: &defaultPolicy,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &harness{
		pack:     pack,
		repo:     r,
		settings: settings,
		intake:   intake,
		outbound: service.NewOutboundService(r, &service.OutboundOptions{Now: clk.now}),
		clock:    clk,
	}
}

func (h *harness) userEvent(mods ...func(*domain.InboundEvent)) domain.InboundEvent {
	h.seq++
	ev := domain.InboundEvent{
		TenantID:    "default",
		EventID:     "evt-" + strconv.Itoa(h.seq),
		AccountID:   "acc1",
		ChatID:      1001,
		MsgID:       int64(5000 + h.seq),
		UserID:      777,
		SenderKind:  domain.SenderUser,
		MsgType:     domain.MsgText,
		GroupID:     "1001",
		Media:       []domain.MediaRef{},
		Keyboard:    []string{},
		MsgTsMs:     h.clock.now().UnixMilli(),
		TopicRootID: 0,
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

func (h *harness) handle(t *testing.T, ev domain.InboundEvent) service.IntakeResult {
	t.Helper()
	res, err := h.intake.Handle(context.Background(), ev)
	if err != nil {
		t.Fatalf("intake.Handle(%s): %v", ev.EventID, err)
	}
	return res
}

func (h *harness) task(t *testing.T, id string) *domain.TaskRecord {
	t.Helper()
	task, err := h.repo.GetTask(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func pullAll(t *testing.T, h *harness) []domain.OutboundRecord {
	t.Helper()
	recs, err := h.outbound.Pull(context.Background(), "acc1", 50)
	if err != nil {
		t.Fatalf("outbound.Pull: %v", err)
	}
	return recs
}

func pullAndAck(t *testing.T, h *harness) []domain.OutboundRecord {
	t.Helper()
	recs := pullAll(t, h)
	msgID := int64(90000)
	for _, rec := range recs {
		msgID++
		id := msgID
		if _, err := h.outbound.Ack(context.Background(), rec.IdempotencyKey, service.OutboundAckInput{OK: true, SentMsgID: &id}); err != nil {
			t.Fatalf("outbound.Ack(%s): %v", rec.IdempotencyKey, err)
		}
	}
	return recs
}

// payloadInt64 读取 payload 里的数字（int64 / float64 / json.Number 等）。
func payloadInt64(t *testing.T, payload map[string]any, key string) int64 {
	t.Helper()
	switch v := payload[key].(type) {
	case int64:
		return v
	case *int64:
		if v == nil {
			t.Fatalf("payload[%s] 为 nil", key)
		}
		return *v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	default:
		n, err := strconv.ParseInt(fmt.Sprint(v), 10, 64)
		if err != nil {
			t.Fatalf("payload[%s] 不是数字: %#v", key, payload[key])
		}
		return n
	}
}
