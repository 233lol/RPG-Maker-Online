# 开发、目录结构与后续方向

## 目录结构

```text
.
├─ main.go / embed.go                  入口与 go:embed（注入管理端、运行时与内置作弊 UI）
├─ internal/
│  ├─ app/                             主应用包（业务源码与测试）
│  │  ├─ server.go / config.go / client_ip.go     入口、配置、Host 路由、SPA 服务与客户端 IP 解析
│  │  ├─ store.go                                 核心存储、SQLite/PostgreSQL 连接、用户与内容块
│  │  ├─ migrations.go                            版本化数据库迁移（schema_migrations 表与有序迁移列表）
│  │  ├─ store_postgres.go                        PostgreSQL 驱动、? 占位符转换与 DDL 适配
│  │  ├─ backup.go                                在线备份/恢复、自动备份、S3 异地备份与状态
│  │  ├─ backup_crypto.go                         加密备份容器（Argon2id + 分块 AES-256-GCM）
│  │  ├─ backup_cross.go                          PostgreSQL ↔ SQLite 备份逻辑导出/导入
│  │  ├─ pack_verify.go                           `rmo pack verify` 完整性校验
│  │  ├─ store_auth.go                            管理器会话、启动票据与运行会话
│  │  ├─ store_games.go                           游戏登记、访问权限与用户游戏状态
│  │  ├─ store_saves.go                           存档版本、历史、快照文件与配额
│  │  ├─ store_events.go                          运行诊断、保留期清理辅助
│  │  ├─ auth.go                                  密码、登录/注册/登出、Cookie 与注册限流
│  │  ├─ admin_users.go                           管理员用户管理、批量导入与配额
│  │  ├─ game_urls.go                             管理器/游戏访问地址与 Cookie 路径推导
│  │  ├─ totp.go                                  可选 TOTP 两步验证、恢复码与登录挑战
│  │  ├─ games.go                                 MV/MZ 扫描、元数据、登记、刷新
│  │  ├─ api.go                                   管理器核心 API、游戏详情/图标/启动
│  │  ├─ api_saves.go                             存档列表、导入导出、zip 解析与下载
│  │  ├─ api_admin.go                             管理员 API、备份恢复与游戏批量管理
│  │  ├─ runtime.go                               运行时 API（存档同步、事件、存储等）
│  │  ├─ runtime_html.go                          HTML 注入、路径模式 CSS/URL 重写与 MIME
│  │  ├─ runtime_host.go                          游戏宿主入口、HTML 响应与作弊注入
│  │  ├─ runtime_boot.go                          启动包 ETag/缓存构建与 boot.js 输出
│  │  ├─ runtime_static.go                        游戏静态资源、作弊文件与运行时鉴权
│  │  ├─ game_storage.go                         游戏文件存储抽象、本地 os.Root 实现与存储身份
│  │  ├─ local_path.go                           本地/SMB UNC 路径别名（实现位于 internal/localpath）
│  │  ├─ s3.go                                    S3 客户端、缓存、范围读取与对象存储实现
│  │  ├─ s3_stats.go                              S3 请求/字节/缓存统计与管理员诊断
│  │  ├─ s3_upload.go                             本地游戏上传到 S3、校验切换与存储检查
│  │  ├─ singleflight.go                          同 key 并发请求合并
│  │  ├─ save_zip.go                              流式 zip 导出与内容块读取
│  │  ├─ saves_meta.go                            MV/MZ 存档解码（LZString/zlib）与槽位摘要
│  │  ├─ reviews.go                          游戏评分/评价模型、统计与 API
│  │  ├─ announcements.go                    站点公告模型与管理员/玩家 API
│  │  ├─ overview.go                         管理概览统计与仪表盘 API
│  │  ├─ snapshots.go                        整包存档快照（创建/下载/回滚/删除/锁定）与 API
│  │  ├─ savediff.go                         历史版本与快照差异对比
│  │  ├─ runtime_prefs.go                    每用户+游戏的运行时偏好存储与 API
│  │  ├─ compat.go                           缺失模块兼容诊断与单游戏运行配置
│  │  ├─ batch_ops.go                        存档/快照批量删除与导出
│  │  ├─ local_import.go                     原目录 save/ 只读导入
│  │  ├─ security_headers.go                 统一安全响应头（CSP / HSTS / Permissions-Policy）
│  │  ├─ logging.go / observability.go / metrics.go  结构化日志、访问日志与 Prometheus 指标
│  │  ├─ app_test.go / saves_meta_test.go   Go 单元/集成测试
│  └─ packfmt / savemeta / clientip / localpath / diskfree / quickack / singleflight / lrucache / ratelimit
├─ web/
│  ├─ admin/                           Vue 3 + Element Plus 管理端
│  │  └─ public/                       manifest、Service Worker、PWA 图标
│  └─ runtime/                         TypeScript 运行时（esbuild → 单文件 IIFE）
├─ third_party/cheat-ui/               Git 子模块：Cheat UI 源码与构建产物来源
├─ scripts/
│  ├─ gen-icons.ps1                    重新生成 PWA 图标的脚本
│  └─ build-cheat.mjs                  构建子模块作弊 UI 资源的脚本
├─ tests/e2e/                          Playwright-core 回归脚本（common.mjs 公共浏览器/登录/截图辅助，process.mjs 服务等待辅助）
├─ build.ps1                           Windows 一键构建脚本（子模块、依赖、构建、测试、exe）
├─ build.sh                            POSIX 构建脚本（Linux / macOS / WSL / Git Bash，可交叉编译）
├─ docs/                              按主题拆分的文档（功能详情、配置/存储、运行时、部署安全、测试、开发）
├─ Dockerfile / .dockerignore          多阶段构建镜像（前端/运行时/作弊 UI + Go 二进制，非 root 运行）
├─ deploy/                             systemd 单元与 Caddy / Nginx 反向代理示例
└─ package.json                        根构建脚本（pnpm）
```

## 后续可扩展方向

- OIDC / 反向代理单点登录。
