package service

import (
	"fmt"
	"strings"
	"sync"

	"telegram-cs-go/internal/domain"
)

// 差异化防抖（设计 §防抖）：相册 1.5s / 无图注单图 3.5s（上限 10s）。
const (
	debounceAlbumMs     = int64(1500)
	debounceBarePhotoMs = int64(3500)
	debounceBareMaxMs   = int64(10_000)
	debounceMaxPhotos   = 4
)

type debounceKind int

const (
	debounceKindNone debounceKind = iota
	debounceKindAlbum
	debounceKindBarePhoto
)

type debounceItem struct {
	ev domain.InboundEvent
}

type debounceSession struct {
	key       string
	kind      debounceKind
	chatID    int64
	userID    int64
	topicID   int64
	startedAt int64
	dueAt     int64
	items     []debounceItem
}

type debounceStore struct {
	mu   sync.Mutex
	byKey map[string]*debounceSession
}

func newDebounceStore() *debounceStore {
	return &debounceStore{byKey: map[string]*debounceSession{}}
}

func debounceSessionKey(ev domain.InboundEvent, kind debounceKind) string {
	if kind == debounceKindAlbum {
		return fmt.Sprintf("%d:album:%s", ev.ChatID, strings.TrimSpace(ev.MediaGroupID))
	}
	return fmt.Sprintf("%d:%d:%d:bare", ev.ChatID, ev.TopicRootID, ev.UserID)
}

func classifyDebounce(ev domain.InboundEvent) debounceKind {
	if !l0HasImage(ev) {
		return debounceKindNone
	}
	if l0IsAlbum(ev) {
		return debounceKindAlbum
	}
	if !l0HasCaption(ev) {
		return debounceKindBarePhoto
	}
	return debounceKindNone
}

// push 将事件写入防抖缓冲；返回是否应 BUFFERED，以及是否应立刻弹出（同人补文字）。
func (d *debounceStore) push(ev domain.InboundEvent, nowMs int64) (buffered bool, flushNow bool, key string) {
	kind := classifyDebounce(ev)
	if kind == debounceKindNone {
		// 无图注单图等待中，同人纯文字 → 合并提前弹出
		bareKey := debounceSessionKey(ev, debounceKindBarePhoto)
		d.mu.Lock()
		defer d.mu.Unlock()
		if sess, ok := d.byKey[bareKey]; ok &&
			sess.kind == debounceKindBarePhoto &&
			ev.UserID == sess.userID &&
			ev.ChatID == sess.chatID &&
			ev.TopicRootID == sess.topicID &&
			!l0HasImage(ev) &&
			strings.TrimSpace(ev.Text) != "" {
			sess.items = append(sess.items, debounceItem{ev: ev})
			sess.dueAt = nowMs // 立刻到期
			return true, true, bareKey
		}
		return false, false, ""
	}

	key = debounceSessionKey(ev, kind)
	wait := debounceAlbumMs
	if kind == debounceKindBarePhoto {
		wait = debounceBarePhotoMs
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.byKey[key]
	if !ok {
		d.byKey[key] = &debounceSession{
			key:       key,
			kind:      kind,
			chatID:    ev.ChatID,
			userID:    ev.UserID,
			topicID:   ev.TopicRootID,
			startedAt: nowMs,
			dueAt:     nowMs + wait,
			items:     []debounceItem{{ev: ev}},
		}
		return true, false, key
	}

	// 相册：同组续期；裸图：续期但受总上限与张数限制
	if kind == debounceKindAlbum {
		sess.items = append(sess.items, debounceItem{ev: ev})
		sess.dueAt = nowMs + debounceAlbumMs
		return true, false, key
	}

	photoCount := 0
	for _, it := range sess.items {
		if l0HasImage(it.ev) {
			photoCount++
		}
	}
	if l0HasImage(ev) && photoCount >= debounceMaxPhotos {
		sess.items = append(sess.items, debounceItem{ev: ev})
		sess.dueAt = nowMs
		return true, true, key
	}
	sess.items = append(sess.items, debounceItem{ev: ev})
	next := nowMs + debounceBarePhotoMs
	if next-sess.startedAt > debounceBareMaxMs {
		next = sess.startedAt + debounceBareMaxMs
	}
	if next < nowMs {
		next = nowMs
	}
	sess.dueAt = next
	return true, next <= nowMs, key
}

func (d *debounceStore) take(key string) *debounceSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.byKey[key]
	if !ok {
		return nil
	}
	delete(d.byKey, key)
	return sess
}

func (d *debounceStore) dueKeys(nowMs int64) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0)
	for k, sess := range d.byKey {
		if sess.dueAt <= nowMs {
			out = append(out, k)
		}
	}
	return out
}

func (d *debounceStore) dueKeysForChat(chatID, nowMs int64) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0)
	for k, sess := range d.byKey {
		if sess.chatID == chatID && sess.dueAt <= nowMs {
			out = append(out, k)
		}
	}
	return out
}

func (d *debounceStore) dueAt(key string) (int64, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.byKey[key]
	if !ok {
		return 0, false
	}
	return sess.dueAt, true
}

// mergeDebounceSession 把缓冲事件合成一条业务事件（media 合并、文字取非空拼接、锚点取首条图）。
func mergeDebounceSession(sess *debounceSession) domain.InboundEvent {
	if sess == nil || len(sess.items) == 0 {
		return domain.InboundEvent{}
	}
	base := sess.items[0].ev
	var texts []string
	media := make([]domain.MediaRef, 0)
	related := make([]int64, 0, len(sess.items))
	anchor := base
	for i, it := range sess.items {
		ev := it.ev
		related = append(related, ev.MsgID)
		if t := strings.TrimSpace(ev.Text); t != "" {
			texts = append(texts, t)
		}
		media = append(media, ev.Media...)
		if i == 0 {
			anchor = ev
			continue
		}
		// 锚点优先首张带图的消息
		if !l0HasImage(anchor) && l0HasImage(ev) {
			anchor = ev
		}
	}
	out := anchor
	out.Text = strings.Join(texts, "\n")
	out.Media = media
	out.RelatedMsgIDs = related
	if len(media) > 1 || sess.kind == debounceKindAlbum {
		out.MsgType = domain.MsgAlbum
	} else if l0HasImage(out) {
		out.MsgType = domain.MsgPhoto
	}
	return out
}

func debounceRelatedMsgIDs(sess *debounceSession) []int64 {
	if sess == nil {
		return nil
	}
	out := make([]int64, 0, len(sess.items))
	for _, it := range sess.items {
		out = append(out, it.ev.MsgID)
	}
	return out
}
