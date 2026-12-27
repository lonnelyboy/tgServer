-- ============================================================================
-- OpsBot v2 | PostgreSQL 16 建表脚本
-- 说明：
--   * tg_tasks 是任务状态的唯一冷态真源（Redis 仅热态索引），重启可续跑。
--   * tg_outbound_tasks 是下行发送的唯一真源（移除 v1 的 Redis queue:outbound 双写）。
--   * tg_message_logs 按月 RANGE 分区，保留 90 天，DROP PARTITION 回收。
--   * 所有时间列使用 TIMESTAMPTZ。
-- ============================================================================

-- ---------- 账号分片 ----------
CREATE TABLE IF NOT EXISTS tg_accounts (
    account_id          TEXT        PRIMARY KEY,
    phone_masked        TEXT        NOT NULL DEFAULT '',
    proxy_url           TEXT        NOT NULL DEFAULT '',
    max_groups          INTEGER     NOT NULL DEFAULT 500,
    status              TEXT        NOT NULL DEFAULT 'ACTIVE'
                        CHECK (status IN ('ACTIVE', 'PAUSED', 'FLOOD_PAUSED', 'BANNED')),
    flood_until         TIMESTAMPTZ,
    last_heartbeat_at   TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ---------- 群策略 ----------
CREATE TABLE IF NOT EXISTS tg_groups (
    chat_id                     BIGINT      PRIMARY KEY,
    account_id                  TEXT        NOT NULL REFERENCES tg_accounts(account_id),
    title                       TEXT        NOT NULL DEFAULT '',
    enabled                     BOOLEAN     NOT NULL DEFAULT TRUE,
    test_recognize              BOOLEAN     NOT NULL DEFAULT FALSE,   -- 影子模式
    human_takeover              BOOLEAN     NOT NULL DEFAULT FALSE,   -- 人工接管
    trigger_mode                TEXT        NOT NULL DEFAULT 'all'
                                CHECK (trigger_mode IN ('all', 'keyword', 'mention')),
    keywords                    JSONB       NOT NULL DEFAULT '[]'::jsonb,
    cooldown_sec                INTEGER     NOT NULL DEFAULT 3,
    max_message_age_sec         INTEGER     NOT NULL DEFAULT 300,
    handled_look_ahead          INTEGER     NOT NULL DEFAULT 5,
    reply_without_quote         BOOLEAN     NOT NULL DEFAULT FALSE,
    reply_delay_min_ms          INTEGER     NOT NULL DEFAULT 0,
    reply_delay_max_ms          INTEGER     NOT NULL DEFAULT 0,
    reply_no_eid_enabled        BOOLEAN     NOT NULL DEFAULT FALSE,   -- 无 E 号回复「凭证不全」
    reply_bot_abnormal_enabled  BOOLEAN     NOT NULL DEFAULT TRUE,    -- 机器人异常回复
    reply_blurry_enabled        BOOLEAN     NOT NULL DEFAULT FALSE,   -- 图不清晰时回复「凭证不全」
    support_accounts            JSONB       NOT NULL DEFAULT '[]'::jsonb,
    query_bots                  JSONB       NOT NULL DEFAULT '[]'::jsonb,
    test_reply_from             JSONB       NOT NULL DEFAULT '[]'::jsonb,
    source_ask_bot              TEXT        NOT NULL DEFAULT 'AtmPayAdminBot',
    policy_version              BIGINT      NOT NULL DEFAULT 1,
    updated_at                  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tg_groups_account
    ON tg_groups (account_id) WHERE enabled = TRUE;

-- ---------- 话术模板（chat_id = 0 为全局默认，可按群覆盖） ----------
CREATE TABLE IF NOT EXISTS tg_reply_templates (
    chat_id         BIGINT      NOT NULL,
    template_key    TEXT        NOT NULL,
    text            TEXT        NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (chat_id, template_key)
);

-- ---------- 业务任务（状态机冷态真源） ----------
CREATE TABLE IF NOT EXISTS tg_tasks (
    task_id         TEXT        PRIMARY KEY,          -- '{chat_id}:{anchor_msg_id}'
    batch_id        TEXT        NOT NULL,             -- 'sha1(chat_id:anchor_msg_id:anchor_ts)'
    chat_id         BIGINT      NOT NULL,
    account_id      TEXT        NOT NULL,
    topic_root_id   BIGINT      NOT NULL DEFAULT 0,
    user_id         BIGINT      NOT NULL,
    anchor_msg_id   BIGINT      NOT NULL,
    from_bot        BOOLEAN     NOT NULL DEFAULT FALSE,
    skip_send_cmd   BOOLEAN     NOT NULL DEFAULT FALSE,
    source          TEXT        NOT NULL DEFAULT ''
                    CHECK (source IN ('', 'OrderNumber', 'BothFlows', 'BankFlow',
                                      'RefundQuestion', 'RefundAskOrderNumber')),
    state           TEXT        NOT NULL DEFAULT 'NEW'
                    CHECK (state IN ('NEW', 'DEBOUNCING', 'L1_PROCESSING', 'L2_QUEUED',
                                     'L2_PROCESSING', 'CMD_PENDING', 'AWAITING_ORDER_NO',
                                     'WAITING_BOT_REPLY', 'DECIDING', 'REPLIED', 'HUMAN',
                                     'SKIPPED', 'FAILED')),
    payload         JSONB       NOT NULL DEFAULT '{}'::jsonb,  -- user_text/ocr/ai/command 等过程数据
    deadline_at     TIMESTAMPTZ,                                -- 仅等待态使用
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tg_tasks_deadline
    ON tg_tasks (deadline_at)
    WHERE state IN ('AWAITING_ORDER_NO', 'WAITING_BOT_REPLY');
CREATE INDEX IF NOT EXISTS idx_tg_tasks_chat_state
    ON tg_tasks (chat_id, state, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_tg_tasks_batch
    ON tg_tasks (batch_id);

-- ---------- 审计日志（按月分区） ----------
CREATE TABLE IF NOT EXISTS tg_message_logs (
    id              BIGSERIAL,
    task_id         TEXT        NOT NULL DEFAULT '',
    chat_id         BIGINT      NOT NULL,
    account_id      TEXT        NOT NULL,
    user_id         BIGINT      NOT NULL,
    batch_id        TEXT        NOT NULL,
    anchor_msg_id   BIGINT      NOT NULL,
    from_bot        BOOLEAN     NOT NULL DEFAULT FALSE,
    tier_used       TEXT        NOT NULL,   -- L0 / L1 / L2_TEXT / L2_VISION
    user_text       TEXT        NOT NULL DEFAULT '',
    image_meta      JSONB       NOT NULL DEFAULT '[]'::jsonb,
    command_sent    TEXT        NOT NULL DEFAULT '',
    bot_reply_text  TEXT        NOT NULL DEFAULT '',
    final_reply     TEXT        NOT NULL DEFAULT '',
    model_used      TEXT        NOT NULL DEFAULT '',
    prompt_version  TEXT        NOT NULL DEFAULT '',
    ai_raw_json     TEXT        NOT NULL DEFAULT '',
    latency_ms      INTEGER     NOT NULL DEFAULT 0,
    status          TEXT        NOT NULL
                    CHECK (status IN ('REPLIED', 'SKIPPED', 'HUMAN', 'SHADOW', 'TIMEOUT', 'FAILED')),
    reason          TEXT        NOT NULL DEFAULT '',
    msg_ts_ms       BIGINT      NOT NULL DEFAULT 0, -- Telegram 原发送时间（毫秒）；0 = 未知
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE IF NOT EXISTS tg_message_logs_default
    PARTITION OF tg_message_logs DEFAULT;

CREATE INDEX IF NOT EXISTS idx_tg_message_logs_chat_created
    ON tg_message_logs (chat_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_tg_message_logs_status_created
    ON tg_message_logs (status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_tg_message_logs_task
    ON tg_message_logs (task_id);

-- ---------- 下行发送任务（下行唯一真源，PG outbox 模式） ----------
CREATE TABLE IF NOT EXISTS tg_outbound_tasks (
    id              BIGSERIAL   PRIMARY KEY,
    task_id         TEXT        NOT NULL,             -- 同一任务可有多条下行（命令 + 追问 + 回复），幂等看 idempotency_key
    idempotency_key TEXT        NOT NULL UNIQUE,      -- 'cmd:{task_id}:{n}' / 'reply:{task_id}:{branch}'
    account_id      TEXT        NOT NULL,
    chat_id         BIGINT      NOT NULL,
    topic_root_id   BIGINT      NOT NULL DEFAULT 0,
    reply_to_msg_id BIGINT      NOT NULL DEFAULT 0,
    action_type     TEXT        NOT NULL
                    CHECK (action_type IN ('SEND_CMD', 'SEND_REPLY', 'CLICK_SOURCE_BTN')),
    payload         JSONB       NOT NULL,
    state           TEXT        NOT NULL DEFAULT 'PENDING'
                    CHECK (state IN ('PENDING', 'DISPATCHED', 'SENT', 'RETRY', 'FAILED', 'ABORTED')),
    attempts        INTEGER     NOT NULL DEFAULT 0,
    max_attempts    INTEGER     NOT NULL DEFAULT 5,
    lease_until     TIMESTAMPTZ,
    sent_msg_id     BIGINT,
    last_error      TEXT        NOT NULL DEFAULT '',
    next_run_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tg_outbound_pull
    ON tg_outbound_tasks (account_id, next_run_at)
    WHERE state IN ('PENDING', 'RETRY');
CREATE INDEX IF NOT EXISTS idx_tg_outbound_lease
    ON tg_outbound_tasks (lease_until)
    WHERE state = 'DISPATCHED';
CREATE INDEX IF NOT EXISTS idx_tg_outbound_task
    ON tg_outbound_tasks (chat_id, created_at DESC);

-- ---------- 异常工单 ----------
CREATE TABLE IF NOT EXISTS tg_human_tickets (
    ticket_id       BIGSERIAL   PRIMARY KEY,
    chat_id         BIGINT      NOT NULL,
    chat_title      TEXT        NOT NULL DEFAULT '',
    anchor_msg_id   BIGINT      NOT NULL,
    task_id         TEXT        NOT NULL DEFAULT '',
    sender_name     TEXT        NOT NULL DEFAULT '',
    number          TEXT        NOT NULL DEFAULT '',
    reason          TEXT        NOT NULL,
    detail          TEXT        NOT NULL DEFAULT '',
    resolved        BOOLEAN     NOT NULL DEFAULT FALSE,
    resolved_by     TEXT        NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at     TIMESTAMPTZ
);

-- 只约束“未解决”的工单唯一，允许关单后同一张图重新开单
CREATE UNIQUE INDEX IF NOT EXISTS uq_tg_human_tickets_open
    ON tg_human_tickets (chat_id, anchor_msg_id) WHERE resolved = FALSE;
CREATE INDEX IF NOT EXISTS idx_tg_human_tickets_open
    ON tg_human_tickets (chat_id, created_at DESC) WHERE resolved = FALSE;

-- ---------- 影子比对日志 ----------
CREATE TABLE IF NOT EXISTS tg_ops_compare_logs (
    id              BIGSERIAL   PRIMARY KEY,
    chat_id         BIGINT      NOT NULL,
    chat_title      TEXT        NOT NULL DEFAULT '',
    ops_nick        TEXT        NOT NULL,
    ops_arg         TEXT        NOT NULL,
    verdict         TEXT        NOT NULL
                    CHECK (verdict IN ('HIT', 'MISS', 'SKIP', 'WOULD', 'REPLY', 'NOREPLY')),
    detail          TEXT        NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tg_ops_compare_created
    ON tg_ops_compare_logs (created_at DESC);

-- ---------- 冷会话（保留 24h） ----------
CREATE TABLE IF NOT EXISTS tg_sessions (
    session_id      BIGSERIAL   PRIMARY KEY,
    chat_id         BIGINT      NOT NULL,
    user_id         BIGINT      NOT NULL,
    topic_root_id   BIGINT      NOT NULL DEFAULT 0,
    status          TEXT        NOT NULL DEFAULT 'AI',
    context_summary JSONB       NOT NULL DEFAULT '[]'::jsonb,
    last_msg_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (chat_id, user_id, topic_root_id)
);

-- ---------- 默认话术模板（与 contracts/decision_table_v2.yaml 的 reply key 对应） ----------
INSERT INTO tg_reply_templates (chat_id, template_key, text) VALUES
    (0, 'ask_order_number',    '请提供正确的订单号'),
    (0, 'refunded',            '退了'),
    (0, 'bot_abnormal',        '当前群内查询机器人存在异常，请稍后重试。'),
    (0, 'not_received',        '未收到'),
    (0, 'incomplete_docs',     '凭证不全'),
    (0, 'no_refund',           '没有退款'),
    (0, 'corresponding',       '对应'),
    (0, 'not_corresponding',   '不对应'),
    (0, 'bank_flow',           '{bank_flow}'),
    (0, 'merchant_order_no',   '{merchant_order_no}')
ON CONFLICT (chat_id, template_key) DO NOTHING;
