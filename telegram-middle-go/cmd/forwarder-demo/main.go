// forwarder-demo：转发端参考客户端演示程序。
//
// 使用一个打印日志的假 Transport：从 stdin 逐行读取文本当作群消息上报，收到下行就打印出来。
// 本程序不包含、也不需要任何登录 Telegram 的代码。
//
// 用法：
//
//	forwarder-demo -url http://127.0.0.1:8080 -account acc1 -token <账号token> [-chat 1001] [-user 777]
//
// 参数也可用环境变量：FORWARDER_URL / FORWARDER_ACCOUNT / FORWARDER_TOKEN / FORWARDER_CHAT。
// 输入行格式：`文本` 发到默认群；`@<chatId> 文本` 发到指定群；`^<msgId> 文本` 引用某条消息。
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"telegram-cs-go/pkg/forwarder"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// stdinTransport 假 Transport：stdin 一行 = 一条群消息；发送只打印。
type stdinTransport struct {
	defaultChat int64
	userID      int64

	mu      sync.Mutex
	nextMsg int64 // 本地生成的 msgId（以启动时间为种子，避免与之前的运行重复被服务端去重）
}

func (t *stdinTransport) newMsgID() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextMsg++
	return t.nextMsg
}

func (t *stdinTransport) Start(_ context.Context, onMessage forwarder.MessageHandler) error {
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			m := forwarder.Message{ChatID: t.defaultChat, UserID: t.userID, MsgType: forwarder.MsgText}
			// 解析可选前缀：@chatId、^replyToMsgId
			for {
				if rest, ok := strings.CutPrefix(line, "@"); ok {
					head, tail, _ := strings.Cut(rest, " ")
					if id, err := strconv.ParseInt(head, 10, 64); err == nil {
						m.ChatID, line = id, strings.TrimSpace(tail)
						continue
					}
				}
				if rest, ok := strings.CutPrefix(line, "^"); ok {
					head, tail, _ := strings.Cut(rest, " ")
					if id, err := strconv.ParseInt(head, 10, 64); err == nil {
						m.ReplyToMsgID, line = id, strings.TrimSpace(tail)
						continue
					}
				}
				break
			}
			m.MsgID = t.newMsgID()
			m.Text = line
			m.MsgTsMs = time.Now().UnixMilli()
			log.Printf("[transport] 收到群消息 chat=%d msg=%d text=%q → 上报", m.ChatID, m.MsgID, m.Text)
			onMessage(context.Background(), m)
		}
		log.Printf("[transport] stdin 已结束（按 Ctrl+C 退出）")
	}()
	return nil
}

func (t *stdinTransport) SendMessage(_ context.Context, chatID int64, text string, opts forwarder.SendOptions) (int64, error) {
	id := t.newMsgID()
	log.Printf("[transport] 下行发送 chat=%d replyTo=%d topic=%d sentMsgId=%d\n    %s",
		chatID, opts.ReplyTo, opts.TopicRootID, id, text)
	return id, nil
}

func (t *stdinTransport) Stop(context.Context) error {
	log.Printf("[transport] stop")
	return nil
}

func main() {
	defChat, _ := strconv.ParseInt(envOr("FORWARDER_CHAT", "1001"), 10, 64)
	url := flag.String("url", envOr("FORWARDER_URL", "http://127.0.0.1:8080"), "中间服务器地址（env FORWARDER_URL）")
	account := flag.String("account", os.Getenv("FORWARDER_ACCOUNT"), "账号 id（env FORWARDER_ACCOUNT）")
	token := flag.String("token", os.Getenv("FORWARDER_TOKEN"), "账号 token（env FORWARDER_TOKEN）")
	chat := flag.Int64("chat", defChat, "默认群 chatId（env FORWARDER_CHAT）")
	user := flag.Int64("user", 777, "模拟发送者 userId")
	flag.Parse()

	if *account == "" {
		fmt.Fprintln(os.Stderr, "缺少 -account（或环境变量 FORWARDER_ACCOUNT）")
		flag.Usage()
		os.Exit(2)
	}

	tr := &stdinTransport{defaultChat: *chat, userID: *user, nextMsg: time.Now().Unix() % 1_000_000_000 * 10}
	c, err := forwarder.New(forwarder.Options{
		AccountID:     *account,
		APIBaseURL:    *url,
		APIToken:      *token,
		Transport:     tr,
		ClientVersion: "forwarder-demo-go",
		Groups:        []int64{*chat},
		Log:           func(s string) { log.Println(s) },
	})
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("连接 %s（account=%s）；在 stdin 输入文本行上报群消息，Ctrl+C 退出", *url, *account)
	if err := c.Run(ctx); err != nil {
		log.Fatal(err)
	}
}
