-- ============================================================================
-- OpsBot v3 | 图片临时缓存（分片上传 → L2 worker 取图 → OCR/VLM）
-- 说明：L2 worker 处理完即可删除；保留 7 天兜底清理（DELETE FROM tg_media_cache WHERE created_at < NOW() - INTERVAL '7 days'）。
-- ============================================================================

CREATE TABLE IF NOT EXISTS tg_media_cache (
    media_key   TEXT        PRIMARY KEY,          -- 'photo:{chat_id}:{msg_id}'
    mime        TEXT        NOT NULL DEFAULT 'image/jpeg',
    base64      TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tg_media_cache_created
    ON tg_media_cache (created_at);
