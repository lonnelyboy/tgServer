// Package bus Redis 总线（对应 TS src/redis/bus.ts + src/gateway/hub.ts 的 Redis 用法）：
//
//   - 配置变更广播：写配置的实例 PUBLISH settings:changed:{tenant}，其它实例订阅后调用 SettingsService.Invalidate()（点击生效）。
//   - 下行入队唤醒：入队实例 PUBLISH gateway:outbound:{accountId}，持有该账号连接的实例（PSUBSCRIBE gateway:outbound:*）立即推送。
//
// 订阅都用独立的 PubSub 连接，ctx 结束或 Close 后退出；断线后按退避自动重建订阅。
package bus

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	settingsChannelPrefix = "settings:changed:"
	outboundChannelPrefix = "gateway:outbound:"
)

// SettingsChannel 配置变更频道名：settings:changed:{tenant}。
func SettingsChannel(tenantID string) string { return settingsChannelPrefix + tenantID }

// OutboundChannel 下行唤醒频道名：gateway:outbound:{accountId}。
func OutboundChannel(accountID string) string { return outboundChannelPrefix + accountID }

// OutboundPattern 下行唤醒的 PSUBSCRIBE 模式。
const OutboundPattern = outboundChannelPrefix + "*"

// AccountFromOutboundChannel 从频道名解析 accountId；不是下行频道返回 ("", false)。
func AccountFromOutboundChannel(channel string) (string, bool) {
	if !strings.HasPrefix(channel, outboundChannelPrefix) {
		return "", false
	}
	return channel[len(outboundChannelPrefix):], true
}

// Redis 总线实现（实现 service.SettingsBus）。
type Redis struct {
	client *redis.Client

	closeOnce sync.Once
	done      chan struct{}
	wg        sync.WaitGroup

	// 重连退避（测试可调）。
	minBackoff time.Duration
	maxBackoff time.Duration
}

// NewRedis 解析 URL（redis://[:password@]host:port/db）并 PING 一次确认可用。
func NewRedis(ctx context.Context, url string) (*Redis, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	client := redis.NewClient(opt)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, err
	}
	return &Redis{client: client, done: make(chan struct{}), minBackoff: 200 * time.Millisecond, maxBackoff: 5 * time.Second}, nil
}

// Client 暴露底层客户端（其它组件复用连接）。
func (r *Redis) Client() *redis.Client { return r.client }

func nowPayload() string { return strconv.FormatInt(time.Now().UnixMilli(), 10) }

// PublishChanged 广播配置变更（service.SettingsBus）。
func (r *Redis) PublishChanged(ctx context.Context, tenantID string) error {
	return r.client.Publish(ctx, SettingsChannel(tenantID), nowPayload()).Err()
}

// SubscribeSettingsChanged 订阅本租户配置变更；非阻塞（订阅确认后返回），每条消息调用 fn。
func (r *Redis) SubscribeSettingsChanged(ctx context.Context, tenantID string, fn func()) error {
	channel := SettingsChannel(tenantID)
	return r.subscribe(ctx, func(ctx context.Context) *redis.PubSub {
		return r.client.Subscribe(ctx, channel)
	}, func(_ *redis.Message) { fn() })
}

// PublishOutbound 广播「某账号有下行入队」。
func (r *Redis) PublishOutbound(ctx context.Context, accountID string) error {
	return r.client.Publish(ctx, OutboundChannel(accountID), nowPayload()).Err()
}

// SubscribeOutbound PSUBSCRIBE gateway:outbound:*；非阻塞，每条消息以 accountId 调用 fn。
func (r *Redis) SubscribeOutbound(ctx context.Context, fn func(accountID string)) error {
	return r.subscribe(ctx, func(ctx context.Context) *redis.PubSub {
		return r.client.PSubscribe(ctx, OutboundPattern)
	}, func(m *redis.Message) {
		if acc, ok := AccountFromOutboundChannel(m.Channel); ok {
			fn(acc)
		}
	})
}

// Close 关闭客户端并等待订阅协程退出。
func (r *Redis) Close() error {
	var err error
	r.closeOnce.Do(func() {
		close(r.done)
		err = r.client.Close()
		r.wg.Wait()
	})
	return err
}

// subscribe 首次订阅同步确认（失败直接返回错误），之后在后台循环收消息；出错则关闭 PubSub、退避后重建。
func (r *Redis) subscribe(ctx context.Context, open func(context.Context) *redis.PubSub, handle func(*redis.Message)) error {
	select {
	case <-r.done:
		return errors.New("bus: redis 已关闭")
	default:
	}
	ps := open(ctx)
	if _, err := ps.Receive(ctx); err != nil {
		_ = ps.Close()
		return err
	}

	// 当前 PubSub（重连时替换）；ctx 结束或总线关闭时由看守协程关闭它，打断阻塞中的读取
	var mu sync.Mutex
	cur := ps
	setCur := func(p *redis.PubSub) {
		mu.Lock()
		cur = p
		mu.Unlock()
	}
	loopCtx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-r.done:
		case <-loopCtx.Done():
		}
		cancel()
		mu.Lock()
		if cur != nil {
			_ = cur.Close()
		}
		mu.Unlock()
	}()

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer cancel()
		backoff := r.minBackoff
		for {
			for {
				msg, err := ps.ReceiveMessage(loopCtx)
				if err != nil {
					break
				}
				backoff = r.minBackoff
				safeCall(handle, msg)
			}
			_ = ps.Close()
			setCur(nil)
			if loopCtx.Err() != nil {
				return
			}
			// 断线：退避后重建订阅
			for {
				select {
				case <-loopCtx.Done():
					return
				case <-time.After(backoff):
				}
				backoff = min(backoff*2, r.maxBackoff)
				ps = open(loopCtx)
				setCur(ps)
				if _, err := ps.Receive(loopCtx); err == nil {
					break
				}
				_ = ps.Close()
				setCur(nil)
				if loopCtx.Err() != nil {
					return
				}
			}
		}
	}()
	return nil
}

// safeCall 回调 panic 不影响订阅循环（对应 TS 里 try/catch 忽略回调异常）。
func safeCall(handle func(*redis.Message), msg *redis.Message) {
	defer func() { _ = recover() }()
	handle(msg)
}
