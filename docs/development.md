# 开发、目录结构与后续方向

## 目录结构

```text
.
├─ main.go / embed.go                  入口与 go:embed（注入管理端、运行时与内置作弊 UI）
├─ internal/
│  ├─ app/                             主应用包（业务源码与测试）
│  │  ├─ server.go / run.go / client_ip.go   入口、配置加载与校验、Host/路径路由、SPA 服务与客户端 IP 解析
│  │  ├─ store.go / store_postgres.go / store_auth.go / store_games.go / store_saves.go / store_events.go / store_archive_uploads.go   核心存储、数据库连接与按领域拆分的查询
│  │  ├─ migrations.go                            版本化数据库迁移（schema_migrations 表与有序迁移列表）
│  │  ├─ backup.go / backup_cross.go / store_settings.go   在线备份/恢复、自动备份、S3 异地备份与 PostgreSQL↔SQLite 导出导入
│  │  ├─ auth.go / totp.go / groups.go / admin_users.go   密码、登录/注册、Cookie、TOTP 两步验证、分组与管理员用户管理
│  │  ├─ games.go / games_scan.go / games_register.go / game_sources.go / game_tags.go / game_catalog.go / game_access.go   扫描、登记、元数据、标签、目录导入与访问权限
│  │  ├─ game_upload.go / game_upload_session.go / game_archive.go / game_pack.go / pack_*.go / game_download.go   压缩包上传/转换、.rmopk 构建与校验
│  │  ├─ game_storage.go / primary_storage.go / primary_cache*.go / primary_replace.go / s3*.go / smb.go   本地/SMB/S3/主存储抽象、缓存与上传切换
│  │  ├─ node_agent*.go / node_client.go / node_hub.go / remote_storage.go / remote_pack.go   远程存储节点（rmo node）、HTTP/WS 传输与节点侧打包回传
│  │  ├─ game_content.go / game_content_backups.go / game_health*.go / game_trash.go / game_scan_*.go   内容版本、健康检查、回收站与扫描任务
│  │  ├─ runtime.go / runtime_host.go / runtime_static.go / runtime_html.go / runtime_boot.go / runtime_prefs.go / uploads.go   运行时 API、静态代理、启动包、偏好与分片上传
│  │  ├─ api.go / api_saves.go / api_admin.go / admin_user_saves.go / admin_tasks.go / admin_game_query*.go   管理器与管理员 HTTP API
│  │  ├─ snapshots.go / snapshots_api.go / savediff.go / save_zip.go / saves_meta.go / batch_ops.go   存档快照、历史差异、导出导入与批量操作
│  │  ├─ reviews.go / announcements.go / overview.go / stats.go / usage.go / covers.go / dlsite_images.go / metadata.go   社区、统计、封面与元数据
│  │  ├─ secrets.go / compat.go / disk_guard.go / maintenance.go / audit.go   安全头、凭据加密、兼容策略、磁盘保护、维护任务、审计与错误本地化
│  │  ├─ observability.go / metrics.go   结构化日志、访问日志与 Prometheus 指标
│  │  └─ app_test.go 等 *_test.go                  Go 单元/集成测试与基准
│  ├─ apidoc/                                         HTTP API 操作目录与 OpenAPI/Markdown 生成
│  ├─ config / errmsg / httpcache / savepath / securityheaders / synccli / webassets / packfmt / savemeta / backupcrypto / otp / clientip / localpath / diskfree / quickack / singleflight / lrucache / ratelimit / gamequery / gamemeta
├─ web/
│  ├─ admin/                           Vue 3 + Element Plus 管理端
│  │  └─ public/                       manifest、Service Worker、PWA 图标
│  └─ runtime/                         TypeScript 运行时（esbuild → 单文件 IIFE）
├─ third_party/cheat-ui/               Git 子模块：Cheat UI 源码与构建产物来源
├─ scripts/
│  ├─ gen-openapi/main.go              由 internal/apidoc 生成 docs/openapi.json 与 docs/api.md
│  ├─ gen-icons.ps1                    重新生成 PWA 图标的脚本
│  ├─ build-cheat.mjs                  构建子模块作弊 UI 资源的脚本
│  └─ check-go-coverage.mjs            Go 覆盖率门槛检查脚本
├─ tests/e2e/                          Playwright-core 回归脚本（common.mjs 公共浏览器/登录/截图辅助，process.mjs 服务等待辅助）
├─ build.ps1                           Windows 一键构建脚本（子模块、依赖、typecheck/构建、测试、exe，注入版本元数据）
├─ build.sh                            POSIX 构建脚本（Linux / macOS / WSL / Git Bash，可交叉编译，注入版本元数据）
├─ docs/                               按主题拆分的文档（功能详情、配置/存储、运行时、部署升级、发布流程、测试、开发、API）
├─ .github/workflows/ci.yml            CI（Go 测试/race/覆盖率/静态检查、Windows 构建、前端检查与单测、合成 E2E）
├─ Dockerfile / .dockerignore          多阶段构建镜像（前端/运行时/作弊 UI + Go 二进制，非 root 运行，构建参数注入版本）
├─ compose.yaml / .env.example         Docker Compose 单实例部署示例与环境变量模板
├─ deploy/                             systemd 单元与 Caddy / Nginx 反向代理示例
└─ package.json                        根构建脚本（pnpm）
```

## 构建版本与发布

- `internal/app/version.go` 中的 `Version`、`Commit`、`BuildTime` 由构建脚本通过 `-ldflags -X` 注入；`rmo version` 与 `/api/v1/status`、`/healthz`、`/readyz`、`rmo_build_info` 都读取同一份构建信息。
- 本地构建用 `build.ps1` / `build.sh`；发布打包当前为手动流程。完整步骤与发版检查清单见 [`release.md`](release.md)，部署与升级见 [`operations.md`](operations.md)。

## HTTP API 文档与校验

`internal/apidoc/apidoc.go` 是 HTTP API 操作目录的单一数据源，`go run ./scripts/gen-openapi` 会生成 `docs/openapi.json`（OpenAPI 3.0）和 `docs/api.md` 的接口表格；请勿手工编辑这两个生成文件。`go test ./...` 会运行三项校验：`internal/apidoc` 检查文档是否与目录同步；`internal/app` 的 `TestOpenAPIDocumentedRoutesMatchRouter` 会对 OpenAPI 中每个操作向实际路由发起探测，发现路由/方法不存在或退回通用 404/405 即失败；`TestOpenAPICoversRouter` 反向扫描路由源码中的路径字面量与分发分支标签，发现未写入 OpenAPI 的路由即失败。新增或修改接口时请同步更新 `internal/apidoc` 并重新生成文档。

## 后续可扩展方向

- OIDC / 反向代理单点登录。




