// Package sqlfs 内嵌 sql/*.sql 迁移脚本。
// go:embed 只能引用包目录内的文件，所以本文件放在 sql/ 下；按文件名排序即执行顺序。
package sqlfs

import "embed"

// Files 包含 001_schema.sql … 007_log_msg_ts.sql。
//
//go:embed *.sql
var Files embed.FS
