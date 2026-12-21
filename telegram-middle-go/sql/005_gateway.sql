-- ============================================================================
-- 005_gateway.sql  网关协议（WebSocket 长连接为主）所需变更
--   * tg_accounts.token_hash   每账号独立 token 的 sha256（空串 = 未配置，只能用全局 API_TOKEN 兜底）
--   * tg_accounts.last_event_at 最近一次收到该账号事件的时间
--   * tg_accounts.meta          转发端上报的扩展信息（clientVersion / connectedGroups 等）
--   * idx_tg_outbound_chat_state 同群 FIFO 拉取（按 chat_id + state 过滤）用
-- 幂等，可重复执行。
-- ============================================================================

ALTER TABLE tg_accounts ADD COLUMN IF NOT EXISTS token_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE tg_accounts ADD COLUMN IF NOT EXISTS last_event_at TIMESTAMPTZ;
ALTER TABLE tg_accounts ADD COLUMN IF NOT EXISTS meta JSONB NOT NULL DEFAULT '{}'::jsonb;

CREATE INDEX IF NOT EXISTS idx_tg_outbound_chat_state ON tg_outbound_tasks (chat_id, state);
