// Package migrate 按文件名顺序执行内嵌的 sql/*.sql（对应 TS src/main.ts 的 cmdMigrate）。
// 每个脚本用 PostgreSQL 简单查询协议整体执行（支持多语句、含 $$ 的 PL/pgSQL 函数体）；
// 所有脚本均为幂等 DDL，可重复执行。
package migrate

import (
	"context"
	"fmt"
	"io/fs"
	"sort"

	"github.com/jackc/pgx/v5/pgxpool"

	sqlfs "telegram-cs-go/sql"
)

// Execer 执行一段 SQL 脚本（可多条语句）。测试可注入假实现。
type Execer interface {
	ExecScript(ctx context.Context, script string) error
}

// PgExecer 用 pgxpool 的简单查询协议执行脚本。
type PgExecer struct {
	Pool *pgxpool.Pool
}

func (e PgExecer) ExecScript(ctx context.Context, script string) error {
	conn, err := e.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	mrr := conn.Conn().PgConn().Exec(ctx, script)
	_, err = mrr.ReadAll()
	return err
}

// Scripts 返回内嵌 SQL 脚本名（按文件名升序 = 执行顺序）。
func Scripts() ([]string, error) {
	entries, err := fs.ReadDir(sqlfs.Files, ".")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if len(name) > 4 && name[len(name)-4:] == ".sql" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// Run 依次执行全部内嵌脚本；logf 非 nil 时每个脚本成功后回调 "[migrate] applied <file>"。
func Run(ctx context.Context, ex Execer, logf func(format string, args ...any)) error {
	names, err := Scripts()
	if err != nil {
		return err
	}
	for _, name := range names {
		data, err := sqlfs.Files.ReadFile(name)
		if err != nil {
			return fmt.Errorf("读取迁移脚本 %s: %w", name, err)
		}
		if err := ex.ExecScript(ctx, string(data)); err != nil {
			return fmt.Errorf("执行迁移脚本 %s: %w", name, err)
		}
		if logf != nil {
			logf("[migrate] applied %s", name)
		}
	}
	return nil
}
