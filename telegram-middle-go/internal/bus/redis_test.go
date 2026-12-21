package bus

import (
	"context"
	"os"
	"testing"
	"time"

	"telegram-cs-go/internal/service"
)

// 编译期确认 *Redis 实现 service.SettingsBus。
var _ service.SettingsBus = (*Redis)(nil)

func TestChannelNames(t *testing.T) {
	if got := SettingsChannel("default"); got != "settings:changed:default" {
		t.Fatal(got)
	}
	if got := OutboundChannel("acc1"); got != "gateway:outbound:acc1" {
		t.Fatal(got)
	}
	if OutboundPattern != "gateway:outbound:*" {
		t.Fatal(OutboundPattern)
	}
	if acc, ok := AccountFromOutboundChannel("gateway:outbound:acc:1"); !ok || acc != "acc:1" {
		t.Fatal(acc, ok)
	}
	if _, ok := AccountFromOutboundChannel("settings:changed:default"); ok {
		t.Fatal("非下行频道不应解析")
	}
}

func TestNewRedisBadURL(t *testing.T) {
	if _, err := NewRedis(context.Background(), "not-a-url://x"); err == nil {
		t.Fatal("非法 URL 应报错")
	}
}

// 真实 pub/sub：仅在设置 TEST_REDIS_URL 时运行。
func TestRedisPubSub(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("未设置 TEST_REDIS_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pub, err := NewRedis(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	sub, err := NewRedis(ctx, url)
	if err != nil {
		t.Fatal(err)
	}

	settingsCh := make(chan struct{}, 4)
	outboundCh := make(chan string, 4)
	subCtx, subCancel := context.WithCancel(ctx)
	if err := sub.SubscribeSettingsChanged(subCtx, "t-test", func() { settingsCh <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	if err := sub.SubscribeOutbound(subCtx, func(acc string) { outboundCh <- acc }); err != nil {
		t.Fatal(err)
	}

	if err := pub.PublishChanged(ctx, "other-tenant"); err != nil {
		t.Fatal(err)
	}
	if err := pub.PublishChanged(ctx, "t-test"); err != nil {
		t.Fatal(err)
	}
	if err := pub.PublishOutbound(ctx, "acc-42"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-settingsCh:
	case <-time.After(3 * time.Second):
		t.Fatal("未收到 settings 变更")
	}
	select {
	case acc := <-outboundCh:
		if acc != "acc-42" {
			t.Fatal(acc)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("未收到 outbound 唤醒")
	}
	select {
	case <-settingsCh:
		t.Fatal("不应收到其它租户的变更")
	case <-time.After(200 * time.Millisecond):
	}

	// ctx 结束后订阅协程退出；Close 不应卡住
	subCancel()
	done := make(chan struct{})
	go func() { _ = sub.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close 卡住")
	}
}
