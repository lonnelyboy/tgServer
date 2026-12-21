CREATE INDEX IF NOT EXISTS idx_tg_human_tickets_resolved ON tg_human_tickets (resolved, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_tg_outbound_state ON tg_outbound_tasks (state, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_tg_message_logs_created ON tg_message_logs (created_at DESC);
