# 管理后台前端（web/）

Telegram 客服中间服务器（巴西 PIX 业务群）的管理后台，Vue 3 + TypeScript + Vite + Element Plus + Vue Router + Pinia + axios。
设计文档：`docs/05-管理后台方案.md`（本目录实现其 §8 的 P0 + P1 页面）。

## 开发

```bash
cd web
npm install --registry=https://registry.npmmirror.com   # 默认 registry 慢时用镜像
npm run dev                                              # http://127.0.0.1:5173/admin/
```

- Node 版本：v24（本机在 `/d/tools/nodejs`，构建时若 PATH 里没有，可 `export PATH="/d/tools/nodejs:$PATH"`）。
- dev server 端口 5173，访问 `http://127.0.0.1:5173/admin/`。
- `/v1` 由 Vite 代理到 `http://127.0.0.1:8080`（含 WebSocket），需先启动后端（Go：`server dev`）。
- 登录使用 `ADMIN_TOKEN`，`POST /v1/admin/login` 成功后服务端下发 HttpOnly 会话 cookie（12 小时）。

## 构建

```bash
npm run build      # 先清理 ../internal/web/dist，再 vite build 输出到该目录
npm run preview    # 本地预览产物（需自行把 /v1 代理到后端，或直接用后端托管）
npm run typecheck  # vue-tsc --noEmit
npm run test       # vitest run（tests/ 下的单测）
```

- 产物：`internal/web/dist/index.html` + `internal/web/dist/assets/*`（`base: '/admin/'`，带 hash 的文件名可长期缓存）。
- Go 侧通过 `internal/web/embed.go` 的 `embed.FS` 内嵌，`/admin/` 托管、`/admin/assets/*` immutable，其余 `/admin/*` 回退到 `index.html`（history 路由刷新不 404）。
- 因为 `outDir` 位于项目根之外，Vite 不会自动清空它；`npm run build` 会先执行 `scripts/clean-dist.mjs` 删除旧的 `../internal/web/dist`，避免上一轮旧 hash 文件残留。

## 目录说明

```
web/
  index.html                  入口 HTML（#app，lang=zh-CN）
  vite.config.ts              base '/admin/'、outDir ../internal/web/dist、/v1 代理、Element Plus 按需自动引入
  vitest.config.ts            单测配置（jsdom + vue 插件 + inline element-plus）
  tsconfig.json               strict、noUnusedLocals/Parameters、paths @/* → src/*
  scripts/clean-dist.mjs      构建前清理 ../internal/web/dist
  src/
    main.ts                   入口：Pinia → Router（含守卫）→ 注册 401 处理器 → 挂载
    App.vue                   el-config-provider（zh-cn）+ router-view
    env.d.ts                  vite 类型 + RouteMeta（public / title）扩展
    api/
      http.ts                 axios 实例 / 拦截器 / ApiError / 错误提取 / cleanParams
      admin.ts                每个管理接口一个请求函数（集中定义，便于与后端契约对齐）
    types/admin.ts            全部请求/响应类型（§5.3 新接口 snake_case；§5.1 旧接口沿用 Go views.go 形状）
    stores/
      auth.ts                 登录态（GET /v1/admin/me、login、logout、并发去重）
      status.ts               顶栏共享状态：紧急开关、在线账号数
    router/
      guard.ts                鉴权守卫（可注入 auth，便于单测）+ sanitizeRedirect
      index.ts                路由表（/login、/dashboard、/accounts、/groups、/settings/*、/tickets、/logs、/outbound、/audit、/system）
    layouts/AdminLayout.vue   侧边菜单 + 顶栏（紧急开关徽标 / 在线账号 / 当前时间 / 退出）
    composables/usePolling.ts 10s 轮询：页面隐藏时暂停、不可见时跳过、卸载时清理
    components/
      JsonBlock.vue           JSON 只读块（<pre>{{ }}</pre>，绝不 v-html）
      TagInput.vue            字符串数组编辑器（回车/逗号/换行批量添加、可删除）
      StatusTag.vue           枚举值 → 中文标签（账号/日志/下行/tier/触发模式/模板来源）
      PageHeader.vue          页面标题 + 右侧操作区
    utils/
      format.ts               时间（本地时区）、截断、数字、随机 hex token、chat_id 解析、prettyJson
      clipboard.ts            复制到剪贴板（clipboard API + execCommand 降级）
    styles/index.css          全局样式（最小宽度 1280px、表格紧凑、pre 块等）
    views/
      Login.vue               登录（password 输入，401/429/503 文案）
      Dashboard.vue           总览（统计卡 / 近 1h 处理结果 / 最近失败下行 / 最新未解决工单）
      Accounts.vue            账号（列表轮询、新建、编辑、签发/重置 token 弹窗只显示一次）
      Groups.vue              群管理（列表、行内 switch 全量 PUT + 失败回滚、新建、编辑抽屉）
      Tickets.vue             工单（未解决/已解决 tab、标记解决、查看日志、详情抽屉）
      Logs.vue                消息日志（多条件筛选、默认近 24h、行展开 AI 原文）
      Outbound.vue            下行队列（筛选、payload 展开、FAILED 重试 / DISPATCHED 释放租约）
      Audit.vue               审计（分页、detail 展开）
      System.vue              系统（紧急开关二次确认、调度 tick、版本信息）
      settings/
        SettingsLayout.vue    配置中心 5 个 tab 的框架
        Rates.vue             汇率（NORMAL / VIP，MANUAL / BOT）
        Fees.vue              费率（代收 / 代付）
        VipGroups.vue         VIP 群（批量添加、删除）
        KeywordGroups.vue     通道关键词（编辑弹窗：关键词、预设有序列表、生效话术、立即生效）
        Templates.vue         话术模板（列表、查看、编辑覆盖、恢复默认）
  tests/                      vitest 单测（format / http 错误处理 / 路由守卫 / 页面冒烟）
  README.md                   本文件
```

## 页面与接口对照

| 页面 | 路由 | 主要接口 |
|---|---|---|
| 登录 | `/login` | `POST /v1/admin/login`、`GET /v1/admin/me`（守卫）、`POST /v1/admin/logout`（顶栏退出） |
| 总览 | `/dashboard` | `GET /v1/admin/overview`（10s 轮询）、`GET /v1/admin/outbound?state=FAILED`、`GET /v1/admin/tickets?resolved=false` |
| 账号管理 | `/accounts` | `GET/POST /v1/admin/accounts`、`PATCH /v1/admin/accounts/:accountId`、`PUT /v1/admin/gateway/accounts/:accountId/token` |
| 群管理 | `/groups` | `GET /v1/admin/groups`、`GET/POST /v1/admin/groups`、`PUT /v1/admin/groups/:chatId` |
| 配置中心-汇率 | `/settings/rates` | `GET/PUT /v1/admin/rates` |
| 配置中心-费率 | `/settings/fees` | `GET/PUT /v1/admin/fees` |
| 配置中心-VIP 群 | `/settings/vip-groups` | `GET/POST /v1/admin/vip-groups`、`DELETE /v1/admin/vip-groups/:chatId` |
| 配置中心-通道关键词 | `/settings/keyword-groups` | `GET /v1/admin/keyword-groups`、`GET/PUT /v1/admin/keyword-groups/:key`、`POST /v1/admin/keyword-groups/:key/activate` |
| 配置中心-话术模板 | `/settings/templates` | `GET /v1/admin/reply-templates`、`GET/PUT /v1/admin/reply-templates/:key`、`DELETE /v1/admin/reply-templates/:key`（P2 可选，未实现时提示） |
| 工单 | `/tickets` | `GET /v1/admin/tickets`、`POST /v1/admin/tickets/:ticketId/resolve` |
| 消息日志 | `/logs` | `GET /v1/admin/logs` |
| 下行队列 | `/outbound` | `GET /v1/admin/outbound`、`POST /v1/admin/outbound/:key/retry` |
| 审计 | `/audit` | `GET /v1/admin/audit` |
| 系统 | `/system` | `POST /v1/admin/kill-switch`、`POST /v1/admin/scheduler/tick`、`GET /v1/admin/settings/meta`、`GET /v1/health` |

## 约定与注意

- 未登录访问任意页面 → 跳 `/login?redirect=...`；cookie 过期（任意接口 401）→ 清本地状态并跳登录。
- axios：`baseURL: '/v1'`、`withCredentials: true`，每个请求都带 `X-Requested-With: XMLHttpRequest`（cookie 鉴权写请求的 CSRF 校验要求）。
- 错误响应 `{error, message}` 统一由拦截器提取并 `ElMessage.error`；登录请求与部分主动处理的接口设 `silent` / `skipUnauthorizedHandler`。
- 所有写操作都在请求体里带 `actor: 'admin'`。
- 前端不存 token：`ADMIN_TOKEN` 只在登录请求体出现一次，之后靠 HttpOnly cookie。
- `user_text`、`bot_reply_text`、`ai_raw_json` 等都用文本节点渲染（`{{ }}` / `<pre>{{ }}</pre>`），全项目不使用 `v-html`。
- 轮询（总览 / 账号）只在 `document.visibilityState === 'visible'` 时进行，切路由/卸载时清理定时器。
- `ElMessage` / `ElMessageBox` 是显式 import 的 JS API，其样式需手动引入（`api/http.ts` 引入 message 样式，`main.ts` 引入 message-box 样式）；其余组件由 Element Plus 按需解析自动引入样式。

## 依赖版本（package.json）

- 运行时：`vue ^3.5.47`、`vue-router ^4.6.5`、`pinia ^3.0.4`、`element-plus ^2.14.9`、`@element-plus/icons-vue ^2.3.2`、`axios ^1.22.0`
- 开发：`vite ^7.3.8`、`@vitejs/plugin-vue ^6.1.1`、`typescript ~5.9.3`、`vue-tsc ^3.4.2`、`unplugin-auto-import ^21.1.0`、`unplugin-vue-components ^32.1.0`、`vitest ^4.1.12`、`jsdom ^27.4.0`、`@vue/test-utils ^2.6.0`、`@types/node ^24.19.5`
- 未使用 ECharts（总览近 1h 处理结果为表格 + 进度条，按文档 P0 可接受、P2 再上图表）。

## 对 docs/05 契约的假设

- `GET /v1/admin/login` 的 401/429/503 文案按 `docs/05 §3.1` 前端映射（同时兼容后端 `message` 字段）。
- §5.1 旧接口（`rates` / `fees` / `keyword-groups`）响应沿用 Go `views.go` 的 camelCase 字段（`updatedBy`/`updatedAt`/`collectPct`/`payoutPct`/`groupKey`/`activeReplyText`/`presets[].label,text,sort`），请求体仍用 snake_case（`scope/rate/mode`、`collect_pct/payout_pct`、`keywords/presets/active_reply_text`）。
- `settings/meta` 的 `audit` 项沿用 `views.go` 的 camelCase（`createdAt` 等）；`GET /v1/admin/audit` 新接口为 snake_case（`created_at`）。页面已分别处理。
- `GET /v1/admin/tickets` 的 `resolved` 由页面固定传 `false`（未解决 tab）或 `true`（已解决 tab）；`reason` 与 `chat_id` 为空时不传。
- 话术模板「恢复默认」`DELETE /v1/admin/reply-templates/:key` 为文档 §8 P2 的可选接口，当前 Go 路由未注册；前端保留按钮并在 404/405 时提示“后端未提供该接口”。
- 群策略 PUT 请求体为全量策略字段（不含 `chat_id`、`policy_version`；`policy_version` 由服务端自增），与 Go `admin_groups.go` 一致；行内 switch 用整行对象复制后改字段再 PUT，失败时回滚本地行。
- `tier_used` 在页面中兼容 `L0/L1/L2_TEXT/L2_VISION` 以及实际日志中可能出现的 `QUICK`。
- `/v1/health` 的 `build` 字段为可选（文档说“新增 build 字段可选”），未返回时页面显示占位。
