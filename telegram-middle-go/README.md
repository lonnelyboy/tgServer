# telegram-cs-go

Telegram 群客服自动化框架的 **Go 版中间 server**（TS 版 `telegram-cs-framework` 的重写目标）。
框架只做中间层：不登录 Telegram、不用 Bot API；外部转发端通过网关（WS 主通道 / HTTP 兜底）收发事件与出站消息。

方案文档：`../telegram-cs-framework/docs/04-Go重写方案.md`（Go 重写）、`../telegram-cs-framework/docs/05-管理后台方案.md`（前端）。

## 当前进度

| 阶段 | 状态 | 说明 |
|---|---|---|
| M0 骨架 | ✅ 完成 | config / migrate / repo（pg + memory）/ scenario 加载 / domain / `/v1/health` + 鉴权中间件 / 入口子命令 + 单测 |
| M1 core | ✅ 完成 | 11 个 core 模块全量移植 + 场景包 `decision_table.yaml` 加载 + `cmd/parity` 对拍（344 用例 0 差异） |
| M2 services | ✅ 已完成 | settings / quickRouter / intake（同群 FIFO）/ outbound / scheduler + 旧 HTTP 路由与 admin 设置接口 |
| M3 gateway | ✅ 完成 | 协议 v1：WS `/v1/gateway/ws` + HTTP 兜底 + hub + 每账号 token + 在线状态 + 参考转发端 `pkg/forwarder`（TS 客户端 ↔ Go 服务端互通通过） |
| M4 ai/worker | ✅ 完成 | AI 网关（Ollama / OpenAI 兼容）+ OCR（tesseract CLI）+ 图片 worker + Redis 总线 + PG 图片缓存；`dev` = api + scheduler + worker |
| M5 管理 API + 前端 | ✅ 完成 | `docs/05` 新增管理 API（登录 cookie / 总览 / 账号 / 群策略 / 工单 / 日志 / 下行 / 审计）+ 内嵌 Vue 3 前端（`/admin/`） |
| M6 对拍/切换 | ⏳ 待开始 | 对拍 0 差异、双向互通已通过；影子并行 / 压测 / 切换需真实 PG / Redis / 线上流量 |

## 环境

- Go 依赖要求 `go >= 1.26.0`（见 `go.mod`）。
- 本机工具链：`D:\tools\go1.27\bin\go.exe`（go1.27.4），无需另装。Git Bash 下先：

```bash
export PATH="/d/tools/go1.27/bin:$PATH"
```

- GOPROXY：`https://goproxy.cn,direct`（依赖已在 `go.sum` 固化）。

## 常用命令

```bash
cd "D:/临时文件/telegram-cs-go"

go vet ./...
go build ./...
go test ./...

# 本地起 API（未配置 DATABASE_URL 时用内存仓储并打印告警，重启数据丢失）
go run ./cmd/server dev
# → [api] listening on http://0.0.0.0:8080 pack=pix@3.0.0 repo=memory
curl http://127.0.0.1:8080/v1/health
# → {"ok":true,"name":"telegram-cs-go","version":"3.0.0","pack":"pix","kill_switch":false}

# 用 PostgreSQL（先建库，再执行内嵌 sql/001~006）
DATABASE_URL="postgres://user:pass@127.0.0.1:5432/telegram_cs" go run ./cmd/server migrate
DATABASE_URL="postgres://user:pass@127.0.0.1:5432/telegram_cs" go run ./cmd/server api

# PostgreSQL 集成测试（未设置 TEST_DATABASE_URL 时自动跳过；会执行迁移并使用独立测试键，结束清理）
TEST_DATABASE_URL="postgres://user:pass@127.0.0.1:5432/telegram_cs_test" go test ./internal/repo -run TestPgIntegration -v

# 构建单二进制
go build -o opsbot-server.exe ./cmd/server

# TS/Go 纯函数对拍：Go 侧输出 → 与 TS 侧输出逐行 diff，必须为空
go run ./cmd/parity -fixtures fixtures/parity/cases.json > /tmp/parity_go.jsonl
# TS 侧（在 TS 仓库 D:/临时文件/telegram-cs-framework）
#   node scripts/parity.ts "D:/临时文件/telegram-cs-go/fixtures/parity/cases.json" > /tmp/parity_ts.jsonl
diff /tmp/parity_go.jsonl /tmp/parity_ts.jsonl && echo PARITY_OK

# 重新生成对拍用例（改了 gen-cases.mjs 后）
node fixtures/parity/gen-cases.mjs

# 前端（管理后台 /admin/）：类型检查 + 构建（产物输出到 internal/web/dist，再 go build 即内嵌）
cd web && npm install && npx vue-tsc --noEmit && npm run build && cd ..

# 跨实现互通（TS 客户端 → Go 服务端）
HOST=127.0.0.1 PORT=18080 ADMIN_TOKEN=adm-secret API_TOKEN=api-secret ./opsbot-server.exe api &
cd ../telegram-cs-framework && node scripts/interop-go.ts        # → INTEROP_OK
# 反向（Go 客户端 → TS 服务端）
node scripts/interop-ts-server.ts 18082 &                       # → TS_SERVER_READY
./cmd/forwarder-demo -url http://127.0.0.1:18082 -account acc1 -token tok-acc1
# Redis 总线测试（未设置 TEST_REDIS_URL 时自动跳过）
TEST_REDIS_URL="redis://127.0.0.1:6379/0" go test ./internal/bus -v
```

子命令：`opsbot-server <migrate|api|scheduler|worker|dev>`

| 子命令 | 现状 |
|---|---|
| `migrate` | 需 `DATABASE_URL`；按文件名顺序执行内嵌 `sql/*.sql`（幂等） |
| `api` | 启动 HTTP 服务：`/v1/health`、网关（`/v1/gateway/ws` + `/v1/gateway/{accountId}/*`）、旧路由（`/v1/events/message`、`/v1/outbound/*`、`/v1/media/*`、`/v1/shards/*`）、管理 API（`/v1/admin/*`）与管理后台页面（`/admin/`）；无 `DATABASE_URL` 用内存仓储 |
| `dev` | api + scheduler + worker 同进程（小规模/演示） |
| `scheduler` | 按 `SCHEDULER_INTERVAL_MS` 循环 tick：超时转人工 / 异常话术 / 回收过期下行租约 |
| `worker` | 按 `WORKER_INTERVAL_MS` 循环 tick：L1/L2 图片流水线（OCR/VLM → 自动发令） |

## 目录结构

```
cmd/server/            入口 run()：migrate / api / scheduler / worker / dev
cmd/parity/            TS/Go 纯函数对拍（Go 侧）：读 fixtures/parity/cases.json 输出规范化 JSON 行
cmd/forwarder-demo/    参考转发端演示程序（stdin 假 Transport；不含任何登录 Telegram 的代码）
pkg/forwarder/         参考转发端客户端（可被外部转发端项目 import）：WS 连接 / 重连 / 重发 / 去重 / 心跳 / ack
internal/
  domain/              数据 DTO、枚举、默认策略、JSON 时间格式、克隆工具、管理端行类型（admin.go）
  core/                场景包配置结构 + NormalizeKeyword + 11 个纯函数模块：
                       util（JS 语义辅助）/ orderNo / eid / replyParser / replyRenderer /
                       rateParser / payoutReceipt / quickIntent / guardrails / stateMachine /
                       expression / decision（裁决表解析 + 裁决引擎 + 话术渲染）
  config/              环境变量解析 + .env 加载
  scenario/            场景包加载（LoadDir / LoadFS，含 decision_table.yaml）与默认设置
  repo/                Repository 接口 + memory 实现 + pgx 实现（+ PG 集成测试）
  migrate/             内嵌 SQL 顺序执行
  service/             contract（共享契约）/ settings / quick_router / intake / outbound / scheduler
  gateway/             网关：protocol / auth / presence / hub / ws / http_routes / admin_routes
  worker/              图片流水线（OCR/VLM → 自动发令 / 追问 / 转人工 / 影子）
  ai/                  AI 网关（门禁 + 护栏 + 熔断）/ ollama / openai 兼容 / ocr（tesseract CLI）
  bus/                 Redis 总线（settings:changed:{tenant}、gateway:outbound:{accountId}）
  media/               图片缓存接口 + 内存实现 + PG 实现（tg_media_cache）
  api/                 net/http 路由、鉴权、recover、JSON 错误；legacy.go 旧路由、admin.go 设置接口、
                       admin_*.go 管理后台 API（登录 / 总览 / 账号 / 群策略 / 工单 / 日志 / 下行 / 审计）
  web/                 内嵌前端产物（embed.go）+ 静态托管 handler（/admin/）
web/                   Vue 3 + Element Plus 管理后台源码（npm run build → internal/web/dist）
fixtures/parity/       对拍用例 cases.json（344 条）+ 生成器 gen-cases.mjs
sql/                   sql/001~006.sql + embed.go（package sqlfs）
scenario-packs/        pix 场景包 + embed.go（package scenariopacks）
```

TS 侧脚本位于 `../telegram-cs-framework/scripts/`（由 Node 24 原生运行 TS）：
- `parity.ts`：纯函数对拍；
- `interop-go.ts`：TS 转发端客户端连 Go 服务端（跨实现互通）；
- `interop-ts-server.ts`：起 TS 服务端（带默认群策略），供 Go `cmd/forwarder-demo` 连。

## 部署（Docker）

```bash
cp .env.example .env        # 改 ADMIN_TOKEN / API_TOKEN / 密码
docker compose up -d --build
# → api: http://<host>:8080/v1/health ，管理后台: http://<host>:8080/admin/
# compose 内含 postgres 16 + redis 7 + api（启动前自动 migrate）+ scheduler + worker；--profile ai 可起 ollama
```

`Dockerfile` 三阶段：node 24 构建 `web/` → golang 1.26 编译 `opsbot-server`（内嵌前端 / sql / 场景包）→ `alpine` 运行镜像（含 `tesseract-ocr`，不需要可删）。本地无 Docker 环境，未实跑镜像构建。

## 环境变量

与 TS 版同名同默认值（`PORT=8080`、`HOST=0.0.0.0`、`PACK=pix`、`PACK_DIR`（空 = 用内嵌场景包）、`DATABASE_URL`、`REDIS_URL`、`ADMIN_TOKEN`、`API_TOKEN`、`GATEWAY_POLL_INTERVAL_MS=500`、`GATEWAY_PING_INTERVAL_MS=15000`、`SCHEDULER_INTERVAL_MS=3000`、`WORKER_INTERVAL_MS=1000`、`OCR_LANG=eng`、`AI_PROVIDER=ollama`、`OLLAMA_URL`、`OLLAMA_MODEL`、`OLLAMA_TIMEOUT_MS=20000`、`AI_BASE_URL`、`AI_MODEL`、`AI_API_KEY`、`AI_TIMEOUT_MS`），并新增：

| 变量 | 默认 | 说明 |
|---|---|---|
| `ADMIN_SESSION_SECRET` | 空 | 前端登录 cookie 签名密钥（缺省由 `ADMIN_TOKEN` 派生） |
| `ADMIN_COOKIE_SECURE` | `0` | HTTPS 部署置 `1` |
| `LOG_LEVEL` | `info` | 日志级别 |
| `PACK_DIR` | 空 | 指定磁盘场景包目录，覆盖内嵌包 |
| `WEB_DIR` | 空 | 指定磁盘前端产物目录，覆盖内嵌的 `internal/web/dist` |

鉴权规则：`/v1/health`、`/admin/*`（管理后台页面）、`/v1/admin/login` 公开；`/v1/gateway*` 跳过全局鉴权（网关自己做每账号 token，全局 `API_TOKEN` 兜底）；其余 `/v1/admin*` 接受有效登录 cookie 或 `ADMIN_TOKEN`（`x-admin-token` 或 `Authorization: Bearer`）——cookie 鉴权的非 GET 必须带 `X-Requested-With: XMLHttpRequest`；`ADMIN_TOKEN` 与 `ADMIN_SESSION_SECRET` 都为空时管理接口仅允许 127.0.0.1/::1 来源；其余 `/v1/*` 需 `API_TOKEN`。token 为空表示不校验。未匹配路由返回 JSON `{"error":"not_found","message":"Route ... not found"}`。

## 与 TS 版的有意偏差

1. `/v1/health` 的 `name` 为 `telegram-cs-go`（TS 为 `telegram-cs-framework`）。
2. `GATEWAY_POLL_INTERVAL_MS=0` 视为禁用轮询（TS 会回落为 500）。
3. `InsertTicket` 同时写入 `chat_title`；`ListAudit` 返回克隆后的 `detail`。
4. 内存仓储不实现 TS 中未使用的 `onCmdSent / onAskSent / onCmdFailed` 回调。
5. 新增 `ADMIN_SESSION_SECRET` / `ADMIN_COOKIE_SECURE` / `LOG_LEVEL` / `PACK_DIR` / `WEB_DIR`。
6. service 方法带 `ctx`、返回 `error`；设置读取拆为 `Get` / `GetForce`（返回深拷贝）。
7. OCR 调本机 `tesseract` CLI（TS 用 tesseract.js）；未知 `AI_PROVIDER` 直接报错（TS 回落 Ollama）。
8. 网关真正实现 pong 超时断开（TS 声明未用）；参考转发端在 `pkg/forwarder`（TS 为 `src/gateway/forwarderClient.ts`）。
9. 管理后台为 Go 版新增（`docs/05`）；会话 cookie 密钥由 `ADMIN_TOKEN` 派生，改 token 即失效；未配置 token 时管理接口仅限本机来源。
10. 旧兼容 HTTP 路由（`/v1/events/message`、`/v1/outbound/*`、`/v1/media/*`、`/v1/shards/*`）仅保留一个过渡版本。

## 已知限制

- 开发机无 PostgreSQL / Redis / tesseract：`internal/repo/pg.go`、`pg_admin.go`、`pg_integration_test.go`、`internal/media/pg.go` 仅通过编译与 `go vet`；Redis 真实 pub/sub 测试需 `TEST_REDIS_URL`；tesseract 真实调用测试未装时 skip。需在有 PG 16 / Redis 的环境实跑才算验证。
- 无 gcc，`-race` 竞态检测未跑（并发路径靠重复运行 `-count=5` 验证）。
- M6（影子并行 / 压测 / 切换）未开始。
- Windows 下 `go test ./...` 偶发 `go: unlinkat ... .test.exe: The process cannot access the file` 清理告警（测试二进制被占用），所有包均为 `ok`，重跑即消失，不是用例失败。
