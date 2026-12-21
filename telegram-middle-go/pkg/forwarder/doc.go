// Package forwarder 是「真人账号转发端」连接中间服务器的参考客户端（TS 版 src/gateway/forwarderClient.ts 的 Go 移植）。
//
// 本包只负责与中间服务器的 WebSocket 网关（/v1/gateway/ws）通信：上报群消息、接收下行、回执、心跳、断线重连。
// 本包和中间服务器都绝不登录 Telegram、也不使用 Bot API。与 Telegram 打交道的部分由使用方实现 Transport 接口，
// 通常是包装你们已有的真人账号客户端。
//
// # 实现 Transport
//
//	type myTransport struct{ /* 你们自己的真人账号客户端 */ }
//
//	// Start：开始监听群消息，每收到一条就调用 onMessage（同步上报，错误只记日志）。应尽快返回，监听在后台进行。
//	func (t *myTransport) Start(ctx context.Context, onMessage forwarder.MessageHandler) error {
//		go func() {
//			for upd := range t.updates() {
//				onMessage(context.Background(), forwarder.Message{
//					ChatID: upd.ChatID, MsgID: upd.MsgID, UserID: upd.FromID,
//					FromBot: upd.FromBot, IsOut: upd.Out,
//					MsgType: forwarder.MsgText, Text: upd.Text,
//					ReplyToMsgID: upd.ReplyTo, MsgTsMs: upd.Date.UnixMilli(),
//				})
//			}
//		}()
//		return nil
//	}
//
//	// SendMessage：以真人账号发送；opts.ReplyTo > 0 时必须引用该消息发送；返回发出消息的 msgId。
//	func (t *myTransport) SendMessage(ctx context.Context, chatID int64, text string, opts forwarder.SendOptions) (int64, error) { ... }
//
//	// Stop：停止监听、释放资源。
//	func (t *myTransport) Stop(ctx context.Context) error { ... }
//
// 可选：Transport 再实现 MediaDownloader（DownloadMedia 返回图片 base64），图片会随事件内联转发；
// 超过 MaxMediaBase64Len 的大图自动改走 HTTP PUT /v1/gateway/:accountId/media/:key 两步上传。
// 不实现则图片任务在服务端会转人工（media_missing）。
//
// # 启动
//
//	c, err := forwarder.New(forwarder.Options{
//		AccountID:  "acc1",
//		APIBaseURL: "http://127.0.0.1:8080", // https 自动换 wss
//		APIToken:   os.Getenv("FORWARDER_TOKEN"),
//		Transport:  &myTransport{},
//		Groups:     []int64{-1001234567890}, // 仅随 hello 上报，服务端以 tg_groups 为准
//		Log:        func(s string) { log.Println(s) },
//	})
//	if err != nil { ... }
//	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
//	defer stop()
//	err = c.Run(ctx) // 阻塞到 ctx 结束后自动 Stop；也可以分别调用 Start / Stop
//
// # 行为说明
//
//   - 握手：连接时带 Authorization: Bearer <token>，连上即发 hello，收到 hello_ok 视为就绪（IsReady）。
//     Start 最多等 HelloTimeout（默认 5s），超时不报错，后台继续重连。
//   - 上报：每条消息一个 event 帧（id 形如 c-000001）。EventAckTimeout（默认 10s）内未收到 event_ack 则重发同一 id；
//     断线期间暂存，重连 hello_ok 后按顺序重发（服务端按 accountId:chatId:msgId 去重）。
//   - 下行：outbound 帧里的每一项按群串行（FIFO）发送，结果以 ack 帧回执（ok + sentMsgId 或 ok=false + error）；
//     按 key 去重（保留最近 SentKeyCacheSize 条，默认 1000），重复下发不重复发送，直接重发上次 ack；
//     断线期间产生的 ack 暂存，重连 hello_ok 后补发。
//   - 重连：退避从 ReconnectMin（默认 200ms）起每次翻倍，ReconnectMax（默认 5s）封顶；连上后复位。
//   - 心跳：就绪后每 HeartbeatInterval（默认 15s）发一次 heartbeat 帧。
//   - 关闭：Stop 以 1000/client_stop 关闭连接、停止重连与心跳、丢弃未确认事件，最后调用 Transport.Stop。
//
// 可运行示例见 cmd/forwarder-demo（用读 stdin 的假 Transport 演示，不含任何 Telegram 登录代码）。
package forwarder
