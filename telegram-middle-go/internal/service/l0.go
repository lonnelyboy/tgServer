package service

import (
	"strings"
	"sync"
	"unicode"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/domain"
	"telegram-cs-go/internal/scenario"
)

// L0 硬拦截层（设计：三级漏斗 L0/L1/L2）：挡掉不用进 OCR/AI 的噪声。
// 本文件只放判定辅助与近窗状态；调用顺序在 IntakeService.handleInner。

const (
	l0Tier                 = "L0"
	l0DefaultSupportPrefix = "支付运营TR-"
	l0RecentCap            = 24
	l0SupportSpeechWindow  = int64(120_000) // 客服发言门闸默认 120s
)

// 来源询问机器人四按钮短语（命中 ≥3 类即捕获）。
var l0SourceAskPhraseClasses = []string{
	"已收到",
	"未收到",
	"不是我们的",
	"无法识别",
}

// supportSpeechMark 客服/本号另一端刚在群里发过言的标记（门闸用）。
type supportSpeechMark struct {
	atMs         int64
	own          bool
	replyToMsgID int64
	text         string
}

type supportSpeechStore struct {
	mu   sync.Mutex
	byID map[int64]supportSpeechMark
}

func newSupportSpeechStore() *supportSpeechStore {
	return &supportSpeechStore{byID: map[int64]supportSpeechMark{}}
}

func (s *supportSpeechStore) mark(chatID, atMs int64, own bool, replyToMsgID int64, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[chatID] = supportSpeechMark{
		atMs: atMs, own: own, replyToMsgID: replyToMsgID, text: text,
	}
}

func (s *supportSpeechStore) recent(chatID, nowMs, windowMs int64) (supportSpeechMark, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.byID[chatID]
	if !ok {
		return supportSpeechMark{}, false
	}
	if windowMs > 0 && nowMs-m.atMs > windowMs {
		return supportSpeechMark{}, false
	}
	return m, true
}

type supportQuoteStore struct {
	mu     sync.Mutex
	byChat map[int64]map[int64]struct{}
}

func newSupportQuoteStore() *supportQuoteStore {
	return &supportQuoteStore{byChat: map[int64]map[int64]struct{}{}}
}

func (s *supportQuoteStore) mark(chatID, msgID int64) {
	if msgID <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.byChat[chatID]
	if set == nil {
		set = map[int64]struct{}{}
		s.byChat[chatID] = set
	}
	set[msgID] = struct{}{}
}

func (s *supportQuoteStore) has(chatID, msgID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.byChat[chatID][msgID]
	return ok
}

// sourceAskStore 缓存 AtmPayAdminBot 四按钮消息，供后续点击。
type sourceAskMark struct {
	msgID   int64
	buttons []string
	atMs    int64
}

type sourceAskStore struct {
	mu   sync.Mutex
	byID map[int64]sourceAskMark
}

func newSourceAskStore() *sourceAskStore {
	return &sourceAskStore{byID: map[int64]sourceAskMark{}}
}

func (s *sourceAskStore) put(chatID int64, m sourceAskMark) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[chatID] = m
}

func (s *sourceAskStore) get(chatID int64) (sourceAskMark, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.byID[chatID]
	return m, ok
}

// chatRecentEntry 群内近窗消息（客服抢先 look-ahead）。
type chatRecentEntry struct {
	msgID        int64
	tsMs         int64
	text         string
	replyToMsgID int64
	isSupport    bool
	isSelfOut    bool
}

type chatRecentStore struct {
	mu   sync.Mutex
	byID map[int64][]chatRecentEntry
}

func newChatRecentStore() *chatRecentStore {
	return &chatRecentStore{byID: map[int64][]chatRecentEntry{}}
}

func (s *chatRecentStore) push(chatID int64, e chatRecentEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := append(s.byID[chatID], e)
	if len(list) > l0RecentCap {
		list = append([]chatRecentEntry(nil), list[len(list)-l0RecentCap:]...)
	}
	s.byID[chatID] = list
}

// after 返回 msgID 之后最多 limit 条（按到达顺序）。
func (s *chatRecentStore) after(chatID, msgID int64, limit int) []chatRecentEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		return nil
	}
	list := s.byID[chatID]
	out := make([]chatRecentEntry, 0, limit)
	for _, e := range list {
		if e.msgID <= msgID {
			continue
		}
		out = append(out, e)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func l0NormalizeUsername(raw string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
}

func l0UsernameInList(username string, list []string) bool {
	u := l0NormalizeUsername(username)
	if u == "" {
		return false
	}
	for _, raw := range list {
		if l0NormalizeUsername(raw) == u {
			return true
		}
	}
	return false
}

func l0IsSlashCommand(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, "/")
}

func l0IsSupportSender(ev domain.InboundEvent, policy domain.GroupPolicy, prefixes []string) bool {
	if l0UsernameInList(ev.SenderUsername, policy.SupportAccounts) {
		return true
	}
	name := strings.TrimSpace(ev.SenderName)
	if name == "" {
		return false
	}
	if prefixes == nil {
		prefixes = []string{l0DefaultSupportPrefix}
	}
	for _, prefix := range prefixes {
		prefix = strings.TrimSpace(prefix)
		if prefix != "" && strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func l0IsQueryBot(ev domain.InboundEvent, policy domain.GroupPolicy) bool {
	if !(ev.FromBot || ev.SenderKind == domain.SenderBot) {
		return false
	}
	if l0UsernameInList(ev.SenderUsername, policy.QueryBots) {
		return true
	}
	if l0UsernameInList(ev.SenderUsername, policy.TestReplyFrom) {
		return true
	}
	// 未配置 query_bots 时：任意 bot 文本回包仍走 handleBot（兼容旧行为）
	if len(policy.QueryBots) == 0 && len(policy.TestReplyFrom) == 0 {
		return true
	}
	return false
}

func l0IsSourceAskBot(ev domain.InboundEvent, policy domain.GroupPolicy) bool {
	if !(ev.FromBot || ev.SenderKind == domain.SenderBot) {
		return false
	}
	want := l0NormalizeUsername(policy.SourceAskBot)
	if want == "" {
		want = l0NormalizeUsername("AtmPayAdminBot")
	}
	return l0NormalizeUsername(ev.SenderUsername) == want ||
		strings.EqualFold(strings.TrimSpace(ev.SenderName), strings.TrimSpace(policy.SourceAskBot))
}

func l0SourceAskKeyboardHit(keyboard []string) bool {
	if len(keyboard) == 0 {
		return false
	}
	joined := strings.Join(keyboard, "\n")
	hits := 0
	for _, phrase := range l0SourceAskPhraseClasses {
		if strings.Contains(joined, phrase) {
			hits++
		}
	}
	return hits >= 3
}

// l0LooksLikeBusiness 无图文字是否像业务（有单号候选 / 含数字长串 / 命中快回业务词）。
// 都不像 → L0 闲聊拦截。
func l0LooksLikeBusiness(text string, pack *scenario.ScenarioPack) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if pack != nil {
		if len(core.ExtractOrderNoCandidates(trimmed, pack.Config.OrderNo)) > 0 {
			return true
		}
		q := pack.Config.Quick
		for _, kw := range flattenQuickKeywords(q) {
			if kw != "" && strings.Contains(strings.ToLower(trimmed), strings.ToLower(kw)) {
				return true
			}
		}
	}
	return l0HasDigitToken(trimmed, 8)
}

func flattenQuickKeywords(q core.QuickConfig) []string {
	out := make([]string, 0, 32)
	out = append(out, q.VipKeywords...)
	out = append(out, q.RateKeywords...)
	out = append(out, q.FeeKeywords...)
	out = append(out, q.PayoutSuccessKeywords...)
	out = append(out, q.PayoutFailureKeywords...)
	for _, g := range q.ChannelGroups {
		out = append(out, g.Keywords...)
	}
	return out
}

func l0HasDigitToken(text string, minLen int) bool {
	var b strings.Builder
	flush := func() bool {
		tok := b.String()
		b.Reset()
		if len(tok) < minLen {
			return false
		}
		hasDigit := false
		for _, r := range tok {
			if unicode.IsDigit(r) {
				hasDigit = true
				break
			}
		}
		return hasDigit
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
			continue
		}
		if flush() {
			return true
		}
	}
	return flush()
}

func l0HasImage(ev domain.InboundEvent) bool {
	return len(ev.Media) > 0 ||
		ev.MsgType == domain.MsgPhoto ||
		ev.MsgType == domain.MsgAlbum ||
		ev.MsgType == domain.MsgDocument
}

func l0HasCaption(ev domain.InboundEvent) bool {
	return strings.TrimSpace(ev.Text) != ""
}

func l0IsAlbum(ev domain.InboundEvent) bool {
	if ev.MsgType == domain.MsgAlbum {
		return true
	}
	return strings.TrimSpace(ev.MediaGroupID) != "" && l0HasImage(ev)
}

// l0SupportAlreadyHandled 正式模式客服抢先门闸。
// l0SourceAskButtonLabel 按裁决回包种类映射要点的四按钮文案子串。
func l0SourceAskButtonLabel(kind domain.ReplyKind, callbackOk bool) string {
	switch kind {
	case domain.ReplyNotFound:
		return "不是我们的"
	case domain.ReplyFailed, domain.ReplyUnknown:
		return "无法识别"
	case domain.ReplyPending:
		return "未收到"
	case domain.ReplyRefunded:
		return "已收到"
	case domain.ReplyFound:
		if callbackOk {
			return "已收到"
		}
		return "已收到"
	default:
		return ""
	}
}

func l0PickSourceAskButton(kind domain.ReplyKind, callbackOk bool, buttons []string) string {
	want := l0SourceAskButtonLabel(kind, callbackOk)
	if want == "" {
		return ""
	}
	for _, b := range buttons {
		if strings.Contains(b, want) {
			return b
		}
	}
	return ""
}

func l0SupportAlreadyHandled(
	ev domain.InboundEvent,
	policy domain.GroupPolicy,
	speech supportSpeechMark,
	speechOK bool,
	lookAhead []chatRecentEntry,
	pack *scenario.ScenarioPack,
) bool {
	if policy.TestRecognize {
		return false
	}
	check := func(replyTo int64, text string) bool {
		if replyTo > 0 && replyTo == ev.MsgID {
			return true
		}
		t := strings.TrimSpace(text)
		if strings.HasPrefix(t, "/trx") || strings.HasPrefix(t, "/query") {
			return true
		}
		if pack != nil && l0LooksLikeBusiness(ev.Text, pack) {
			cands := core.ExtractOrderNoCandidates(ev.Text, pack.Config.OrderNo)
			for _, c := range cands {
				if c.Value != "" && strings.Contains(t, c.Value) {
					return true
				}
			}
		}
		return false
	}
	if speechOK {
		if check(speech.replyToMsgID, speech.text) {
			return true
		}
	}
	for _, e := range lookAhead {
		if !(e.isSupport || e.isSelfOut) {
			continue
		}
		if check(e.replyToMsgID, e.text) {
			return true
		}
	}
	return false
}
