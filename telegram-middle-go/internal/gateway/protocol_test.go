package gateway

import (
	"strings"
	"testing"

	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/service"
)

func TestParseClientFrameErrors(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		ok      bool
		code    string
		message string
		id      string
	}{
		{"非法 JSON", "{not json", false, ErrCodeBadJSON, "帧不是合法 JSON", ""},
		{"空串", "", false, ErrCodeBadJSON, "帧不是合法 JSON", ""},
		{"非对象", "[1,2]", false, ErrCodeBadFrame, "帧必须是 JSON 对象", ""},
		{"null", "null", false, ErrCodeBadFrame, "帧必须是 JSON 对象", ""},
		{"缺少 type", `{}`, false, ErrCodeBadFrame, "缺少 type", ""},
		{"type 非字符串", `{"type":123}`, false, ErrCodeBadFrame, "缺少 type", ""},
		{"未知类型", `{"type":"wat"}`, false, ErrCodeBadFrame, "未知帧类型: wat", ""},
		{"event 缺 id", `{"type":"event","events":[{"chatId":1,"msgId":1}]}`, false, ErrCodeBadFrame, "event 帧缺少 id", ""},
		{"event 缺 events", `{"type":"event","id":"x"}`, false, ErrCodeBadFrame, "event 帧缺少 events", "x"},
		{"event 空 events", `{"type":"event","id":"x","events":[]}`, false, ErrCodeBadFrame, "event 帧缺少 events", "x"},
		{"event 字段非法", `{"type":"event","id":"x","events":[{"chatId":1}]}`, false, ErrCodeBadEvent, "event 缺少 msgId", "x"},
		{"ack 缺 key", `{"type":"ack","ok":true}`, false, ErrCodeBadFrame, "ack 帧缺少 key", ""},
		{"ack 缺 ok", `{"type":"ack","key":"k1"}`, false, ErrCodeBadFrame, "ack 帧缺少 ok", "k1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := ParseClientFrame(tc.raw)
			if r.OK != tc.ok {
				t.Fatalf("OK = %v, want %v", r.OK, tc.ok)
			}
			if r.Code != tc.code || r.Message != tc.message || r.ID != tc.id {
				t.Fatalf("got (%q,%q,%q), want (%q,%q,%q)", r.Code, r.Message, r.ID, tc.code, tc.message, tc.id)
			}
		})
	}
}

func TestParseClientFrameValues(t *testing.T) {
	// hello：过滤非数字 groups、空 accountId 视为缺省
	r := ParseClientFrame(`{"type":"hello","clientVersion":"1.0","groups":[1001,"x",1002.0],"accountId":""}`)
	if !r.OK {
		t.Fatalf("hello parse failed: %s", r.Code)
	}
	h, ok := r.Frame.(*HelloFrame)
	if !ok {
		t.Fatalf("frame type %T", r.Frame)
	}
	if h.ClientVersion != "1.0" || len(h.Groups) != 2 || h.Groups[0] != 1001 || h.Groups[1] != 1002 || h.AccountID != "" {
		t.Fatalf("unexpected hello: %+v", h)
	}
	r = ParseClientFrame(`{"type":"hello","groups":[1001],"watchedGroups":[{"id":1001,"title":"无锡老司机"},{"id":1002,"title":"test"}]}`)
	if !r.OK {
		t.Fatalf("watched hello parse failed: %s", r.Code)
	}
	h = r.Frame.(*HelloFrame)
	if len(h.Groups) != 2 || h.GroupTitles[1001] != "无锡老司机" || h.GroupTitles[1002] != "test" {
		t.Fatalf("watched hello = %+v titles=%v", h, h.GroupTitles)
	}
	if h.FrameType() != "hello" {
		t.Fatalf("FrameType = %q", h.FrameType())
	}

	// hello 带 accountId
	r = ParseClientFrame(`{"type":"hello","accountId":"acc1"}`)
	h = r.Frame.(*HelloFrame)
	if h.AccountID != "acc1" || h.Groups != nil {
		t.Fatalf("unexpected hello: %+v", h)
	}

	// event：数字 id 转字符串
	r = ParseClientFrame(`{"type":"event","id":42,"events":[{"chatId":1001,"msgId":5}]}`)
	if !r.OK {
		t.Fatalf("event parse failed: %s", r.Code)
	}
	ev := r.Frame.(*EventFrame)
	if ev.ID != "42" || len(ev.Events) != 1 || ev.Events[0].ChatID != 1001 || ev.Events[0].MsgID != 5 {
		t.Fatalf("unexpected event: %+v", ev)
	}

	// ack：sentMsgId 缺省为 nil（JSON null），error 可选
	r = ParseClientFrame(`{"type":"ack","key":"k1","ok":false,"error":"FLOOD_WAIT_5"}`)
	if !r.OK {
		t.Fatalf("ack parse failed: %s", r.Code)
	}
	ack := r.Frame.(*AckFrame)
	if ack.Key != "k1" || ack.OK || ack.SentMsgID != nil || ack.Error != "FLOOD_WAIT_5" {
		t.Fatalf("unexpected ack: %+v", ack)
	}
	r = ParseClientFrame(`{"type":"ack","key":"k1","ok":true,"sentMsgId":61001}`)
	ack = r.Frame.(*AckFrame)
	if ack.SentMsgID == nil || *ack.SentMsgID != 61001 || ack.Error != "" {
		t.Fatalf("unexpected ack: %+v", ack)
	}

	// heartbeat
	r = ParseClientFrame(`{"type":"heartbeat","queued":3,"connected":true,"clientVersion":"v9"}`)
	hb := r.Frame.(*HeartbeatFrame)
	if hb.Queued == nil || *hb.Queued != 3 || hb.Connected == nil || !*hb.Connected || hb.ClientVersion == nil || *hb.ClientVersion != "v9" {
		t.Fatalf("unexpected heartbeat: %+v", hb)
	}

	// ping：无 ts / 有 ts
	r = ParseClientFrame(`{"type":"ping"}`)
	ping := r.Frame.(*PingFrame)
	if ping.TS != nil {
		t.Fatalf("ping ts should be nil")
	}
	r = ParseClientFrame(`{"type":"ping","ts":123}`)
	ping = r.Frame.(*PingFrame)
	if ping.TS == nil || *ping.TS != 123 {
		t.Fatalf("ping ts = %v", ping.TS)
	}
}

func TestValidateGatewayEvent(t *testing.T) {
	errCases := []struct {
		raw any
		msg string
	}{
		{"x", "event 必须是对象"},
		{map[string]any{"msgId": 1}, "event 缺少 chatId"},
		{map[string]any{"chatId": 1}, "event 缺少 msgId"},
		{map[string]any{"chatId": 1, "msgId": 0}, "event 缺少 msgId"},
		{map[string]any{"chatId": 1, "msgId": 1, "accountId": 5}, "event.accountId 必须是字符串"},
		{map[string]any{"chatId": 1, "msgId": 1, "msgType": 5}, "event.msgType 必须是字符串"},
		{map[string]any{"chatId": 1, "msgId": 1, "text": 5}, "event.text 必须是字符串"},
		{map[string]any{"chatId": 1, "msgId": 1, "topicRootId": "x"}, "event.topicRootId 必须是数字"},
		{map[string]any{"chatId": 1, "msgId": 1, "msgTsMs": "x"}, "event.msgTsMs 必须是数字"},
		{map[string]any{"chatId": 1, "msgId": 1, "sender": "x"}, "event.sender 必须是对象"},
		{map[string]any{"chatId": 1, "msgId": 1, "sender": map[string]any{"userId": "x"}}, "event.sender.userId 必须是数字"},
		{map[string]any{"chatId": 1, "msgId": 1, "replyTo": "x"}, "event.replyTo 必须是对象或 null"},
		{map[string]any{"chatId": 1, "msgId": 1, "replyTo": map[string]any{"msgId": 0}}, "event.replyTo.msgId 缺失"},
		{map[string]any{"chatId": 1, "msgId": 1, "keyboard": "x"}, "event.keyboard 必须是数组"},
		{map[string]any{"chatId": 1, "msgId": 1, "media": "x"}, "event.media 必须是数组"},
		{map[string]any{"chatId": 1, "msgId": 1, "media": []any{"x"}}, "event.media[] 必须是对象"},
		{map[string]any{"chatId": 1, "msgId": 1, "media": []any{map[string]any{}}}, "event.media[].key 缺失"},
		{map[string]any{"chatId": 1, "msgId": 1, "media": []any{map[string]any{"key": "k", "base64": 5}}}, "event.media[].base64 必须是字符串"},
		{map[string]any{"chatId": 1, "msgId": 1, "media": []any{map[string]any{"key": "k", "base64": ""}}}, "event.media[].base64 非法"},
		{map[string]any{"chatId": 1, "msgId": 1, "media": []any{map[string]any{"key": "k", "base64": "###"}}}, "event.media[].base64 非法"},
		{map[string]any{"chatId": 1, "msgId": 1, "media": []any{map[string]any{"key": "k", "base64": strings.Repeat("A", MaxMediaBase64Len+1)}}}, "event.media[].base64 超过上限（6000000 字符）"},
	}
	for _, tc := range errCases {
		_, msg := ValidateGatewayEvent(tc.raw)
		if msg != tc.msg {
			t.Errorf("ValidateGatewayEvent(%v) = %q, want %q", tc.raw, msg, tc.msg)
		}
	}

	raw := map[string]any{
		"chatId": 1001.0, "msgId": 4242.0, "msgTsMs": 1700000000000.0,
		"sender":    map[string]any{"userId": 777.0, "username": "seller", "name": "Ana", "isBot": false, "isSelf": false},
		"msgType":   "text",
		"text":      "费率多少",
		"replyTo":   map[string]any{"msgId": 10.0, "userId": 5.0, "isBot": true, "text": "hi"},
		"keyboard":  []any{"a", 1.0, "b"},
		"media":     []any{map[string]any{"key": "m1", "width": 1280.0, "height": 960.0, "mime": "image/jpeg", "base64": "aGVsbG8="}, map[string]any{"key": "m2", "mime": ""}},
		"accountId": "acc1",
		"chatTitle": " 无锡老司机 ",
	}
	ge, msg := ValidateGatewayEvent(raw)
	if msg != "" {
		t.Fatalf("unexpected error: %s", msg)
	}
	if ge.ChatID != 1001 || ge.MsgID != 4242 || ge.MsgTsMs != 1700000000000 || ge.Text != "费率多少" || ge.AccountID != "acc1" || ge.ChatTitle != "无锡老司机" {
		t.Fatalf("unexpected event: %+v", ge)
	}
	if ge.Sender == nil || ge.Sender.UserID != 777 || ge.Sender.Username != "seller" || ge.Sender.Name != "Ana" || ge.Sender.IsBot || ge.Sender.IsSelf {
		t.Fatalf("unexpected sender: %+v", ge.Sender)
	}
	if ge.ReplyTo == nil || ge.ReplyTo.MsgID != 10 || ge.ReplyTo.UserID == nil || *ge.ReplyTo.UserID != 5 || ge.ReplyTo.IsBot == nil || !*ge.ReplyTo.IsBot || ge.ReplyTo.Text == nil || *ge.ReplyTo.Text != "hi" {
		t.Fatalf("unexpected replyTo: %+v", ge.ReplyTo)
	}
	if len(ge.Keyboard) != 2 || ge.Keyboard[0] != "a" || ge.Keyboard[1] != "b" {
		t.Fatalf("unexpected keyboard: %v", ge.Keyboard)
	}
	typed, msg := ValidateGatewayEvent(map[string]any{
		"chatId": 1.0, "msgId": 2.0,
		"keyboard": []any{map[string]any{"text": "打开", "type": "url"}, map[string]any{"text": "确认", "type": "callback"}},
	})
	if msg != "" {
		t.Fatalf("typed keyboard: %s", msg)
	}
	if len(typed.KeyboardButtons) != 2 || typed.KeyboardButtons[0].Type != "url" || typed.KeyboardButtons[1].Text != "确认" {
		t.Fatalf("typed buttons: %+v", typed.KeyboardButtons)
	}
	if len(ge.Media) != 2 || ge.Media[0].Base64 != "aGVsbG8=" || ge.Media[0].Width != 1280 || ge.Media[0].Mime != "image/jpeg" {
		t.Fatalf("unexpected media: %+v", ge.Media)
	}
	if ge.Media[1].Mime != "" || ge.Media[1].Base64 != "" {
		t.Fatalf("unexpected media[1]: %+v", ge.Media[1])
	}
}

func TestNormalizeMsgType(t *testing.T) {
	if got := NormalizeMsgType(nil); got != domain.MsgText {
		t.Fatalf("nil → %q", got)
	}
	v := "photo"
	if got := NormalizeMsgType(&v); got != domain.MsgPhoto {
		t.Fatalf("photo → %q", got)
	}
	v = "sticker"
	if got := NormalizeMsgType(&v); got != domain.MsgOther {
		t.Fatalf("sticker → %q", got)
	}
	v = ""
	if got := NormalizeMsgType(&v); got != domain.MsgOther {
		t.Fatalf("empty → %q", got)
	}
}

func TestToInboundEvent(t *testing.T) {
	ge := GatewayEvent{
		ChatID: 1001, ChatTitle: "无锡老司机", MsgID: 4242, TopicRootID: 9, MsgTsMs: 0,
		Sender:   &GatewaySender{UserID: 777, Username: "u", Name: "n"},
		ReplyTo:  &GatewayReplyTo{MsgID: 61001},
		Media:    []GatewayMedia{{Key: "photo:1", Width: 1280, Height: 960}},
		Keyboard: []string{"k"},
		Text:     "hi",
	}
	// msgType nil → text；msgTsMs 0 → now；sender 普通用户
	ev := ToInboundEvent("acc1", "default", ge, 123456)
	if ev.EventID != "acc1:1001:4242" || ev.TenantID != "default" || ev.AccountID != "acc1" || ev.GroupID != "1001" || ev.ChatTitle != "无锡老司机" {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if ev.MsgType != domain.MsgText || ev.SenderKind != domain.SenderUser || ev.FromBot || ev.IsOut || ev.MsgTsMs != 123456 {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if ev.ReplyToMsgID != 61001 || len(ev.Media) != 1 || ev.Media[0].MediaKey != "photo:1" || ev.Media[0].Width != 1280 || ev.Media[0].Height != 960 {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if len(ev.Keyboard) != 1 || ev.Keyboard[0] != "k" {
		t.Fatalf("unexpected keyboard: %v", ev.Keyboard)
	}

	// 空 media/keyboard → 非 nil 空切片
	ev = ToInboundEvent("acc1", "default", GatewayEvent{ChatID: 1, MsgID: 2, MsgTsMs: 999, Sender: &GatewaySender{IsBot: true}, MsgType: strPtr("photo")}, 123)
	if ev.SenderKind != domain.SenderBot || !ev.FromBot || ev.MsgType != domain.MsgPhoto || ev.MsgTsMs != 999 {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if ev.Media == nil || len(ev.Media) != 0 || ev.Keyboard == nil || len(ev.Keyboard) != 0 || ev.ReplyToMsgID != 0 || ev.UserID != 0 {
		t.Fatalf("unexpected empty fields: %+v", ev)
	}

	// isSelf → self_out
	ev = ToInboundEvent("acc1", "default", GatewayEvent{ChatID: 1, MsgID: 2, Sender: &GatewaySender{IsSelf: true}}, 5)
	if ev.SenderKind != domain.SenderSelfOut || !ev.IsOut || ev.FromBot {
		t.Fatalf("unexpected event: %+v", ev)
	}
	// 无 sender：默认 user / userId 0
	ev = ToInboundEvent("acc1", "default", GatewayEvent{ChatID: 1, MsgID: 2}, 5)
	if ev.SenderKind != domain.SenderUser || ev.UserID != 0 || ev.Text != "" {
		t.Fatalf("unexpected event: %+v", ev)
	}
}

func TestToOutboundItem(t *testing.T) {
	rec := domain.OutboundRecord{
		IdempotencyKey: "reply:1001:4242:quick",
		ChatID:         1001,
		TopicRootID:    0,
		ReplyToMsgID:   4242,
		ActionType:     domain.OutboundSendReply,
		Payload:        map[string]any{"text": "代收3.2% 代付1%"},
		Attempts:       1,
	}
	item := ToOutboundItem(rec)
	if item.Key != "reply:1001:4242:quick" || item.Kind != "SEND_REPLY" || item.ChatID != 1001 || item.ReplyToMsgID != 4242 || item.Text != "代收3.2% 代付1%" || item.Attempts != 1 {
		t.Fatalf("unexpected item: %+v", item)
	}

	// SEND_CMD：优先 command，缺省回退 text；payload.replyToMsgId 覆盖
	rec = domain.OutboundRecord{
		IdempotencyKey: "cmd:1001:6001:1",
		ChatID:         1001,
		TopicRootID:    55,
		ReplyToMsgID:   6001,
		ActionType:     domain.OutboundSendCmd,
		Payload:        map[string]any{"command": "/trx E1", "text": "ignored", "replyToMsgId": float64(6002)},
		Attempts:       2,
	}
	item = ToOutboundItem(rec)
	if item.Kind != "SEND_CMD" || item.Text != "/trx E1" || item.ReplyToMsgID != 6002 || item.TopicRootID != 55 || item.Attempts != 2 {
		t.Fatalf("unexpected item: %+v", item)
	}

	// command 缺失回退 text；非字符串 → ""；replyToMsgId <=0 → 0
	rec = domain.OutboundRecord{
		IdempotencyKey: "cmd:1",
		ReplyToMsgID:   -1,
		ActionType:     domain.OutboundSendCmd,
		Payload:        map[string]any{"text": "fallback", "replyToMsgId": float64(0)},
	}
	item = ToOutboundItem(rec)
	if item.Text != "fallback" || item.ReplyToMsgID != 0 {
		t.Fatalf("unexpected item: %+v", item)
	}
	rec.Payload = map[string]any{"text": 123}
	if OutboundItemText(rec) != "" {
		t.Fatalf("non-string text should be empty")
	}
}

func TestToEventResultAndHelloOk(t *testing.T) {
	ge := GatewayEvent{ChatID: 1001, MsgID: 4242}
	r := service.IntakeResult{
		Action:    service.IntakeQuickReplied,
		Intent:    "RATE_QUERY",
		ReplyKey:  "rate",
		ReplyText: "代收3.2% 代付1%",
		TaskID:    "t1",
	}
	out := ToEventResult(ge, r)
	if out.ChatID != 1001 || out.MsgID != 4242 || out.Action != "QUICK_REPLIED" || out.Intent != "RATE_QUERY" || out.ReplyText != "代收3.2% 代付1%" || out.TaskID != "t1" {
		t.Fatalf("unexpected result: %+v", out)
	}
	if out.Reason != "" || out.RuleID != "" || out.OutboundKey != "" || out.NextState != "" || out.DecisionAction != "" {
		t.Fatalf("unexpected optional fields: %+v", out)
	}

	ok := NewHelloOkFrame("acc1", []int64{1001}, 123)
	if ok.Type != "hello_ok" || ok.AccountID != "acc1" || ok.ServerTime != 123 || ok.MaxMediaBytes != MaxMediaBytes || ok.ProtocolVersion != ProtocolVersion || len(ok.ListenGroups) != 1 {
		t.Fatalf("unexpected hello_ok: %+v", ok)
	}
	ok = NewHelloOkFrame("acc1", nil, 1)
	if ok.ListenGroups == nil {
		t.Fatalf("listenGroups should be non-nil")
	}
}

func TestSliceChars(t *testing.T) {
	if sliceChars("abcdef", 3) != "abc" {
		t.Fatalf("sliceChars ascii")
	}
	if sliceChars("abc", 10) != "abc" {
		t.Fatalf("sliceChars short")
	}
	if sliceChars("中文测试", 2) != "中文" {
		t.Fatalf("sliceChars utf8: %q", sliceChars("中文测试", 2))
	}
	if sliceChars("abc", 0) != "" {
		t.Fatalf("sliceChars zero")
	}
}
