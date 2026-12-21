package gateway

// 对应 TS tests/gatewayWs.test.ts 的全部 12 个集成用例（WS + HTTP 兜底 + 管理端）。
// TS tests/gateway.test.ts 测的是 AI 网关（src/ai/gateway.ts），不属于 internal/gateway。

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"telegram-cs-go/internal/domain"
)

const gwTestEID = "E18236120202612150438s145daaa6f8"

// 1. WS 握手与 token 校验：每账号 token、全局兜底、未 hello 拒绝、listenGroups
func TestWSHandshakeAndTokenAuth(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{
		apiToken:  "global-api-token",
		hasPolicy: true,
		accounts:  map[string]string{"acc1": "tok-acc1-xxxx"},
	})

	// 错误 token → 握手被 401 拒绝
	if code := gwConnectRejected(t, app.port, "wrong-token"); code != 401 {
		t.Fatalf("wrong token status = %d, want 401", code)
	}

	// 每账号 token：未 hello 就发 event → HELLO_REQUIRED
	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	c.send(map[string]any{"type": "event", "id": "x1", "events": []any{map[string]any{"chatId": 1001, "msgId": 1}}})
	errFrame := c.mustNext(func(f map[string]any) bool { return frameType(f) == "error" }, 2*time.Second)
	if frameStr(errFrame, "code") != "HELLO_REQUIRED" || frameStr(errFrame, "id") != "x1" {
		t.Fatalf("unexpected error frame: %v", errFrame)
	}

	// hello → hello_ok
	okFrame := c.hello("")
	if frameType(okFrame) != "hello_ok" {
		t.Fatalf("hello frame = %v", okFrame)
	}
	ok := frameTo[HelloOkFrame](okFrame)
	if ok.AccountID != "acc1" || ok.ProtocolVersion != 1 || ok.MaxMediaBytes != 4*1024*1024 {
		t.Fatalf("unexpected hello_ok: %+v", ok)
	}
	if len(ok.ListenGroups) != 1 || ok.ListenGroups[0] != 1001 {
		t.Fatalf("listenGroups = %v", ok.ListenGroups)
	}
	if ok.ServerTime <= 0 {
		t.Fatalf("serverTime = %d", ok.ServerTime)
	}
	if !app.g.Presence().IsWsConnected("acc1") {
		t.Fatalf("acc1 should be ws connected")
	}

	// ping → pong
	c.send(map[string]any{"type": "ping", "ts": 123})
	pong := c.mustNext(func(f map[string]any) bool { return frameType(f) == "pong" }, 2*time.Second)
	if pong["ts"] != float64(123) {
		t.Fatalf("pong ts = %v", pong["ts"])
	}

	// 带不匹配的 accountId → ACCOUNT_MISMATCH 并断开
	c2 := gwConnect(t, app.port, "tok-acc1-xxxx")
	c2.send(map[string]any{"type": "hello", "accountId": "acc2"})
	err2 := c2.mustNext(func(f map[string]any) bool { return frameType(f) == "error" }, 2*time.Second)
	if frameStr(err2, "code") != "ACCOUNT_MISMATCH" {
		t.Fatalf("err2 = %v", err2)
	}
	gwWaitFor(t, func() bool { return c2.closeInfo() != nil }, 2*time.Second)

	// 全局 API_TOKEN 兜底：hello 必须带 accountId
	g := gwConnect(t, app.port, "global-api-token")
	okG := g.hello("acc1")
	if frameType(okG) != "hello_ok" || frameStr(okG, "accountId") != "acc1" {
		t.Fatalf("global hello = %v", okG)
	}
	// 全局 token 不带 accountId → ACCOUNT_REQUIRED
	g2 := gwConnect(t, app.port, "global-api-token")
	errG := g2.hello("")
	if frameType(errG) != "error" || frameStr(errG, "code") != "ACCOUNT_REQUIRED" {
		t.Fatalf("global hello without accountId = %v", errG)
	}
	gwWaitFor(t, func() bool {
		info := g2.closeInfo()
		return info != nil && info.code == 4400
	}, 2*time.Second)

	// 断开后掉线
	g.close()
	gwWaitFor(t, func() bool { return !app.g.Presence().IsWsConnected("acc1") }, 2*time.Second)
	if got := app.g.Presence().Get("acc1").Status; got != PresenceOffline {
		t.Fatalf("status after close = %s", got)
	}
}

// 2. event 帧 → event_ack(QUICK_REPLIED) + outbound 推送 → ack 落库
func TestWSEventAckAndOutboundAck(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{accounts: map[string]string{"acc1": "tok-acc1-xxxx"}})
	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	if frameType(c.hello("")) != "hello_ok" {
		t.Fatalf("hello failed")
	}
	c.send(map[string]any{
		"type": "event", "id": "e-1",
		"events": []any{map[string]any{
			"chatId": 1001, "msgId": 4242, "msgTsMs": app.h.clock.now().UnixMilli(),
			"sender":  map[string]any{"userId": 777, "username": "seller01", "name": "Ana Silva"},
			"msgType": "text", "text": "费率多少", "replyTo": nil, "topicRootId": 0,
			"keyboard": []any{}, "media": []any{},
		}},
	})
	ackFrame := c.mustNext(func(f map[string]any) bool { return frameType(f) == "event_ack" }, 2*time.Second)
	ack := frameTo[EventAckFrame](ackFrame)
	if ack.ID != "e-1" || len(ack.Results) != 1 {
		t.Fatalf("unexpected ack: %+v", ack)
	}
	r := ack.Results[0]
	if r.ChatID != 1001 || r.MsgID != 4242 || r.Action != "QUICK_REPLIED" || r.ReplyText != "代收3.2% 代付1%" {
		t.Fatalf("unexpected result: %+v", r)
	}

	outFrame := c.mustNext(func(f map[string]any) bool { return frameType(f) == "outbound" }, 2*time.Second)
	out := frameTo[OutboundFrame](outFrame)
	if len(out.Items) != 1 {
		t.Fatalf("outbound items = %d", len(out.Items))
	}
	item := out.Items[0]
	if item.Key != "reply:1001:4242:quick" || item.Kind != "SEND_REPLY" || item.ChatID != 1001 ||
		item.TopicRootID != 0 || item.ReplyToMsgID != 4242 || item.Text != "代收3.2% 代付1%" || item.Attempts != 1 {
		t.Fatalf("unexpected item: %+v", item)
	}

	c.send(map[string]any{"type": "ack", "key": item.Key, "ok": true, "sentMsgId": 61001})
	gwWaitFor(t, func() bool {
		rec, _ := app.h.repo.GetOutbound(context.Background(), item.Key)
		return rec != nil && rec.State == domain.OutboundSent
	}, 2*time.Second)
	rec, _ := app.h.repo.GetOutbound(context.Background(), item.Key)
	if rec == nil || rec.SentMsgID == nil || *rec.SentMsgID != 61001 {
		t.Fatalf("unexpected outbound record: %+v", rec)
	}
}

// 3. 同群 FIFO：前一条未 ack 不下发同群后一条；跨群可并发
func TestWSFIFOAcrossChats(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{accounts: map[string]string{"acc1": "tok-acc1-xxxx"}})
	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	c.hello("")
	ts := app.h.clock.now().UnixMilli()
	c.send(map[string]any{
		"type": "event", "id": "f-1",
		"events": []any{
			map[string]any{"chatId": 1001, "msgId": 5001, "msgTsMs": ts, "sender": map[string]any{"userId": 777}, "msgType": "text", "text": "费率多少"},
			map[string]any{"chatId": 1001, "msgId": 5002, "msgTsMs": ts, "sender": map[string]any{"userId": 777}, "msgType": "text", "text": "代付卡单了"},
			map[string]any{"chatId": 1002, "msgId": 5003, "msgTsMs": ts, "sender": map[string]any{"userId": 778}, "msgType": "text", "text": "费率多少"},
		},
	})
	ack := frameTo[EventAckFrame](c.mustNext(func(f map[string]any) bool { return frameType(f) == "event_ack" }, 2*time.Second))
	if ack.ID != "f-1" {
		t.Fatalf("ack id = %q", ack.ID)
	}
	actions := make([]string, 0, len(ack.Results))
	for _, r := range ack.Results {
		actions = append(actions, r.Action)
	}
	if strings.Join(actions, ",") != "QUICK_REPLIED,QUICK_REPLIED,QUICK_REPLIED" {
		t.Fatalf("actions = %v", actions)
	}

	// 两个群各一条；1001 只有第一条（5001）
	got := gwCollectOutbound(t, c, 2, 2*time.Second)
	var a, b *OutboundItem
	for i := range got {
		switch got[i].ChatID {
		case 1001:
			a = &got[i]
		case 1002:
			b = &got[i]
		}
	}
	if a == nil || b == nil {
		t.Fatalf("expected one item per chat, got %+v", got)
	}
	if a.ReplyToMsgID != 5001 || a.Text != "代收3.2% 代付1%" {
		t.Fatalf("unexpected 1001 item: %+v", *a)
	}
	if b.ReplyToMsgID != 5003 {
		t.Fatalf("unexpected 1002 item: %+v", *b)
	}

	// 再等一会儿确认 1001 的第二条没有被提前下发
	gwSleep(80)
	if drained := gwDrainOutbound(c); len(drained) != 0 {
		t.Fatalf("unexpected extra outbound: %+v", drained)
	}

	// ack 1001 第一条 → 才下发 1001 第二条
	c.send(map[string]any{"type": "ack", "key": a.Key, "ok": true, "sentMsgId": 70001})
	second := gwCollectOutbound(t, c, 1, 2*time.Second)
	if second[0].ChatID != 1001 || second[0].ReplyToMsgID != 5002 || second[0].Text != "催促银行了" {
		t.Fatalf("unexpected second item: %+v", second[0])
	}
}

// 4. 内联图片 base64 → 落媒体缓存 + NEW 任务；非法 base64 → error(BAD_EVENT)
func TestWSInlineMediaAndBadBase64(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{accounts: map[string]string{"acc1": "tok-acc1-xxxx"}})
	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	c.hello("")
	c.send(map[string]any{
		"type": "event", "id": "p-1",
		"events": []any{map[string]any{
			"chatId": 1001, "msgId": 4243, "msgTsMs": app.h.clock.now().UnixMilli(),
			"sender": map[string]any{"userId": 777, "name": "Ana"}, "msgType": "photo", "text": "回单", "replyTo": nil,
			"media": []any{map[string]any{"key": "photo:1001:4243", "width": 1280, "height": 960, "mime": "image/jpeg", "base64": "aGVsbG8="}},
		}},
	})
	ack := frameTo[EventAckFrame](c.mustNext(func(f map[string]any) bool { return frameType(f) == "event_ack" }, 2*time.Second))
	if ack.Results[0].Action != "DEFERRED" || ack.Results[0].TaskID != "1001:4243" {
		t.Fatalf("unexpected result: %+v", ack.Results[0])
	}
	stored, _ := app.media.Get(context.Background(), "photo:1001:4243")
	if stored == nil || stored.Base64 != "aGVsbG8=" || stored.Mime != "image/jpeg" {
		t.Fatalf("unexpected stored media: %+v", stored)
	}
	task, _ := app.h.repo.GetTask(context.Background(), "1001:4243")
	if task == nil || task.State != domain.StateNew {
		t.Fatalf("unexpected task: %+v", task)
	}

	// 重复上报同一 (chatId, msgId) → DUPLICATE
	c.send(map[string]any{
		"type": "event", "id": "p-1b",
		"events": []any{map[string]any{
			"chatId": 1001, "msgId": 4243, "msgTsMs": app.h.clock.now().UnixMilli(),
			"sender": map[string]any{"userId": 777}, "msgType": "photo",
			"media": []any{map[string]any{"key": "photo:1001:4243", "base64": "aGVsbG8="}},
		}},
	})
	dup := frameTo[EventAckFrame](c.mustNext(func(f map[string]any) bool {
		return frameType(f) == "event_ack" && frameStr(f, "id") == "p-1b"
	}, 2*time.Second))
	if dup.Results[0].Action != "DUPLICATE" {
		t.Fatalf("unexpected dup result: %+v", dup.Results[0])
	}

	// 非法 base64 → error 帧（BAD_EVENT，带请求 id）
	c.send(map[string]any{
		"type": "event", "id": "p-2",
		"events": []any{map[string]any{
			"chatId": 1001, "msgId": 4244, "msgType": "photo",
			"media": []any{map[string]any{"key": "photo:1001:4244", "base64": "###not-base64###"}},
		}},
	})
	errFrame := c.mustNext(func(f map[string]any) bool { return frameType(f) == "error" }, 2*time.Second)
	if frameStr(errFrame, "code") != "BAD_EVENT" || frameStr(errFrame, "id") != "p-2" {
		t.Fatalf("unexpected error frame: %v", errFrame)
	}
}

// 5. replyTo 引用匹配：/trx 命令 → 机器人回包引用命令消息 → 裁决回复引用机器人消息
func TestWSReplyToFlow(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{accounts: map[string]string{"acc1": "tok-acc1-xxxx"}})
	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	c.hello("")

	c.send(map[string]any{
		"type": "event", "id": "q-1",
		"events": []any{map[string]any{
			"chatId": 1001, "msgId": 6001, "msgTsMs": app.h.clock.now().UnixMilli(),
			"sender": map[string]any{"userId": 777, "name": "Ana"}, "msgType": "text",
			"text": "流水号 " + gwTestEID,
		}},
	})
	ack1 := frameTo[EventAckFrame](c.mustNext(func(f map[string]any) bool { return frameType(f) == "event_ack" }, 2*time.Second))
	if ack1.Results[0].Action != "QUERY_CMD_QUEUED" {
		t.Fatalf("unexpected result: %+v", ack1.Results[0])
	}
	cmd := gwCollectOutbound(t, c, 1, 2*time.Second)[0]
	if cmd.Kind != "SEND_CMD" || cmd.Text != "/trx "+gwTestEID || cmd.ReplyToMsgID != 6001 {
		t.Fatalf("unexpected cmd: %+v", cmd)
	}

	// 转发端发出命令 → ack 带 sentMsgId → 任务进入 WAITING_BOT_REPLY（记录 cmdMsgId）
	c.send(map[string]any{"type": "ack", "key": cmd.Key, "ok": true, "sentMsgId": 61001})
	gwWaitFor(t, func() bool {
		task, _ := app.h.repo.GetTask(context.Background(), "1001:6001")
		return task != nil && task.State == domain.StateWaitingBotReply
	}, 2*time.Second)

	// 机器人回包：replyTo.msgId = 命令消息 61001
	c.send(map[string]any{
		"type": "event", "id": "b-1",
		"events": []any{map[string]any{
			"chatId": 1001, "msgId": 61002, "msgTsMs": app.h.clock.now().UnixMilli(),
			"sender":  map[string]any{"userId": 999, "username": "QueryBot", "name": "Query", "isBot": true},
			"msgType": "text",
			"text":    "商户单号：408411304269713408\n银行流水号：" + gwTestEID + "\n订单状态：SUCCESS 回调成功",
			"replyTo": map[string]any{"msgId": 61001, "userId": 0, "isBot": false, "text": "/trx " + gwTestEID},
		}},
	})
	ack2Frame := c.mustNext(func(f map[string]any) bool {
		return frameType(f) == "event_ack" && frameStr(f, "id") == "b-1"
	}, 2*time.Second)
	ack2 := frameTo[EventAckFrame](ack2Frame)
	r := ack2.Results[0]
	if r.Action != "BOT_DECIDED" || r.RuleID != "R12a" || r.ReplyText != "408411304269713408" {
		t.Fatalf("unexpected bot result: %+v", r)
	}

	reply := gwCollectOutbound(t, c, 1, 2*time.Second)[0]
	if reply.Kind != "SEND_REPLY" || reply.Text != "408411304269713408" || reply.ReplyToMsgID != 61002 {
		t.Fatalf("unexpected reply: %+v", reply)
	}
}

// 6. 多账号隔离：两条连接各自 token / 各自 outbound 推送，互不串数据
func TestWSMultiAccountIsolation(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{hasPolicy: true, accounts: map[string]string{"acc1": "tok-acc1-xxxx", "acc2": "tok-acc2-yyyy"}})
	p := domain.NewGroupPolicy(2002, "acc2")
	p.Enabled = true
	p.CooldownSec = 0
	if err := app.h.repo.UpsertPolicy(context.Background(), p); err != nil {
		t.Fatalf("upsert policy: %v", err)
	}
	c1 := gwConnect(t, app.port, "tok-acc1-xxxx")
	c2 := gwConnect(t, app.port, "tok-acc2-yyyy")
	if got := frameStr(c1.hello(""), "accountId"); got != "acc1" {
		t.Fatalf("c1 accountId = %q", got)
	}
	if got := frameStr(c2.hello(""), "accountId"); got != "acc2" {
		t.Fatalf("c2 accountId = %q", got)
	}

	ts := app.h.clock.now().UnixMilli()
	// acc2 的连接上带 acc1 的 accountId → ACCOUNT_MISMATCH，不处理
	c2.send(map[string]any{
		"type": "event", "id": "m-0",
		"events": []any{map[string]any{"chatId": 2002, "msgId": 7000, "accountId": "acc1", "msgType": "text", "text": "费率多少"}},
	})
	errFrame := c2.mustNext(func(f map[string]any) bool { return frameType(f) == "error" }, 2*time.Second)
	if frameStr(errFrame, "code") != "ACCOUNT_MISMATCH" {
		t.Fatalf("unexpected error frame: %v", errFrame)
	}

	c1.send(map[string]any{
		"type": "event", "id": "m-1",
		"events": []any{map[string]any{"chatId": 1001, "msgId": 7001, "msgTsMs": ts, "sender": map[string]any{"userId": 777}, "msgType": "text", "text": "费率多少"}},
	})
	a1 := frameTo[EventAckFrame](c1.mustNext(func(f map[string]any) bool {
		return frameType(f) == "event_ack" && frameStr(f, "id") == "m-1"
	}, 2*time.Second))
	if a1.Results[0].Action != "QUICK_REPLIED" {
		t.Fatalf("a1 = %+v", a1.Results[0])
	}
	o1 := gwCollectOutbound(t, c1, 1, 2*time.Second)[0]
	if o1.ChatID != 1001 {
		t.Fatalf("o1 chatId = %d", o1.ChatID)
	}

	c2.send(map[string]any{
		"type": "event", "id": "m-2",
		"events": []any{map[string]any{"chatId": 2002, "msgId": 7002, "msgTsMs": ts, "sender": map[string]any{"userId": 888}, "msgType": "text", "text": "费率多少"}},
	})
	a2 := frameTo[EventAckFrame](c2.mustNext(func(f map[string]any) bool {
		return frameType(f) == "event_ack" && frameStr(f, "id") == "m-2"
	}, 2*time.Second))
	if a2.Results[0].Action != "QUICK_REPLIED" {
		t.Fatalf("a2 = %+v", a2.Results[0])
	}
	o2 := gwCollectOutbound(t, c2, 1, 2*time.Second)[0]
	if o2.ChatID != 2002 || o2.Key != "reply:2002:7002:quick" {
		t.Fatalf("o2 = %+v", o2)
	}

	// acc1 连接上没有收到 acc2 的 outbound
	gwSleep(60)
	if drained := gwDrainOutbound(c1); len(drained) != 0 {
		t.Fatalf("c1 received acc2 outbound: %+v", drained)
	}
	// 2002 群策略属于 acc2：acc1 的 hello_ok.listenGroups 只含自己的群
	c3 := gwConnect(t, app.port, "tok-acc1-xxxx")
	h3 := frameTo[HelloOkFrame](c3.hello(""))
	if len(h3.ListenGroups) != 1 || h3.ListenGroups[0] != 1001 {
		t.Fatalf("c3 listenGroups = %v", h3.ListenGroups)
	}
}

// 7. 断线重连补发：离线期间入队的下行，重连 hello_ok 后立即补发；新连接顶掉旧连接
func TestWSReconnectReplayAndReplace(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{accounts: map[string]string{"acc1": "tok-acc1-xxxx"}})
	c1 := gwConnect(t, app.port, "tok-acc1-xxxx")
	c1.hello("")
	// 新连接顶掉旧连接
	c2 := gwConnect(t, app.port, "tok-acc1-xxxx")
	c2.hello("")
	gwWaitFor(t, func() bool { return c1.closeInfo() != nil }, 2*time.Second)
	if info := c1.closeInfo(); info.code != 4001 {
		t.Fatalf("c1 close code = %d, want 4001", info.code)
	}

	// 断开期间入队
	c2.close()
	gwWaitFor(t, func() bool { return !app.g.Presence().IsWsConnected("acc1") }, 2*time.Second)
	r, err := app.h.intake.Handle(context.Background(), app.h.userEvent(func(ev *domain.InboundEvent) { ev.Text = "费率多少" }))
	if err != nil {
		t.Fatalf("intake.Handle: %v", err)
	}
	if r.Action != "QUICK_REPLIED" {
		t.Fatalf("action = %s", r.Action)
	}
	// 无连接时消息留在 outbox（PENDING）
	rec, _ := app.h.repo.GetOutbound(context.Background(), r.OutboundKey)
	if rec == nil || rec.State != domain.OutboundPending {
		t.Fatalf("unexpected outbound: %+v", rec)
	}

	// 重连 hello → hello_ok 后补发
	c3 := gwConnect(t, app.port, "tok-acc1-xxxx")
	if frameType(c3.hello("")) != "hello_ok" {
		t.Fatalf("c3 hello failed")
	}
	item := gwCollectOutbound(t, c3, 1, 2*time.Second)[0]
	if item.Key != r.OutboundKey || item.Text != "代收3.2% 代付1%" {
		t.Fatalf("unexpected replayed item: %+v", item)
	}
}

// 8. ack：FLOOD_WAIT 退避重试；重复 ack 幂等；未知 key 回 ACK_NOT_FOUND
func TestWSAckRetryIdempotentAndNotFound(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{accounts: map[string]string{"acc1": "tok-acc1-xxxx"}})
	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	c.hello("")
	c.send(map[string]any{
		"type": "event", "id": "a-1",
		"events": []any{map[string]any{"chatId": 1001, "msgId": 8001, "msgTsMs": app.h.clock.now().UnixMilli(), "sender": map[string]any{"userId": 777}, "msgType": "text", "text": "费率多少"}},
	})
	c.mustNext(func(f map[string]any) bool { return frameType(f) == "event_ack" }, 2*time.Second)
	item := gwCollectOutbound(t, c, 1, 2*time.Second)[0]
	if item.Attempts != 1 {
		t.Fatalf("attempts = %d", item.Attempts)
	}

	c.send(map[string]any{"type": "ack", "key": item.Key, "ok": false, "error": "FLOOD_WAIT_5"})
	gwWaitFor(t, func() bool {
		rec, _ := app.h.repo.GetOutbound(context.Background(), item.Key)
		return rec != nil && rec.State == domain.OutboundRetry
	}, 2*time.Second)
	rec, _ := app.h.repo.GetOutbound(context.Background(), item.Key)
	if rec == nil || rec.LastError != "FLOOD_WAIT_5" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	// 让 onAck 里异步触发的 pushNow 先跑完，避免与下面的手动 pushNow 竞争
	gwSleep(30)

	// 退避未到：不会重发
	if n, err := app.g.hub.pushNow(context.Background(), "acc1"); err != nil || n != 0 {
		t.Fatalf("pushNow before backoff = (%d, %v), want (0, nil)", n, err)
	}
	// 到点后重发（attempts=2，同一 key）
	app.h.advance(6000)
	if n, err := app.g.hub.pushNow(context.Background(), "acc1"); err != nil || n != 1 {
		t.Fatalf("pushNow after backoff = (%d, %v), want (1, nil)", n, err)
	}
	retry := gwCollectOutbound(t, c, 1, 2*time.Second)[0]
	if retry.Key != item.Key || retry.Attempts != 2 {
		t.Fatalf("unexpected retry: %+v", retry)
	}

	c.send(map[string]any{"type": "ack", "key": item.Key, "ok": true, "sentMsgId": 70001})
	gwWaitFor(t, func() bool {
		rec, _ := app.h.repo.GetOutbound(context.Background(), item.Key)
		return rec != nil && rec.State == domain.OutboundSent
	}, 2*time.Second)
	// 重复 ack（成功/失败）幂等：不改写 sentMsgId、不回退状态
	c.send(map[string]any{"type": "ack", "key": item.Key, "ok": true, "sentMsgId": 70002})
	c.send(map[string]any{"type": "ack", "key": item.Key, "ok": false, "error": "CHAT_WRITE_FORBIDDEN"})
	gwSleep(60)
	rec, _ = app.h.repo.GetOutbound(context.Background(), item.Key)
	if rec == nil || rec.State != domain.OutboundSent || rec.SentMsgID == nil || *rec.SentMsgID != 70001 {
		t.Fatalf("after duplicate ack: %+v", rec)
	}

	c.send(map[string]any{"type": "ack", "key": "no-such-key", "ok": true, "sentMsgId": 1})
	errFrame := c.mustNext(func(f map[string]any) bool { return frameType(f) == "error" }, 2*time.Second)
	if frameStr(errFrame, "code") != "ACK_NOT_FOUND" {
		t.Fatalf("unexpected error: %v", errFrame)
	}
}

// 9. 租约回收：未 ack 超过租约（30s）→ scheduler 回收 → 重新推送同一 key
func TestWSLeaseReclaim(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{accounts: map[string]string{"acc1": "tok-acc1-xxxx"}})
	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	c.hello("")
	c.send(map[string]any{
		"type": "event", "id": "l-1",
		"events": []any{map[string]any{"chatId": 1001, "msgId": 8101, "msgTsMs": app.h.clock.now().UnixMilli(), "sender": map[string]any{"userId": 777}, "msgType": "text", "text": "费率多少"}},
	})
	c.mustNext(func(f map[string]any) bool { return frameType(f) == "event_ack" }, 2*time.Second)
	first := gwCollectOutbound(t, c, 1, 2*time.Second)[0]
	if first.Attempts != 1 {
		t.Fatalf("attempts = %d", first.Attempts)
	}
	rec, _ := app.h.repo.GetOutbound(context.Background(), first.Key)
	if rec == nil || rec.State != domain.OutboundDispatched {
		t.Fatalf("unexpected record: %+v", rec)
	}

	app.h.advance(31000)
	tick, err := app.h.scheduler.Tick(context.Background())
	if err != nil {
		t.Fatalf("scheduler.Tick: %v", err)
	}
	if tick.RequeuedOutbound != 1 {
		t.Fatalf("requeuedOutbound = %d", tick.RequeuedOutbound)
	}
	rec, _ = app.h.repo.GetOutbound(context.Background(), first.Key)
	if rec == nil || rec.State != domain.OutboundRetry {
		t.Fatalf("state after reclaim = %+v", rec)
	}

	if _, err := app.g.hub.pushNow(context.Background(), "acc1"); err != nil {
		t.Fatalf("pushNow: %v", err)
	}
	again := gwCollectOutbound(t, c, 1, 2*time.Second)[0]
	if again.Key != first.Key || again.Attempts != 2 {
		t.Fatalf("unexpected re-pushed item: %+v", again)
	}
}

// 10. 在线状态与管理端：/v1/admin/gateway/accounts 显示 online / lastEventAt / 未 ack 数；token 可重置
func TestWSAdminAccountsAndTokenReset(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{adminToken: "adm-token", accounts: map[string]string{"acc1": "tok-acc1-xxxx"}})
	H := map[string]string{"x-admin-token": "adm-token"}

	// 重置 token（只存 hash）：旧 token 失效，新 token 可用
	status, _ := app.do("PUT", "/v1/admin/gateway/accounts/acc1/token", H, map[string]any{"token": "new-token-123456"})
	if status != 200 {
		t.Fatalf("PUT token status = %d", status)
	}
	if code := gwConnectRejected(t, app.port, "tok-acc1-xxxx"); code != 401 {
		t.Fatalf("old token status = %d, want 401", code)
	}
	status, _ = app.do("PUT", "/v1/admin/gateway/accounts/acc1/token", H, map[string]any{"token": "short"})
	if status != 400 {
		t.Fatalf("short token status = %d, want 400", status)
	}

	c := gwConnect(t, app.port, "new-token-123456")
	c.hello("")
	c.send(map[string]any{
		"type": "event", "id": "s-1",
		"events": []any{map[string]any{"chatId": 1001, "msgId": 8201, "msgTsMs": app.h.clock.now().UnixMilli(), "sender": map[string]any{"userId": 777}, "msgType": "text", "text": "费率多少"}},
	})
	c.mustNext(func(f map[string]any) bool { return frameType(f) == "event_ack" }, 2*time.Second)
	_ = gwCollectOutbound(t, c, 1, 2*time.Second) // 推送但未 ack

	findAcc := func(body map[string]any) map[string]any {
		accounts, _ := body["accounts"].([]any)
		for _, raw := range accounts {
			m, _ := raw.(map[string]any)
			if m != nil && m["accountId"] == "acc1" {
				return m
			}
		}
		return nil
	}

	status, list := app.do("GET", "/v1/admin/gateway/accounts", H, nil)
	if status != 200 {
		t.Fatalf("GET accounts status = %d", status)
	}
	acc := findAcc(list)
	if acc == nil {
		t.Fatalf("acc1 not in %v", list)
	}
	if acc["online"] != true || acc["connected"] != true || acc["transport"] != "ws" || acc["unackedOutbound"] != float64(1) {
		t.Fatalf("unexpected admin acc: %v", acc)
	}
	if want := domain.FormatISO(app.h.clock.now()); acc["lastEventAt"] != want {
		t.Fatalf("lastEventAt = %v, want %s", acc["lastEventAt"], want)
	}

	c.close()
	gwWaitFor(t, func() bool { return !app.g.Presence().IsWsConnected("acc1") }, 2*time.Second)
	_, list = app.do("GET", "/v1/admin/gateway/accounts", H, nil)
	acc = findAcc(list)
	if acc == nil || acc["online"] != false || acc["connected"] != false {
		t.Fatalf("unexpected admin acc after close: %v", acc)
	}
}

// 11. HTTP 兜底：hello / events / outbound 短轮询 / ack / heartbeat / media / config + token 与 accountId 绑定
func TestHTTPFallbackEndpoints(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{hasPolicy: true, accounts: map[string]string{"acc1": "tok-acc1-xxxx", "acc2": "tok-acc2-yyyy"}})
	auth := map[string]string{"authorization": "Bearer tok-acc1-xxxx"}

	// 未带 token → 401；token 与路径 accountId 不匹配 → 403
	if status, _ := app.do("POST", "/v1/gateway/acc1/hello", nil, map[string]any{}); status != 401 {
		t.Fatalf("no token status = %d", status)
	}
	if status, _ := app.do("POST", "/v1/gateway/acc2/hello", auth, map[string]any{}); status != 403 {
		t.Fatalf("mismatched account status = %d", status)
	}

	status, hb := app.do("POST", "/v1/gateway/acc1/hello", auth, map[string]any{"clientVersion": "http-1.0"})
	if status != 200 {
		t.Fatalf("hello status = %d", status)
	}
	if hb["type"] != "hello_ok" || hb["accountId"] != "acc1" || hb["protocolVersion"] != float64(1) {
		t.Fatalf("unexpected hello: %v", hb)
	}
	if groups, ok := hb["listenGroups"].([]any); !ok || len(groups) != 1 || groups[0] != float64(1001) {
		t.Fatalf("listenGroups = %v", hb["listenGroups"])
	}
	if p := app.g.Presence().Get("acc1"); p.Transport != "http" {
		t.Fatalf("transport = %q", p.Transport)
	}

	ts := app.h.clock.now().UnixMilli()
	status, ev := app.do("POST", "/v1/gateway/acc1/events", auth, map[string]any{
		"events": []any{map[string]any{"chatId": 1001, "msgId": 8301, "msgTsMs": ts, "sender": map[string]any{"userId": 777}, "msgType": "text", "text": "费率多少"}},
	})
	if status != 200 {
		t.Fatalf("events status = %d", status)
	}
	results, _ := ev["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("results = %v", ev)
	}
	r0, _ := results[0].(map[string]any)
	if r0["action"] != "QUICK_REPLIED" || r0["replyText"] != "代收3.2% 代付1%" {
		t.Fatalf("unexpected result: %v", r0)
	}

	// 短轮询 wait=0
	status, poll := app.do("GET", "/v1/gateway/acc1/outbound?wait=0&limit=20", auth, nil)
	if status != 200 {
		t.Fatalf("outbound status = %d", status)
	}
	items := frameTo[struct {
		Items []OutboundItem `json:"items"`
	}](poll).Items
	if len(items) != 1 || items[0].Text != "代收3.2% 代付1%" || items[0].ReplyToMsgID != 8301 {
		t.Fatalf("unexpected items: %+v", items)
	}

	// 再拉一次（未 ack、租约内）→ 空
	_, empty := app.do("GET", "/v1/gateway/acc1/outbound?wait=0", auth, nil)
	if emptyItems, _ := empty["items"].([]any); len(emptyItems) != 0 {
		t.Fatalf("expected empty, got %v", empty)
	}

	// ack（成功）→ SENT；重复 ack 幂等
	ackPath := "/v1/gateway/acc1/outbound/" + url.PathEscape(items[0].Key) + "/ack"
	status, ackRes := app.do("POST", ackPath, auth, map[string]any{"ok": true, "sentMsgId": 71001})
	if status != 200 || ackRes["outcome"] != "SENT" {
		t.Fatalf("ack status=%d body=%v", status, ackRes)
	}
	rec, _ := app.h.repo.GetOutbound(context.Background(), items[0].Key)
	if rec == nil || rec.State != domain.OutboundSent || rec.SentMsgID == nil || *rec.SentMsgID != 71001 {
		t.Fatalf("unexpected record: %+v", rec)
	}
	_, ack2 := app.do("POST", ackPath, auth, map[string]any{"ok": true, "sentMsgId": 71002})
	if ack2["outcome"] != "SENT" {
		t.Fatalf("ack2 = %v", ack2)
	}
	rec, _ = app.h.repo.GetOutbound(context.Background(), items[0].Key)
	if rec.SentMsgID == nil || *rec.SentMsgID != 71001 {
		t.Fatalf("sentMsgId overwritten: %+v", rec)
	}

	// 未知 key → 404；别人的 key → 403
	if status, _ := app.do("POST", "/v1/gateway/acc1/outbound/nope/ack", auth, map[string]any{"ok": true}); status != 404 {
		t.Fatalf("unknown key status = %d", status)
	}
	if status, _ := app.do("POST", "/v1/gateway/acc2/outbound/"+url.PathEscape(items[0].Key)+"/ack",
		map[string]string{"authorization": "Bearer tok-acc2-yyyy"}, map[string]any{"ok": true}); status != 403 {
		t.Fatalf("other account key status = %d", status)
	}

	// heartbeat + config
	_, hbres := app.do("POST", "/v1/gateway/acc1/heartbeat", auth, map[string]any{"queued": 0, "connected": true})
	if hbres["ok"] != true {
		t.Fatalf("heartbeat = %v", hbres)
	}
	_, cfg := app.do("GET", "/v1/gateway/acc1/config", auth, nil)
	cfgGroups, _ := cfg["listenGroups"].([]any)
	if len(cfgGroups) != 1 || cfgGroups[0] != float64(1001) || cfg["protocolVersion"] != float64(1) {
		t.Fatalf("config = %v", cfg)
	}

	// media 两步上传（超大图）
	status, _ = app.do("PUT", "/v1/gateway/acc1/media/photo%3A1001%3A4444", auth, map[string]any{"base64": "aGVsbG8=", "mime": "image/png"})
	if status != 200 {
		t.Fatalf("media put status = %d", status)
	}
	status, got := app.do("GET", "/v1/gateway/acc1/media/photo%3A1001%3A4444", auth, nil)
	if status != 200 || got["base64"] != "aGVsbG8=" || got["mime"] != "image/png" {
		t.Fatalf("media get status=%d body=%v", status, got)
	}
	status, _ = app.do("GET", "/v1/gateway/acc1/media/nope", auth, nil)
	if status != 404 {
		t.Fatalf("media 404 status = %d", status)
	}

	// 坏 body → 400
	if status, _ := app.do("POST", "/v1/gateway/acc1/events", auth, map[string]any{"events": []any{map[string]any{"chatId": "x"}}}); status != 400 {
		t.Fatalf("bad events status = %d", status)
	}

	// 账号在线（HTTP 模式：offlineAfter 内有请求视为在线），超过 60s 无请求 → 离线
	if got := app.g.Presence().Get("acc1").Status; got != PresenceOnline {
		t.Fatalf("http status = %s", got)
	}
	app.h.advance(61000)
	if got := app.g.Presence().Get("acc1").Status; got != PresenceOffline {
		t.Fatalf("http status after 61s = %s", got)
	}
}

// 12. HTTP 长轮询：无消息挂起，入队后立刻返回；WS 在线时 HTTP outbound 返回 409
func TestHTTPLongPollAndWSConflict(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{accounts: map[string]string{"acc1": "tok-acc1-xxxx"}})
	auth := map[string]string{"authorization": "Bearer tok-acc1-xxxx"}

	// 长轮询挂起，50ms 后入队一条 → 立即返回
	started := time.Now()
	pending := app.doAsync("GET", "/v1/gateway/acc1/outbound?wait=5", auth, nil)
	go func() {
		gwSleep(50)
		if _, err := app.h.intake.Handle(context.Background(), app.h.userEvent(func(ev *domain.InboundEvent) { ev.Text = "费率多少" })); err != nil {
			t.Errorf("intake.Handle: %v", err)
		}
	}()
	res := <-pending
	elapsed := time.Since(started)
	if res.status != 200 {
		t.Fatalf("long poll status = %d", res.status)
	}
	longItems := frameTo[struct {
		Items []OutboundItem `json:"items"`
	}](res.body).Items
	if len(longItems) != 1 || longItems[0].Text != "代收3.2% 代付1%" {
		t.Fatalf("long poll items = %+v", longItems)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("long poll returned after %v", elapsed)
	}

	// wait=0 无消息立刻返回空
	_, none := app.do("GET", "/v1/gateway/acc1/outbound?wait=0", auth, nil)
	if noneItems, _ := none["items"].([]any); len(noneItems) != 0 {
		t.Fatalf("expected empty, got %v", none)
	}

	// 长轮询等到超时 → 空数组
	t0 := time.Now()
	_, timeoutRes := app.do("GET", "/v1/gateway/acc1/outbound?wait=0.2", auth, nil)
	if timeoutItems, _ := timeoutRes["items"].([]any); len(timeoutItems) != 0 {
		t.Fatalf("expected empty after timeout, got %v", timeoutRes)
	}
	if d := time.Since(t0); d < 150*time.Millisecond {
		t.Fatalf("long poll timeout returned too early: %v", d)
	}

	// WS 在线时 HTTP outbound → 409（同一账号同一时刻只走一种传输）
	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	c.hello("")
	status, conflict := app.do("GET", "/v1/gateway/acc1/outbound?wait=0", auth, nil)
	if status != 409 || conflict["error"] != "ws_connected" {
		t.Fatalf("conflict status=%d body=%v", status, conflict)
	}
	c.close()
}

// 13. 补充（不在 TS 测试里）：kill switch、账号禁用、坏帧错误码、服务关闭码
func TestWSKillSwitchBannedAndBadFrames(t *testing.T) {
	app := gwStartApp(t, gwStartOpts{accounts: map[string]string{"acc1": "tok-acc1-xxxx", "acc2": "tok-acc2-yyyy"}})
	if err := app.h.repo.UpsertAccount(context.Background(), domain.AccountRow{AccountID: "acc2", Status: domain.AccountBanned}); err != nil {
		t.Fatalf("upsert banned account: %v", err)
	}

	// 账号被禁用 → ACCOUNT_BANNED + 4403
	cb := gwConnect(t, app.port, "tok-acc2-yyyy")
	errFrame := cb.hello("")
	if frameStr(errFrame, "code") != "ACCOUNT_BANNED" {
		t.Fatalf("banned hello = %v", errFrame)
	}
	gwWaitFor(t, func() bool {
		info := cb.closeInfo()
		return info != nil && info.code == 4403
	}, 2*time.Second)

	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	c.hello("")

	// 坏 JSON / 未知帧 / event 缺 events / ack 缺 ok
	c.sendRaw("{not json")
	badJSON := c.mustNext(func(f map[string]any) bool { return frameType(f) == "error" }, 2*time.Second)
	if frameStr(badJSON, "code") != "BAD_JSON" {
		t.Fatalf("bad json frame = %v", badJSON)
	}
	c.send(map[string]any{"type": "wat"})
	badFrame := c.mustNext(func(f map[string]any) bool { return frameType(f) == "error" }, 2*time.Second)
	if frameStr(badFrame, "code") != "BAD_FRAME" || strings.Contains(frameStr(badFrame, "message"), "未知帧类型") == false {
		t.Fatalf("bad frame = %v", badFrame)
	}
	c.send(map[string]any{"type": "event", "id": "ev-nf"})
	missingEvents := c.mustNext(func(f map[string]any) bool { return frameType(f) == "error" }, 2*time.Second)
	if frameStr(missingEvents, "code") != "BAD_FRAME" || frameStr(missingEvents, "id") != "ev-nf" {
		t.Fatalf("missing events = %v", missingEvents)
	}
	c.send(map[string]any{"type": "ack", "key": "k1"})
	missingOK := c.mustNext(func(f map[string]any) bool { return frameType(f) == "error" }, 2*time.Second)
	if frameStr(missingOK, "code") != "BAD_FRAME" || frameStr(missingOK, "id") != "k1" {
		t.Fatalf("missing ok = %v", missingOK)
	}

	// heartbeat 帧正常处理，pong 带默认服务器时间
	c.send(map[string]any{"type": "heartbeat", "queued": 2, "clientVersion": "v3"})
	gwWaitFor(t, func() bool { return app.g.Presence().Get("acc1").Queued == 2 }, 2*time.Second)
	c.send(map[string]any{"type": "ping"})
	pong := c.mustNext(func(f map[string]any) bool { return frameType(f) == "pong" }, 2*time.Second)
	if pong["ts"] != float64(app.h.clock.now().UnixMilli()) {
		t.Fatalf("pong ts = %v", pong["ts"])
	}

	// kill switch 开启 → IGNORED / kill_switch（WS 与 HTTP 一致）
	app.ks.Set(true)
	c.send(map[string]any{
		"type": "event", "id": "ks-1",
		"events": []any{map[string]any{"chatId": 1001, "msgId": 9001, "msgType": "text", "text": "费率多少"}},
	})
	ksAck := frameTo[EventAckFrame](c.mustNext(func(f map[string]any) bool { return frameType(f) == "event_ack" }, 2*time.Second))
	if ksAck.Results[0].Action != "IGNORED" || ksAck.Results[0].Reason != "kill_switch" {
		t.Fatalf("kill switch result = %+v", ksAck.Results[0])
	}

	// 服务关闭 → 1001 server_shutdown
	app.g.Close()
	gwWaitFor(t, func() bool { return c.closeInfo() != nil }, 2*time.Second)
	if info := c.closeInfo(); info.code != 1001 || info.reason != "server_shutdown" {
		t.Fatalf("close info = %+v", info)
	}
}

// 14. 补充：OutboundBus 接入（订阅失败向 Start 传播错误；入队通知会 publish）
func TestGatewayOutboundBus(t *testing.T) {
	bus := &gwTestBus{}
	app := gwStartApp(t, gwStartOpts{
		accounts: map[string]string{"acc1": "tok-acc1-xxxx"},
		bus:      bus,
	})
	// 入队即 publish 到总线频道（accountId）
	if _, err := app.h.intake.Handle(context.Background(), app.h.userEvent(func(ev *domain.InboundEvent) { ev.Text = "费率多少" })); err != nil {
		t.Fatalf("intake.Handle: %v", err)
	}
	gwWaitFor(t, func() bool {
		ids := bus.publishedIDs()
		return len(ids) > 0 && ids[len(ids)-1] == "acc1"
	}, 2*time.Second)

	// 订阅失败 → Gateway.Start 返回 error
	busErr := errors.New("redis down")
	bus2 := &gwTestBus{subErr: busErr}
	g2, err := New(Options{
		Repo:         app.h.repo,
		Intake:       app.h.intake,
		Outbound:     app.h.outbound,
		Media:        app.media,
		Now:          app.h.clock.now,
		PollInterval: -1,
		Bus:          bus2,
		Logger:       gwDiscardLogger(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := g2.Start(context.Background()); !errors.Is(err, busErr) {
		t.Fatalf("Start error = %v, want %v", err, busErr)
	}
	g2.Close()
}

// 15. 补充：已连接时总线订阅回调触发推送（跨实例通知等价路径）
func TestGatewayBusCallbackPushes(t *testing.T) {
	bus := &gwTestBus{}
	app := gwStartApp(t, gwStartOpts{
		accounts: map[string]string{"acc1": "tok-acc1-xxxx"},
		bus:      bus,
	})
	c := gwConnect(t, app.port, "tok-acc1-xxxx")
	c.hello("")
	// 入队一条（进程内回调推送）；再模拟「其它实例 publish」触发总线回调（无待发消息时不应报错/推送）
	if _, err := app.h.intake.Handle(context.Background(), app.h.userEvent(func(ev *domain.InboundEvent) { ev.Text = "费率多少" })); err != nil {
		t.Fatalf("intake.Handle: %v", err)
	}
	got := gwCollectOutbound(t, c, 1, 2*time.Second)
	if got[0].Text != "代收3.2% 代付1%" {
		t.Fatalf("unexpected item: %+v", got[0])
	}
	// 手动触发总线回调
	bus.emit("acc1")
	gwSleep(50)
	if extra := gwDrainOutbound(c); len(extra) != 0 {
		t.Fatalf("unexpected extra outbound: %+v", extra)
	}
}
