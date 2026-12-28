# HTTP API 参考

面向脚本与管理端二次开发的接口速查。接口以实现为准（路由分发见 `internal/app/server.go`、`api.go`、`api_admin.go`、`runtime.go`），本文档只覆盖稳定约定与主要入口，不逐字段列出所有响应结构；完整响应类型可参考 `web/admin/src/types.ts` 与 `internal/app` 中的结构体。

## 通用约定

- **Base URL**：管理器接口挂载在 `/api/v1` 下；游戏运行时接口挂载在游戏源（`<key>.<game-base-domain>` 或 `/play/<key>/`）的 `/_rmo/api/` 下。
- **请求体**：除文件上传/下载外均为 JSON（`Content-Type: application/json`），请求体上限 1 MiB（`readJSON` 使用 `io.LimitReader`）；存档和快照导入有各自更大的上限。
- **响应**：JSON 响应为 `application/json; charset=utf-8`；所有 `/api/v1/*` 响应带 `Cache-Control: no-store`。
- **登录态**：管理器接口通过 `rmo_session` Cookie（`HttpOnly`、`SameSite=Lax`、`Path=/`）认证；也可在请求头携带 `Authorization: Bearer rmo_pat_…` 个人访问令牌（按 `read` / `write` / `admin` 权限范围校验，详见 `/api/v1/me/tokens`；令牌不能调用令牌管理、登录设备、修改密码、TOTP 与退出接口）。游戏运行时通过 `_rmo_rt` Cookie（仅对对应游戏子域、或路径模式下的该游戏前缀生效）认证。
- **权限**：`/api/v1/me/*`、`/api/v1/games/*` 需要登录用户并受游戏访问权限约束；`/api/v1/admin/*` 需要管理员角色（`role=admin`）。具体接口可能还有额外限制（例如禁用用户的运行会话会被立即终止）。
- **写操作与 CSRF**：浏览器发起的写请求会校验 `Origin` 与 `Host` 一致；没有 `Origin` 头的非浏览器客户端（curl、脚本）不受影响。同一规则也适用于运行时 API 的写操作（`heartbeat`、`events` 等）。
- **错误格式**：`{"error": "人类可读消息", "code": "错误码"}`。设置了 `code` 的错误便于客户端分支判断；设置了 `Accept-Language: en*` 时，内置错误消息会返回英文翻译（见 `errors_i18n.go`）。
- **常见状态码**：`400` 参数/请求格式错误，`401` 未登录或会话失效，`403` 无权限 / 跨站请求 / 账号禁用，`404` 资源不存在，`405` 方法不支持，`409` 冲突（例如 `SAVE_CONFLICT` 版本冲突、快照数量上限），`413` 超出配额/大小限制，`429` 登录失败次数过多（响应带 `Retry-After` 秒数）。
- **登录限流**：`POST /api/v1/login` 与 `POST /api/v1/login/totp` 失败会按来源 IP 和账号两个维度累计，达到 `-login-max-fails` 后临时锁定。被锁定时返回 `429`。

## 系统与账号

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/status` | 初始化/登录页状态：`needs_setup`、当前用户、是否开放注册、是否需邀请码、密码最小长度、`version`、`commit`、`build_time` |
| POST | `/api/v1/setup` | 首次初始化管理员（仅当尚无用户时可用） |
| POST | `/api/v1/login` | 密码登录；启用 TOTP 时返回 `{totp_required: true, challenge}` 而不设置会话 Cookie |
| POST | `/api/v1/login/totp` | 提交 TOTP 验证码或一次性恢复码完成登录 |
| POST | `/api/v1/logout` | 退出当前管理器会话 |
| POST | `/api/v1/register` | 开放注册（受配置与邀请码控制） |
| GET | `/api/v1/me` | 当前用户信息 |
| GET / PATCH | `/api/v1/me/profile` | 读取当前用户信息 / 更新个人简介（`{bio}`，最多 500 字符，仅会话可用） |
| GET | `/api/v1/users/{id}/profile` | 查看用户资料：简介、游玩统计、成就、游玩过的游戏与评价（普通用户只能看到自己可访问的游戏，禁用用户对其他用户不可见） |
| POST | `/api/v1/me/password` | 修改密码，并吊销其他管理器会话与全部游戏运行会话 |
| GET / DELETE | `/api/v1/me/sessions`、`/api/v1/me/sessions/{id}` | 列出 / 注销自己的登录设备 |
| GET / POST | `/api/v1/me/tokens` | 列出 / 创建个人访问令牌（创建时返回一次完整令牌；请求体 `name`、`scopes`、`expires_in_days`） |
| DELETE | `/api/v1/me/tokens/{id}` | 撤销自己的访问令牌 |
| GET | `/api/v1/me/storage` | 当前用户存储用量明细 |
| POST | `/api/v1/me/totp/setup` | 生成 TOTP 密钥与恢复码（尚未启用） |
| POST | `/api/v1/me/totp/enable` | 校验验证码后启用 TOTP |
| POST | `/api/v1/me/totp/disable` | 校验当前密码后关闭 TOTP |
| GET | `/api/v1/stats/playtime?days=` | 当前用户按天游玩统计（含已评估的个人成就列表 `achievements`） |
| GET | `/api/v1/me/achievements` | 当前用户个人成就评估结果（`id`、`progress`、`target`、`unit`、`unlocked`、`unlocked_at`） |
| GET | `/api/v1/announcements` | 当前有效的站点公告（最多 5 条） |

## 游戏库与游戏详情

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/games` | 当前用户可见的游戏列表（含收藏、游玩时长、存档数、评分聚合等） |
| GET | `/api/v1/games/{id}` | 游戏详情（普通用户不会返回 `root_path` / `web_root`） |
| PATCH | `/api/v1/games/{id}` | 管理员编辑游戏信息（名称、简介、标签、本地化标签、启用状态等） |
| POST | `/api/v1/games/{id}/favorite` | 切换收藏状态，返回 `{favorite}` |
| PUT / POST | `/api/v1/games/{id}/progress` | 设置个人游玩/通关状态：`{status}` 可为 `want` / `playing` / `completed` / `dropped` 或空字符串清除；返回 `status`、`status_updated_at`（通关时含 `completed_at`） |
| GET | `/api/v1/games/{id}/gallery/{imageId}` | 读取游戏截图原图（需游戏访问权限） |
| GET | `/api/v1/games/{id}/icon` | 游戏图标：优先自定义封面，其次游戏目录图标；支持 ETag / 304 |
| POST / PUT / DELETE | `/api/v1/games/{id}/review` | 创建 / 更新 / 删除当前用户对游戏的评分评价 |
| GET | `/api/v1/games/{id}/reviews` | 评价列表与统计 |
| GET / PATCH | `/api/v1/games/{id}/dlsite` | 读取 / 保存游戏 DLsite 来源信息 |
| POST | `/launch/{id}` | 生成一次性启动票据并跳转（或重定向）到游戏源 |

## 存档与快照（当前用户）

存档文件列表与写入主要在运行时 API 中完成；管理器端提供管理、导入导出与历史/快照操作。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET / POST | `/api/v1/games/{id}/saves` | 列出当前用户存档 / 上传 zip 导入存档（受单文件与 128 MiB 总大小上限约束） |
| GET | `/api/v1/games/{id}/saves/export?ids=` | 导出指定存档为 zip |
| POST | `/api/v1/games/{id}/saves/batch-delete` | 批量删除存档 |
| DELETE | `/api/v1/games/{id}/saves/{sid}` | 软删除单个存档（保留历史版本） |
| GET | `/api/v1/games/{id}/saves/{sid}/inspect` | 解码查看存档内容（JsonEx 返回结构化 `document`，否则只读文本/十六进制预览） |
| POST | `/api/v1/games/{id}/saves/{sid}/edit` | 轻量编辑 JsonEx 存档标量字段（`{path, value, version}`，版本不匹配返回 409，生成新版本并保留历史） |
| GET | `/api/v1/games/{id}/saves/{sid}/download` | 下载当前存档内容 |
| GET | `/api/v1/games/{id}/saves/{sid}/revisions` | 历史版本列表 |
| GET | `/api/v1/games/{id}/saves/{sid}/revisions/{version}/download` | 下载指定历史版本 |
| POST | `/api/v1/games/{id}/saves/{sid}/restore` | 恢复指定历史版本（`{version}`），生成新版本号 |
| GET | `/api/v1/games/{id}/saves/{sid}/diff?from=&to=` | 对比两个历史版本 |
| GET / POST | `/api/v1/games/{id}/snapshots` | 列出快照 / 创建整包快照（`{name?, note?}`） |
| POST | `/api/v1/games/{id}/snapshots/import` | 上传快照 zip 导入（multipart：`file`、可选 `name`/`note`） |
| POST | `/api/v1/games/{id}/snapshots/batch-delete` | 批量删除快照（锁定快照需 `force`） |
| GET | `/api/v1/games/{id}/snapshots/diff?from=&to=` | 对比两个快照 |
| PATCH / DELETE | `/api/v1/games/{id}/snapshots/{sid}` | 修改名称/备注/锁定 / 删除（锁定快照需 `force=1`） |
| POST | `/api/v1/games/{id}/snapshots/{sid}/restore` | 回滚到快照 |
| GET | `/api/v1/games/{id}/snapshots/{sid}/download` | 下载整包快照 zip |

## 管理端（`/api/v1/admin/*`，需要管理员）

账号与用户：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/admin/users` | 用户列表 |
| POST | `/api/v1/admin/users` | 新建用户 |
| POST | `/api/v1/admin/users/batch` | 批量修改禁用状态/角色/配额 |
| POST | `/api/v1/admin/users/import` | CSV 文本批量导入用户（全量校验，失败不写入） |
| PATCH / DELETE | `/api/v1/admin/users/{id}` | 修改角色、禁用、重置密码、重置 TOTP、配额 / 删除用户 |
| POST | `/api/v1/admin/users/{id}/logout` | 强制该用户所有设备下线 |
| GET | `/api/v1/admin/users/{id}/games` | 指定用户的游戏存档概览 |
| GET / DELETE / POST | `/api/v1/admin/users/{id}/games/{gid}/saves...`、`.../snapshots...` | 管理员查看/管理指定用户的存档与快照（复用用户端子路由形状） |

游戏、扫描与任务：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/admin/games/query` | 服务端分页/筛选/排序的游戏表格（`q`、`access`、`engine`、`storage`、`status`、`health`、`tag`、`sort`、`order`、`page`、`page_size`） |
| POST | `/api/v1/admin/games` | 登记本地/SMB/S3 游戏目录 |
| POST | `/api/v1/admin/games/batch` | 批量更新存档上限、禁用开关、内容检查等 |
| DELETE | `/api/v1/admin/games/{id}` | 默认软删除到回收站；`delete_files=1` 或 `purge=1` 时彻底删除 |
| GET | `/api/v1/admin/games/trash`、`POST /api/v1/admin/games/trash/batch` | 回收站列表、批量恢复/彻底删除 |
| POST | `/api/v1/admin/games/{id}/refresh` | 重新读取游戏元数据 |
| POST / DELETE | `/api/v1/admin/games/{id}/cover` | 上传自定义封面（multipart 字段 `cover` 或原始图片体，≤2 MB，PNG/JPEG/GIF/WebP）/ 移除封面 |
| GET / PUT | `/api/v1/admin/games/{id}/access` | 读取 / 设置游戏访问权限（公开、受限、分组） |
| GET | `/api/v1/admin/games/{id}/gallery` | 游戏截图画廊列表 |
| POST | `/api/v1/admin/games/{id}/gallery` | 上传截图（multipart `image`，可选 `caption`；也支持原始图片请求体） |
| PATCH / DELETE | `/api/v1/admin/games/{id}/gallery/{imageId}` | 修改截图说明 / 删除截图 |
| GET / PATCH | `/api/v1/admin/games/{id}/compat` | 读取/保存单游戏运行配置；GET 返回运行诊断聚合 `missing_modules`、插件脚本静态扫描 `static_requires`（`module`、`count`、`support`、`files`）与 `runtime_config` |
| GET | `/api/v1/admin/games/{id}/check-storage` | 检查游戏存储可用性 |
| POST | `/api/v1/admin/games/{id}/health` | 对单个游戏执行存储健康检查 |
| GET | `/api/v1/admin/games/{id}/stats` | 查看该游戏统计 |
| POST | `/api/v1/admin/games/health/check`、`/health/check/jobs` | 全量健康检查（同步 / 后台任务） |
| GET | `/api/v1/admin/games/{id}/events?level=&before_id=&limit=`、`DELETE .../events` | 运行诊断日志 / 清空日志 |
| POST | `/api/v1/admin/scan` | 扫描目录 / 共享 / 对象存储 |
| GET / PUT | `/api/v1/admin/scan/rules`、`/api/v1/admin/scan/ignores` | 扫描排除规则、忽略路径 |
| GET | `/api/v1/admin/scan/jobs`、`/api/v1/admin/scan/jobs/{id}` | 扫描后台任务状态 |
| POST | `/api/v1/admin/games/upload`、`/api/v1/admin/games/upload/init`、`/api/v1/admin/games/upload/sessions/{id}` | 直接上传游戏目录 / 分片上传会话 |
| POST | `/api/v1/admin/games/{id}/pack`、`/api/v1/admin/pack/jobs`、`GET /api/v1/admin/pack/jobs` | 转换为 `.rmopk` 与任务查询 |
| POST | `/api/v1/admin/games/{id}/replace-content`、`/import-local-saves` | 替换游戏内容包、导入原目录存档 |
| POST | `/api/v1/admin/games/{id}/upload-s3`、`/api/v1/admin/games/{id}/sources`、`/content` | 上传到 S3 并切换、游戏来源与内容备份管理 |
| GET | `/api/v1/admin/games/catalog/export`、`POST .../catalog/import` | 导出 / 导入游戏目录信息 |
| POST | `/api/v1/admin/metadata/fetch` | 抓取游戏元数据 |

存储、备份与运维：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/admin/storage-backends`、`POST .../storage-backends`、`PATCH/DELETE .../storage-backends/{id}`、`POST .../{id}/check` | S3 / SMB / 本地 / 远程存储节点后端增删改查与连接测试 |
| GET / PUT | `/api/v1/admin/storage-backends/primary` | 读取 / 设置主存储后端 |
| GET | `/api/v1/admin/storage-browse` | 浏览本地/主存储目录 |
| GET / POST | `/api/v1/admin/primary-storage...`、`/api/v1/admin/primary-cache...` | 主存储与主缓存管理 |
| GET | `/api/v1/admin/games/{id}/primary-cache` | 查看指定游戏的主缓存状态 |
| GET | `/api/v1/admin/dlsite-settings`、`PUT .../dlsite-settings` | DLsite 图片加载模式设置 |
| GET | `/api/v1/admin/overview` | 管理概览：计数、热门游戏、最近审计、备份状态 |
| GET | `/api/v1/admin/info` | 服务/版本/存储配置信息 |
| GET | `/api/v1/admin/audit?limit=&before_id=` | 审计日志（最新 5000 条内） |
| GET | `/api/v1/admin/events/stream?limit=&source=&game_id=&user_id=&q=&before_at=&before_source=&before_id=` | 合并审计日志与游戏运行诊断的事件流（支持来源/游戏/用户/关键词筛选与游标分页，返回 `events`、`has_more`、`next`） |
| GET | `/api/v1/admin/stats/playtime?days=` | 全站按天游玩统计 |
| GET | `/api/v1/admin/usage` | 存储用量报告：`totals`、按游戏/用户占用、`suggestions` 清理建议 |
| POST | `/api/v1/admin/usage/cleanup` | 执行清理动作：`{action}` 支持 `orphan_blobs`、`expired_uploads`，返回 `{ok, freed_bytes}` |
| POST | `/api/v1/admin/backup/verify` | 对最新自动备份执行隔离恢复演练校验，返回 `{ok, file, size, encrypted, users, games, save_files, error}` |
| GET | `/api/v1/admin/backup` | 下载在线备份（配置了备份加密密钥时自动加密） |
| POST | `/api/v1/admin/restore` | 上传备份恢复数据库（multipart，支持加密 `RMOBACKUP1` 与旧版明文备份） |
| GET | `/api/v1/admin/tasks`、`POST/DELETE /api/v1/admin/tasks/{id}` | 管理后台任务中心：列表、取消/清理 |
| GET | `/api/v1/admin/s3/stats` | S3 请求、字节与缓存统计 |
| GET / POST | `/api/v1/admin/groups`、`GET/PATCH/DELETE /api/v1/admin/groups/{id}` | 用户分组与分组内容管理 |
| GET / POST | `/api/v1/admin/announcements`、`PATCH/DELETE /api/v1/admin/announcements/{id}` | 站点公告管理（级别 `info|success|warning|error`） |

## 运行时 API（游戏源下的 `/_rmo/api/*`）

运行时使用 `_rmo_rt` Cookie（或启动包内的会话信息）认证；写操作校验同源。除 `heartbeat` / `events` 外均要求有效运行会话。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/_rmo/api/heartbeat` | 上报游玩心跳（`{hidden_seconds?}`），服务端按 ≤180 秒步长累计游玩时间 |
| POST | `/_rmo/api/events` | 上报运行诊断事件（`{level, message}` 或 `{events: [...]}`，单次最多 50 条，单条截断到 1500 字符） |
| GET | `/_rmo/api/files` | 列出当前用户 + 游戏的存档文件及元数据摘要 |
| GET / PUT|POST / DELETE | `/_rmo/api/files/{name}` | 读取 / 写入 / 删除单个存档文件；写入与删除必须携带 `X-RMO-Base-Version`，版本不匹配返回 `409 {"code":"SAVE_CONFLICT","version":...}` |
| GET | `/_rmo/api/assets?dir=` | 列出游戏资源目录（只读；隐藏路径、`save`、`_rmo` 不可见） |
| GET / POST | `/_rmo/api/storage` | 读取 / 应用插件存储变更（`{changes: [...]}`，受条目/总大小/单条大小上限约束） |
| GET / POST | `/_rmo/api/prefs`、`/_rmo/api/prefs/global` | 读取 / 保存每用户+游戏（或全局）运行时偏好 |
| POST | `/_rmo/api/uploads`、`/_rmo/api/uploads/{id}...` | 存档/资源分片上传会话 |

存档写入支持 `Content-Encoding: gzip` 或 `X-RMO-Encoding: gzip`，可选 `X-RMO-Reason` 记录来源（默认 `game`）；超过单文件上限返回 `413`，超过用户配额同样返回 `413`。完整同步协议（启动快照、版本号、tombstone、冲突处理）见 [`runtime.md`](runtime.md)。
