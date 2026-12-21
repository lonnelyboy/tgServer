// Package scenariopacks 内嵌场景包目录（默认 PACK=pix），使 opsbot-server 单二进制可独立运行。
// 设置 PACK_DIR 时改用磁盘目录，便于不重新编译就更换/调整场景包。
package scenariopacks

import "embed"

// FS 内嵌 scenario-packs/pix/**（pack.yaml、config.json、decision_table.yaml、templates.yaml、prompt/）。
//
//go:embed pix
var FS embed.FS
