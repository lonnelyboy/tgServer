// 推送中心：按 accountId 找当前持有连接的转发端推送 outbox；入队即触发（进程内回调 + 总线跨实例）。
//   - 推送 = outbound.Pull（占租约、同群 FIFO）→ pusher(items)
//   - 没有连接 / 推送失败：消息留在 outbox（DISPATCHED），租约到期由 scheduler 回收 → 下一次 tick 或 notify 重发
//   - 兜底 tick：每 pollInterval 对已连接账号回查一次 outbox（租约回收重发）
//
// 对应 TS src/gateway/hub.ts。
package gateway

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/repo"
	"telegram-cs-go/internal/service"
)

// OutboundPusher 推送函数：把一批下行项发给当前连接（对应 TS OutboundPusher）。
type OutboundPusher func(items []OutboundItem) error

// OutboundBus 跨实例的下行入队通知（Redis 频道 gateway:outbound:{accountId}）。
// nil = 只走进程内回调。
type OutboundBus interface {
	PublishOutbound(ctx context.Context, accountID string) error
	// SubscribeOutbound 非阻塞：内部起 goroutine 直到 ctx 结束；只有首次订阅失败才返回 error。
	SubscribeOutbound(ctx context.Context, fn func(accountID string)) error
}

// outboundPusher 已注册的推送函数（指针身份用于 unregister 比对，对应 TS 函数引用比较）。
type outboundPusher struct {
	accountID string
	fn        OutboundPusher
}

// hubOptions 推送中心选项（对应 TS GatewayHubOptions）。
type hubOptions struct {
	outbound *service.OutboundService
	rep      repo.Repository
	bus      OutboundBus
	limit    int           // 0 → 20
	poll     time.Duration // >0 启用兜底 tick（0 不启用，默认值在 Gateway 层处理）
	onError  func(accountID string, err error)
	logger   *slog.Logger
}

// hubWaiter 长轮询等待者。
type hubWaiter struct {
	ch chan struct{}
}

// hub 推送中心（对应 TS GatewayHub）。
type hub struct {
	outbound *service.OutboundService
	bus      OutboundBus
	limit    int
	poll     time.Duration
	onError  func(accountID string, err error)
	logger   *slog.Logger
	mu       sync.Mutex
	pushers  map[string]*outboundPusher
	busy     map[string]bool
	again    map[string]bool
	waiters  map[string]map[*hubWaiter]struct{}
	started  bool
	stopped  bool
	stopCh   chan struct{}
	stopOnce sync.Once
	baseCtx  context.Context
}

// newHub 创建推送中心，并订阅仓储的「下行入队」回调（任意位置入队成功即通知网关）。
func newHub(opts *hubOptions) *hub {
	h := &hub{
		outbound: opts.outbound,
		bus:      opts.bus,
		limit:    opts.limit,
		poll:     opts.poll,
		onError:  opts.onError,
		logger:   opts.logger,
		pushers:  map[string]*outboundPusher{},
		busy:     map[string]bool{},
		again:    map[string]bool{},
		waiters:  map[string]map[*hubWaiter]struct{}{},
		stopCh:   make(chan struct{}),
		baseCtx:  context.Background(),
	}
	if h.limit <= 0 {
		h.limit = 20
	}
	if h.logger == nil {
		h.logger = slog.Default()
	}
	if opts.rep != nil {
		opts.rep.SubscribeOutboundEnqueued(func(accountID string) { h.notify(accountID) })
	}
	return h
}

// register 注册某账号的推送函数（WS 连接 hello 后 / 连接断开时 unregister）。
func (h *hub) register(accountID string, p *outboundPusher) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	h.pushers[accountID] = p
}

// unregister 注销某账号的推送函数；传入非 nil 时仅当当前注册的就是它才注销。
func (h *hub) unregister(accountID string, p *outboundPusher) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p != nil && h.pushers[accountID] != p {
		return
	}
	delete(h.pushers, accountID)
}

func (h *hub) isRegistered(accountID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.pushers[accountID]
	return ok
}

func (h *hub) reportError(accountID string, err error) {
	if h.onError != nil {
		func() {
			defer func() { _ = recover() }()
			h.onError(accountID, err)
		}()
		return
	}
	h.logger.Error("[gateway] push error account=" + accountID + ": " + err.Error())
}

// start 启动兜底 tick 与总线订阅（幂等）；只有首次总线订阅失败才返回 error（同时已调 onError）。
func (h *hub) start(ctx context.Context) error {
	h.mu.Lock()
	if h.started || h.stopped {
		h.mu.Unlock()
		return nil
	}
	h.started = true
	if ctx != nil {
		h.baseCtx = ctx
	}
	baseCtx := h.baseCtx
	h.mu.Unlock()

	if h.poll > 0 {
		go h.tickLoop(baseCtx)
	}
	if h.bus != nil {
		err := h.bus.SubscribeOutbound(baseCtx, func(accountID string) {
			h.wakeWaiters(accountID)
			if h.isRegistered(accountID) {
				go func() {
					if _, err := h.pushNow(baseCtx, accountID); err != nil {
						h.reportError(accountID, err)
					}
				}()
			}
		})
		if err != nil {
			h.reportError("", err)
			return err
		}
	}
	return nil
}

// tickLoop 兜底 tick：每 poll 对已连接账号回查一次 outbox。
func (h *hub) tickLoop(ctx context.Context) {
	t := time.NewTicker(h.poll)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			h.mu.Lock()
			ids := make([]string, 0, len(h.pushers))
			for id := range h.pushers {
				ids = append(ids, id)
			}
			h.mu.Unlock()
			for _, id := range ids {
				go func(accountID string) {
					if _, err := h.pushNow(ctx, accountID); err != nil {
						h.reportError(accountID, err)
					}
				}(id)
			}
		case <-h.stopCh:
			return
		case <-ctx.Done():
			return
		}
	}
}

// stop 停止 hub：停 tick、唤醒全部长轮询等待者、清空注册表。总线订阅由 ctx 取消（Gateway.Close 取消）。
func (h *hub) stop() {
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return
	}
	h.stopped = true
	h.stopOnce.Do(func() { close(h.stopCh) })
	waiters := make([]*hubWaiter, 0)
	for _, set := range h.waiters {
		for w := range set {
			waiters = append(waiters, w)
		}
	}
	h.waiters = map[string]map[*hubWaiter]struct{}{}
	h.pushers = map[string]*outboundPusher{}
	h.mu.Unlock()
	for _, w := range waiters {
		select {
		case w.ch <- struct{}{}:
		default:
		}
	}
}

// notify 有消息入队：立即尝试推送本地连接；配了总线则广播给持有该账号连接的其它实例。
func (h *hub) notify(accountID string) {
	h.mu.Lock()
	stopped := h.stopped
	_, registered := h.pushers[accountID]
	ctx := h.baseCtx
	h.mu.Unlock()
	if stopped {
		return
	}
	h.wakeWaiters(accountID)
	if registered {
		go func() {
			if _, err := h.pushNow(ctx, accountID); err != nil {
				h.reportError(accountID, err)
			}
		}()
	}
	if h.bus != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		go func() { _ = h.bus.PublishOutbound(ctx, accountID) }()
	}
}

// pushNow 拉取并推给当前连接；返回本次推送条数。同一账号串行执行（busy + again，避免并发重复拉取）。
func (h *hub) pushNow(ctx context.Context, accountID string) (int, error) {
	h.mu.Lock()
	if h.stopped || h.pushers[accountID] == nil {
		h.mu.Unlock()
		return 0, nil
	}
	if h.busy[accountID] {
		h.again[accountID] = true
		h.mu.Unlock()
		return 0, nil
	}
	h.busy[accountID] = true
	h.mu.Unlock()

	pushed := 0
	var retErr error
	for {
		h.mu.Lock()
		p := h.pushers[accountID]
		h.mu.Unlock()
		if p == nil {
			break
		}
		recs, err := h.outbound.Pull(ctx, accountID, h.limit)
		if err != nil {
			retErr = err
			break
		}
		if len(recs) == 0 {
			break
		}
		pushed += len(recs)
		items := make([]OutboundItem, 0, len(recs))
		for _, rec := range recs {
			items = append(items, ToOutboundItem(rec))
		}
		if err := p.fn(items); err != nil {
			// 消息已置 DISPATCHED（占租约），租约到期后回收重发
			h.reportError(accountID, err)
			break
		}
		h.mu.Lock()
		more := h.again[accountID]
		if more {
			delete(h.again, accountID)
		}
		h.mu.Unlock()
		if !more {
			break
		}
	}

	h.mu.Lock()
	delete(h.busy, accountID)
	rerun := h.again[accountID]
	if rerun {
		delete(h.again, accountID)
	}
	shouldRerun := rerun && h.pushers[accountID] != nil && !h.stopped
	h.mu.Unlock()
	if shouldRerun {
		go func() {
			if _, err := h.pushNow(ctx, accountID); err != nil {
				h.reportError(accountID, err)
			}
		}()
	}
	return pushed, retErr
}

// waitForOutbound HTTP 长轮询：有消息立刻返回；没有则等到有入队通知或超时（返回空切片）。
// 对应 TS waitForOutbound。
func (h *hub) waitForOutbound(ctx context.Context, accountID string, wait time.Duration, limit int) ([]domain.OutboundRecord, error) {
	if limit <= 0 {
		limit = h.limit
	}
	first, err := h.outbound.Pull(ctx, accountID, limit)
	if err != nil {
		return nil, err
	}
	if len(first) > 0 {
		return first, nil
	}
	if wait < 0 {
		wait = 0
	}
	deadline := time.Now().Add(wait)
	for {
		h.mu.Lock()
		stopped := h.stopped
		h.mu.Unlock()
		if stopped || !time.Now().Before(deadline) {
			break
		}
		remain := time.Until(deadline)
		if remain > 100*time.Millisecond {
			remain = 100 * time.Millisecond
		}
		if err := h.sleepUntilNotify(ctx, accountID, remain); err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		items, err := h.outbound.Pull(ctx, accountID, limit)
		if err != nil {
			return nil, err
		}
		if len(items) > 0 {
			return items, nil
		}
	}
	return []domain.OutboundRecord{}, nil
}

// sleepUntilNotify 等待入队通知、超时或 ctx 结束（对应 TS sleepUntilNotify）。
func (h *hub) sleepUntilNotify(ctx context.Context, accountID string, d time.Duration) error {
	if d < time.Millisecond {
		d = time.Millisecond
	}
	w := &hubWaiter{ch: make(chan struct{}, 1)}
	h.mu.Lock()
	set := h.waiters[accountID]
	if set == nil {
		set = map[*hubWaiter]struct{}{}
		h.waiters[accountID] = set
	}
	set[w] = struct{}{}
	stopped := h.stopped
	h.mu.Unlock()
	if stopped {
		select {
		case w.ch <- struct{}{}:
		default:
		}
	}

	timer := time.NewTimer(d)
	defer timer.Stop()
	var retErr error
	select {
	case <-w.ch:
	case <-timer.C:
	case <-ctx.Done():
		retErr = ctx.Err()
	}

	h.mu.Lock()
	if set := h.waiters[accountID]; set != nil {
		delete(set, w)
		if len(set) == 0 {
			delete(h.waiters, accountID)
		}
	}
	h.mu.Unlock()
	return retErr
}

// wakeWaiters 唤醒某账号全部长轮询等待者。
func (h *hub) wakeWaiters(accountID string) {
	h.mu.Lock()
	set := h.waiters[accountID]
	list := make([]*hubWaiter, 0, len(set))
	for w := range set {
		list = append(list, w)
	}
	delete(h.waiters, accountID)
	h.mu.Unlock()
	for _, w := range list {
		select {
		case w.ch <- struct{}{}:
		default:
		}
	}
}
