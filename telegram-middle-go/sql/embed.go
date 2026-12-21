// Package sqlfs 内嵌 sql/*.sql 迁移脚本。
// go:embed 只能引用包目录内的文件，所以本文件放在 sql/ 下；按文件名排序即执行顺序。
package sqlfs

import "embed"

// Files 包含 001_schema.sql … 006_admin.sql（与 TS 版共用同一套 SQL，原样复用）。
//
//go:embed *.sql
var Files embed.FS
