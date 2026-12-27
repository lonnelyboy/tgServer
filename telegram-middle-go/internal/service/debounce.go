package service

import (
	"fmt"
	"strings"
	"sync"

	"telegram-cs-go/internal/domain"
)

const debounceDefaultSec = 4

type debounceItem struct {
	ev domain.InboundEvent
}

type debounceSession struct {
	key     string
	chatID  int64
	userID  int64
	topicID int64
	dueAt   int64
	items   []debounceItem
}

type debounceStore struct {
	mu    sync.Mutex
	byKey map[string]*debounceSession
}

func newDebounceStore() *debounceStore {
	return &debounceStore{byKey: map[string]*debounceSession{}}
}

func debounceSessionKey(ev domain.InboundEvent) string {
	return fmt.Sprintf("%d:%d:%d", ev.ChatID, ev.TopicRootID, ev.UserID)
}

// push 把同一用户的消息写入抖动缓冲；每来一条就把等待重新计时。
func (d *debounceStore) push(ev domain.InboundEvent, nowMs, waitMs int64) (buffered bool, key string) {
	if waitMs <= 0 {
		return false, ""
	}
	key = debounceSessionKey(ev)
	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.byKey[key]
	if !ok {
		d.byKey[key] = &debounceSession{
			key:     key,
			chatID:  ev.ChatID,
			userID:  ev.UserID,
			topicID: ev.TopicRootID,
			dueAt:   nowMs + waitMs,
			items:   []debounceItem{{ev: ev}},
		}
		return true, key
	}
	sess.items = append(sess.items, debounceItem{ev: ev})
	sess.dueAt = nowMs + waitMs
	return true, key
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
		if !l0HasImage(anchor) && l0HasImage(ev) {
			anchor = ev
		}
	}
	out := anchor
	out.Text = strings.Join(texts, "\n")
	out.Media = media
	out.RelatedMsgIDs = related
	if len(media) > 1 {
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
