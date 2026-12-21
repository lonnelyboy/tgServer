-- ============================================================================
-- OpsBot v3 | 快速响应配置表（xmind：汇率 / 费率 / VIP 群 / 通道问题关键词话术）
-- 说明：
--   * 普通 / VIP 两套汇率、两套费率；VIP 群号名单共用。
--   * 关键词组 + 回复候选 + 当前生效话术，改后立即生效（tg_settings_version +1 → Redis 广播）。
--   * 所有写入由管理 API 完成，应用层只读。
-- ============================================================================

CREATE TABLE IF NOT EXISTS tg_rate_settings (
    tenant_id     TEXT          NOT NULL DEFAULT 'default',
    scope         TEXT          NOT NULL CHECK (scope IN ('NORMAL', 'VIP')),
    rate          NUMERIC(12,4) NOT NULL,
    mode          TEXT          NOT NULL DEFAULT 'MANUAL' CHECK (mode IN ('MANUAL', 'BOT')),
    updated_by    TEXT          NOT NULL DEFAULT '',
    updated_at    TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, scope)
);

CREATE TABLE IF NOT EXISTS tg_fee_settings (
    tenant_id     TEXT         NOT NULL DEFAULT 'default',
    scope         TEXT         NOT NULL CHECK (scope IN ('NORMAL', 'VIP')),
    collect_pct   NUMERIC(6,3) NOT NULL,
    payout_pct    NUMERIC(6,3) NOT NULL,
    updated_by    TEXT         NOT NULL DEFAULT '',
    updated_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, scope)
);

CREATE TABLE IF NOT EXISTS tg_vip_groups (
    tenant_id     TEXT        NOT NULL DEFAULT 'default',
    chat_id       BIGINT      NOT NULL,
    note          TEXT        NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, chat_id)
);

CREATE TABLE IF NOT EXISTS tg_keyword_groups (
    tenant_id         TEXT        NOT NULL DEFAULT 'default',
    group_key         TEXT        NOT NULL,
    name              TEXT        NOT NULL DEFAULT '',
    priority          INTEGER     NOT NULL DEFAULT 100,
    enabled           BOOLEAN     NOT NULL DEFAULT TRUE,
    active_reply_text TEXT        NOT NULL DEFAULT '',
    updated_by        TEXT        NOT NULL DEFAULT '',
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, group_key)
);

CREATE TABLE IF NOT EXISTS tg_keyword_rules (
    id            BIGSERIAL   PRIMARY KEY,
    tenant_id     TEXT        NOT NULL DEFAULT 'default',
    group_key     TEXT        NOT NULL,
    keyword       TEXT        NOT NULL,
    normalized    TEXT        NOT NULL,
    enabled       BOOLEAN     NOT NULL DEFAULT TRUE,
    UNIQUE (tenant_id, group_key, normalized)
);
CREATE INDEX IF NOT EXISTS idx_tg_keyword_rules_norm
    ON tg_keyword_rules (tenant_id, normalized);

CREATE TABLE IF NOT EXISTS tg_reply_presets (
    id          BIGSERIAL   PRIMARY KEY,
    tenant_id   TEXT        NOT NULL DEFAULT 'default',
    group_key   TEXT        NOT NULL,
    label       TEXT        NOT NULL DEFAULT '',
    text        TEXT        NOT NULL,
    sort        INTEGER     NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_tg_reply_presets_group
    ON tg_reply_presets (tenant_id, group_key, sort);

CREATE TABLE IF NOT EXISTS tg_settings_version (
    tenant_id   TEXT        PRIMARY KEY,
    version     BIGINT      NOT NULL DEFAULT 1,
    updated_by  TEXT        NOT NULL DEFAULT '',
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 配置变更审计：谁在何时改了哪个设置
CREATE TABLE IF NOT EXISTS tg_settings_audit (
    id          BIGSERIAL   PRIMARY KEY,
    tenant_id   TEXT        NOT NULL DEFAULT 'default',
    action      TEXT        NOT NULL,
    detail      JSONB       NOT NULL DEFAULT '{}'::jsonb,
    actor       TEXT        NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_tg_settings_audit_tenant
    ON tg_settings_audit (tenant_id, id DESC);

INSERT INTO tg_settings_version (tenant_id, version) VALUES ('default', 1)
ON CONFLICT (tenant_id) DO NOTHING;

-- 默认汇率 / 费率（数值仅为示例，上线前由运营在后台改成真实值）
INSERT INTO tg_rate_settings (tenant_id, scope, rate, mode) VALUES
    ('default', 'NORMAL', 5.6050, 'BOT'),
    ('default', 'VIP',    5.6030, 'MANUAL')
ON CONFLICT (tenant_id, scope) DO NOTHING;

INSERT INTO tg_fee_settings (tenant_id, scope, collect_pct, payout_pct) VALUES
    ('default', 'NORMAL', 3.200, 1.000),
    ('default', 'VIP',    3.000, 1.000)
ON CONFLICT (tenant_id, scope) DO NOTHING;

-- xmind 自动化脚本 v3 新增话术模板（chat_id = 0 为默认）
INSERT INTO tg_reply_templates (chat_id, template_key, text) VALUES
    (0, 'payout_success_prompt', '请群内不低于两位 “确认下发”，我们安排即时出款，感谢理解'),
    (0, 'payout_failure_reason', '原因：{reason}'),
    (0, 'rate_reply',            '今日雷亚尔（BRL）下发 USDT价格：{rate}'),
    (0, 'vip_rate_reply',        '今日雷亚尔（BRL）下发 USDT价格：{rate}'),
    (0, 'fee_reply',             '代收{collect}% 代付{payout}%'),
    (0, 'vip_fee_reply',         '代收{collect}% 代付{payout}%')
ON CONFLICT (chat_id, template_key) DO NOTHING;
