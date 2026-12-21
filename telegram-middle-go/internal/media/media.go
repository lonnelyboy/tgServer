// Package media 图片缓存（对应 TS src/media/mediaStore.ts）：
// 分片收到图片消息时上传（PUT /v1/media/:key），L2 worker 取图（get）。
// 生产实现（PostgreSQL，sql/004_media.sql）随 M4 worker 一起接入；这里提供内存实现用于演示/测试。
package media

import (
	"context"
	"sync"
)

// Item 缓存的一张图片（内联 base64）。
type Item struct {
	Base64 string `json:"base64"`
	Mime   string `json:"mime"`
}

// Store 图片缓存接口（对应 TS MediaStore）。
type Store interface {
	Put(ctx context.Context, mediaKey string, item Item) error
	Get(ctx context.Context, mediaKey string) (*Item, error)
}

// MemoryStore 内存实现（对应 TS MemoryMediaStore）。
type MemoryStore struct {
	mu    sync.RWMutex
	items map[string]Item
}

// NewMemoryStore 创建内存图片缓存。
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{items: map[string]Item{}}
}

func (s *MemoryStore) Put(_ context.Context, mediaKey string, item Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[mediaKey] = Item{Base64: item.Base64, Mime: item.Mime}
	return nil
}

func (s *MemoryStore) Get(_ context.Context, mediaKey string) (*Item, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	it, ok := s.items[mediaKey]
	if !ok {
		return nil, nil
	}
	cp := it
	return &cp, nil
}
