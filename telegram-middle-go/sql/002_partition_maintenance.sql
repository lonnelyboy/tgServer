-- ============================================================================
-- OpsBot v2 | 分区维护函数（按月建分区 + 过期回收）
-- 由定时任务（如 pg_cron 或业务 sidecar）每月/每日调用：
--   SELECT create_message_log_partition(CURRENT_DATE + INTERVAL '1 month');
--   SELECT create_message_log_partition(CURRENT_DATE + INTERVAL '2 month');
--   SELECT drop_message_log_partitions_before(NOW() - INTERVAL '90 days');
-- 分区边界按 UTC 月对齐。
-- ============================================================================

CREATE OR REPLACE FUNCTION create_message_log_partition(p_month DATE)
RETURNS VOID
LANGUAGE plpgsql
AS $$
DECLARE
    start_ts  TIMESTAMPTZ := (date_trunc('month', p_month::timestamp) AT TIME ZONE 'UTC');
    end_ts    TIMESTAMPTZ := ((date_trunc('month', p_month::timestamp) + INTERVAL '1 month') AT TIME ZONE 'UTC');
    part_name TEXT        := format('tg_message_logs_%s', to_char(p_month, 'YYYYMM'));
BEGIN
    EXECUTE format(
        'CREATE TABLE IF NOT EXISTS %I PARTITION OF tg_message_logs FOR VALUES FROM (%L) TO (%L)',
        part_name, start_ts, end_ts
    );
END;
$$;

CREATE OR REPLACE FUNCTION drop_message_log_partitions_before(p_cutoff TIMESTAMPTZ)
RETURNS INTEGER
LANGUAGE plpgsql
AS $$
DECLARE
    r        RECORD;
    dropped  INTEGER := 0;
BEGIN
    -- 仅回收命名规则为非 default 的月分区；default 分区永不自动删除
    FOR r IN
        SELECT c.relname
        FROM pg_inherits i
        JOIN pg_class c ON c.oid = i.inhrelid
        JOIN pg_class p ON p.oid = i.inhparent
        WHERE p.relname = 'tg_message_logs'
          AND c.relname ~ '^tg_message_logs_[0-9]{6}$'
    LOOP
        -- 解析分区名中的年月，若分区下界早于 cutoff 则整月回收
        DECLARE
            part_month DATE := to_date(substring(r.relname FROM '(\d{6})$'), 'YYYYMM');
            part_end   TIMESTAMPTZ := ((part_month::timestamp + INTERVAL '1 month') AT TIME ZONE 'UTC');
        BEGIN
            IF part_end <= p_cutoff THEN
                EXECUTE format('DROP TABLE IF EXISTS %I', r.relname);
                dropped := dropped + 1;
            END IF;
        END;
    END LOOP;
    RETURN dropped;
END;
$$;
