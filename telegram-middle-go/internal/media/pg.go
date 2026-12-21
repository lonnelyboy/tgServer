package media

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PgStore PostgreSQL 图片缓存（对应 TS PgMediaStore；表 tg_media_cache，见 sql/004_media.sql）。
// 保留 7 天兜底清理由维护任务调用 DeleteExpired。
type PgStore struct {
	pool *pgxpool.Pool
}

// NewPgStore 复用已有连接池（通常取自 repo.PgRepository.Pool()）。
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

// Put 写入/覆盖一张图片（mime 为空按 image/jpeg）。
func (s *PgStore) Put(ctx context.Context, mediaKey string, item Item) error {
	mime := item.Mime
	if mime == "" {
		mime = "image/jpeg"
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO tg_media_cache (media_key, mime, base64, created_at) VALUES ($1, $2, $3, NOW())
		 ON CONFLICT (media_key) DO UPDATE SET mime = EXCLUDED.mime, base64 = EXCLUDED.base64, created_at = NOW()`,
		mediaKey, mime, item.Base64)
	return err
}

// Get 读取图片；不存在返回 (nil, nil)。
func (s *PgStore) Get(ctx context.Context, mediaKey string) (*Item, error) {
	var it Item
	err := s.pool.QueryRow(ctx, `SELECT base64, mime FROM tg_media_cache WHERE media_key = $1`, mediaKey).Scan(&it.Base64, &it.Mime)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if it.Mime == "" {
		it.Mime = "image/jpeg"
	}
	return &it, nil
}

// DeleteExpired 删除 created_at < cutoff 的缓存，返回删除条数。
func (s *PgStore) DeleteExpired(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM tg_media_cache WHERE created_at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// 编译期确认实现了 Store 接口。
var _ Store = (*PgStore)(nil)
