# 配置与存储

## 配置

所有配置都可通过命令行参数、同名环境变量（`RMO_*`）或可选的 TOML 配置文件设置。优先级从高到低为：命令行参数 > 环境变量 > 配置文件 > 内置默认值：

| 参数 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `-config` | `RMO_CONFIG` | 空 | 可选的 TOML 配置文件路径；未设置时不加载配置文件（格式见下方“TOML 配置文件”） |
| `-addr` | `RMO_ADDR` | `127.0.0.1:8080` | 监听地址；局域网访问需改为 `0.0.0.0:8080`（并配置域名，见下文） |
| `-node-addr` | `RMO_NODE_ADDR` | 空 | 反向存储节点连接的独立 WebSocket 监听地址（如 `127.0.0.1:9443`，空表示禁用反向连接）；节点向 `<ws/wss>://<地址>/api/v1/node/ws` 主动拨号 |
| `-node-tls-cert` | `RMO_NODE_TLS_CERT` | 空 | 反向存储节点监听端口的 TLS 证书文件；与 `-node-tls-key` 同时配置时使用 `wss`，都不配置时使用明文 `ws` |
| `-node-tls-key` | `RMO_NODE_TLS_KEY` | 空 | 反向存储节点监听端口的 TLS 私钥文件 |
| `-data` | `RMO_DATA_DIR` | `./data` | 数据目录，包含 SQLite `rmo.db`、备份与临时文件（PostgreSQL 模式下仍用于备份与本地文件） |
| `-database-url` | `RMO_DATABASE_URL` | 空 | 数据库连接地址；为空使用 `<data>/rmo.db` SQLite，`postgres://` 或 `postgresql://` 切换为 PostgreSQL（见下方数据库后端说明） |
| `-db-read-conns` | `RMO_DB_READ_CONNS` | `4` | 纯读查询使用的独立连接池大小（1–64）；设为 `1` 关闭读连接池、回退到与写操作共用连接 |
| `-db-write-conns` | `RMO_DB_WRITE_CONNS` | `4` | PostgreSQL 写连接池大小（1–32）；设为 `1` 时所有写事务在单连接上串行执行；SQLite 始终使用单个写连接 |
| `-game-domain` | `RMO_GAME_BASE_DOMAIN` | `localhost` | 子域模式下游戏地址的域名后缀：`<key>.<domain>` |
| `-game-routing` | `RMO_GAME_ROUTING` | `host` | 游戏 URL 路由方式：`host`（独立子域）、`path`（路径前缀）、`both`（同时接受子域与路径；启动时优先生成路径地址） |
| `-game-path-prefix` | `RMO_GAME_PATH_PREFIX` | `/play` | 路径模式前缀，游戏地址为 `<prefix>/<key>/`；非法值回退为 `/play` |
| `-game-scheme` | `RMO_GAME_SCHEME` | `http` | 子域模式下游戏地址使用的协议（HTTPS 部署改为 `https`） |
| `-game-port` | `RMO_GAME_PORT` | 空 | 子域模式下游戏地址的端口；为空时沿用管理器请求的端口 |
| `-public-url` | `RMO_PUBLIC_URL` | 空 | 管理器对外地址，如 `https://rmo.example.com`；公网部署必填 |
| `-pprof-addr` | `RMO_PPROF_ADDR` | 空 | 可选：在独立端口启动 `net/http/pprof`（如 `127.0.0.1:6060`）；为空关闭，建议仅监听本机或加访问控制 |
| `-metrics-addr` | `RMO_METRICS_ADDR` | 空 | 可选：在独立端口提供 Prometheus `/metrics` 与 `/healthz`、`/readyz`（如 `127.0.0.1:6061`）；为空关闭，建议仅监听本机或加访问控制 |
| `-log-format` | `RMO_LOG_FORMAT` | `text` | 日志输出格式：`text`（key=value 结构化文本）或 `json`；非法值回退为 `text` |
| `-log-level` | `RMO_LOG_LEVEL` | `info` | 最低日志级别：`debug`、`info`、`warn` 或 `error`；非法值回退为 `info` |
| `-metadata-proxy` | `RMO_METADATA_PROXY` | 空 | 自动获取 bgm.tv / DLsite 游戏元数据时使用的 HTTP(S) / SOCKS 代理地址（如 `http://127.0.0.1:7890`）；为空时使用环境变量代理或直连 |
| `-library-roots` | `RMO_LIBRARY_ROOTS` | 空 | 预设的游戏库根目录，多个用分号 `;` 分隔；支持挂载后的共享路径与 Windows SMB/UNC 路径（如 `\\192.168.1.5\Disk1\test`） |
| `-cheat-dir` | `RMO_CHEAT_DIR` | 空 | 可选：用磁盘目录覆盖内置作弊 UI（目录需含 `init/import.js`）；默认直接使用打包进二进制内的作弊 UI |
| `-no-cheat` | `RMO_NO_CHEAT` | `false` | 禁用内置作弊 UI；游戏目录内自带的 `cheat/init/import.js` 仍会生效 |
| `-cookie-secure` | `RMO_COOKIE_SECURE` | `false` | 为 Cookie 加 `Secure`（HTTPS 部署设为 `true`） |
| `-max-save-mb` | `RMO_MAX_SAVE_MB` | `32` | 单个存档文件上限（MiB） |
| `-max-archive-upload-mb` | `RMO_MAX_ARCHIVE_UPLOAD_MB` | `4096` | 管理端网页上传游戏压缩包的大小上限（MiB） |
| `-boot-lazy-mb` | `RMO_BOOT_LAZY_MB` | `2` | 存档总大小超过该阈值（MiB）时启动包只下发元数据，存档内容首次读取时按需拉取 |
| `-cache-ttl-minutes` | `RMO_CACHE_TTL_MINUTES` | `30` | 启动包与存档摘要进程内缓存的过期时间（分钟）；`0` 表示不按时间过期（仍受 LRU 容量上限约束） |
| `-storage-max-value-kb` | `RMO_STORAGE_MAX_VALUE_KB` | `256` | 插件存储单条最大值（KiB，按 UTF-8 字节计） |
| `-storage-max-total-kb` | `RMO_STORAGE_MAX_TOTAL_KB` | `4096` | 每个用户在每个游戏下插件存储总容量上限（KiB）；低于单条上限时自动对齐 |
| `-storage-max-entries` | `RMO_STORAGE_MAX_ENTRIES` | `500` | 每个用户在每个游戏下插件存储条目数上限 |
| `-history-keep` | `RMO_HISTORY_KEEP` | `10` | 每个存档文件保留的历史版本数 |
| `-history-file-max-mb` | `RMO_HISTORY_FILE_MAX_MB` | `0` | 单个存档文件历史版本总逻辑大小上限（MiB）；超出时删除最旧历史版本并始终保留最新版本；`0` 关闭 |
| `-session-days` | `RMO_SESSION_DAYS` | `30` | 管理器登录会话有效天数 |
| `-runtime-hours` | `RMO_RUNTIME_HOURS` | `24` | 游戏运行会话有效小时数（同步时自动续期） |
| `-open-registration` | `RMO_ALLOW_REGISTRATION` | `false` | 是否允许登录页自助注册；默认由管理员创建账号 |
| `-snapshot-limit` | `RMO_SNAPSHOT_LIMIT` | `20` | 每个用户在每个游戏下保留的存档快照上限 |
| `-auto-snapshot-hours` | `RMO_AUTO_SNAPSHOT_HOURS` | `24` | 自动快照间隔小时数；仅在存档内容较上次自动快照有变化时创建，`0` 关闭 |
| `-auto-snapshot-keep` | `RMO_AUTO_SNAPSHOT_KEEP` | `5` | 每个用户在每个游戏下保留的自动快照数量（超出时清理最旧的自动快照） |
| `-auto-snapshot-max-mb` | `RMO_AUTO_SNAPSHOT_MAX_MB` | `0` | 每个用户在每个游戏下自动快照的总逻辑大小上限（MiB）；超出时清理最旧的未锁定自动快照，始终保留最近一次自动快照；`0` 关闭 |
| `-history-max-age-days` | `RMO_HISTORY_MAX_AGE_DAYS` | `0` | 清理超过该天数的历史版本（每个文件仍保留最新版本），`0` 不清理 |
| `-event-retention-days` | `RMO_EVENT_RETENTION_DAYS` | `30` | 清理超过该天数的运行诊断事件，`0` 不按时间清理（仍保留最近 2000 条） |
| `-playtime-retention-days` | `RMO_PLAYETIME_RETENTION_DAYS` | `400` | 清理超过该天数的每日游玩时长明细，`0` 不清理 |
| `-audit-retention-days` | `RMO_AUDIT_RETENTION_DAYS` | `0` | 清理超过该天数的审计日志，`0` 不按时间清理（始终保留最近 5000 条） |
| `-backup-dir` | `RMO_BACKUP_DIR` | `<data>/backups` | 自动备份目录 |
| `-backup-encryption-key` | `RMO_BACKUP_ENCRYPTION_KEY` | 空 | 可选备份加密口令（AES-256-GCM + Argon2id）；配置后自动备份与下载的在线备份均加密为 `.db.enc`，恢复时自动识别加密/旧明文备份；恢复加密备份需要相同口令 |
| `-save-encryption-key` | `RMO_SAVE_ENCRYPTION_KEY` | 空 | 云端存档块静态加密口令（AES-256-GCM，写入 `save_blobs` 前加密，启动/恢复备份后自动加密已有明文存档并轮换旧密钥加密的存档块）；启用后需保留口令，否则已加密存档无法读取；上传的完整数据库备份仍为原样密文，异地备份与恢复需一并保管口令 |
| `-save-encryption-old-keys` | `RMO_SAVE_ENCRYPTION_OLD_KEYS` | 空 | 存档加密旧口令列表（逗号 / 分号 / 换行分隔），仅用于读取旧密钥加密的存档块；修改 `-save-encryption-key` 后把旧口令填到这里，启动或在后台管理恢复备份后会使用当前口令自动重新加密这些存档块，完成后可移除旧口令 |
| `-storage-secrets-key` | `RMO_STORAGE_SECRETS_KEY` | 空 | 用于加密在线存储后端凭据（S3 Secret Key / SMB 密码）的 32 字节密钥，支持 base64 或 64 位十六进制；设置后优先于 `<data>/storage-secrets.key`，便于通过环境变量或外部密钥管理注入 |
| `-storage-secrets-key-file` | `RMO_STORAGE_SECRETS_KEY_FILE` | 空 | 存储后端凭据密钥文件路径（内容为 32 字节原始密钥，或 base64 / 十六进制）；未设置 `-storage-secrets-key` 时生效，默认使用 `<data>/storage-secrets.key`（首次启动自动生成，权限 0600） |
| `-min-free-disk-mb` | `RMO_MIN_FREE_DISK_MB` | `256` | 数据目录最小保留磁盘空间（MiB）：可用空间低于该值时拒绝新的存档写入、导入、压缩包上传、快照恢复/导入与打包转换等占用空间的写操作（返回 507），并在管理概览中告警；`0` 关闭保护 |
| `-backup-s3-bucket` | `RMO_BACKUP_S3_BUCKET` | 空 | 可选异地备份 S3 桶；自动备份完成后上传并保留最近 `-backup-keep` 份（复用 `-s3-endpoint`/`-s3-region` 与访问密钥，需同时配置 endpoint/access/secret） |
| `-backup-s3-prefix` | `RMO_BACKUP_S3_PREFIX` | 空 | 异地备份在 S3 桶中的对象前缀 |
| `-maintenance-minutes` | `RMO_MAINTENANCE_MINUTES` | `30` | 后台清理周期（分钟）：清理过期会话/上传任务/临时文件/孤立存档块并执行历史版本、诊断、游玩时长与审计日志保留策略；`0` 关闭周期清理 |
| `-snapshot-check-minutes` | `RMO_SNAPSHOT_CHECK_MINUTES` | `30` | 自动快照检查周期（分钟）；实际创建间隔由 `-auto-snapshot-hours` 决定，`0` 关闭周期检查 |
| `-backup-check-minutes` | `RMO_BACKUP_CHECK_MINUTES` | `30` | 定时备份检查周期（分钟）；实际备份间隔由 `-backup-hours` 决定，`0` 关闭周期检查 |
| `-health-check-hours` | `RMO_HEALTH_CHECK_HOURS` | `0` | 自动游戏健康检查间隔（小时）；检查全部已登记游戏的存储可用性并记录结果，`0` 关闭 |
| `-trash-retention-days` | `RMO_TRASH_RETENTION_DAYS` | `0` | 回收站保留天数；超过天数后维护循环会彻底删除回收站中的游戏及其存档、快照与内容备份，`0` 永久保留 |
| `-health-webhook-url` | `RMO_HEALTH_WEBHOOK_URL` | 空 | 健康检查发现异常游戏时 POST 告警 JSON 的 Webhook 地址，留空关闭通知 |
| `-api-timeout-minutes` | `RMO_API_TIMEOUT_MINUTES` | `5` | 管理器与运行时 API 常规请求的读取/写入超时（分钟）；无效或非正值回退默认 |
| `-long-op-timeout-minutes` | `RMO_LONG_OP_TIMEOUT_MINUTES` | `30` | 备份上传恢复、备份下载、压缩包上传、打包转换与 S3/归档上传任务的超时（分钟） |
| `-archive-upload-timeout-minutes` | `RMO_ARCHIVE_UPLOAD_TIMEOUT_MINUTES` | `60` | 上传游戏压缩包时请求体的读取超时（分钟） |
| `-game-stream-idle-timeout-minutes` | `RMO_GAME_STREAM_IDLE_TIMEOUT_MINUTES` | `0` | 大型游戏文件流式下载的写入空闲超时（分钟）：每次写入前重置截止时间，`0` 不限制 |
| `-smb-pool-size` | `RMO_SMB_POOL_SIZE` | `6` | 每个 SMB 存储后端允许的最大并发 SMB2 连接数（空闲 + 使用中，1–64）；流式读取会占用连接直到下载完成，慢速客户端较多时可适当调大 |
| `-smb-stream-idle-timeout-minutes` | `RMO_SMB_STREAM_IDLE_TIMEOUT_MINUTES` | `10` | SMB 流式文件读取的空闲读超时（分钟）：持续无进展超时后取消读取并关闭连接，避免慢速/停滞客户端长期占用连接槽；`0` 关闭该超时 |
| `-smb-pack-local-temp` | `RMO_SMB_PACK_LOCAL_TEMP` | `false` | 全局默认值：转换为 `.rmopk` 且目标为 SMB 时默认直接通过 SMB 随机读写写入远端临时文件并重命名；设为 `true` 改为先写本地临时包再上传。可在“存储后端”页面按每个 SMB 后端单独覆盖 |
| `-s3-archive-direct` | `RMO_S3_ARCHIVE_DIRECT` | `false` | 全局默认值：转换 S3 上的 `.tar` / `.zip` / `.7z` 压缩包时直接通过 Range 读取索引和条目并流式打包，不下载整包到本地临时文件（网络请求数可能增加）；可在“存储后端”页面按每个 S3 后端单独覆盖 |
| `-pack-prefetch-workers` | `RMO_PACK_PREFETCH_WORKERS` | `0` | 转换为 `.rmopk` 时的并发预取/预压缩 worker 数（0=自动按 `GOMAXPROCS` 和文件大小调整，或 1–32 显式指定；适用于本地目录、ZIP 与 S3 目录型游戏） |
| `-pack-prefetch-max-mb` | `RMO_PACK_PREFETCH_MAX_MB` | `8` | 转换 `.rmopk` 时可并发预取/预压缩的单文件大小上限（MiB）；更大的文件保持顺序流式读取 |
| `-pack-readahead-kb` | `RMO_PACK_READAHEAD_KB` | `256` | S3 单对象 `.rmopk` 小文件预读对齐块大小（KiB，16–4096） |
| `-pack-max-compress-mb` | `RMO_PACK_MAX_COMPRESS_MB` | `0` | 转换 `.rmopk` 时允许尝试压缩的单文件大小上限（MiB，0 使用内置默认：`auto` 16、`all` 64；1–65536 覆盖）。超过上限的文件保持 store；预压缩媒体和加密资源仍直接 store |
| `-pack-no-sync` | `RMO_PACK_NO_SYNC` | `false` | 本地生成的临时 `.rmopk` 以及远程存储节点流式/后端缓存投递的包在完整写完后跳过最终 `fsync`（默认仍同步一次）；本地来源直接写 SMB/本地目标等直写输出仍保持同步。适合可重新生成的包以缩短慢盘上的打包时间，断电持久性由调用方权衡 |
| `-backup-hours` | `RMO_BACKUP_HOURS` | `24` | 自动数据库备份间隔小时数，`0` 关闭 |
| `-backup-keep` | `RMO_BACKUP_KEEP` | `7` | 保留的自动备份份数（超出时删除最旧的自动备份） |
| `-login-max-fails` | `RMO_LOGIN_MAX_FAILS` | `10` | 同一来源 IP 连续登录失败多少次后临时锁定（`0` 关闭限流） |
| `-login-lock-minutes` | `RMO_LOGIN_LOCK_MINUTES` | `5` | 登录失败锁定时长（分钟） |
| `-trusted-proxies` | `RMO_TRUSTED_PROXIES` | 空 | 可信反向代理 IP / CIDR（逗号或分号分隔）。仅当直连来源属于列表时才解析 `X-Forwarded-For` 取真实客户端 IP，用于登录限流、审计日志和登录设备记录 |
| `-password-min-length` | `RMO_PASSWORD_MIN_LENGTH` | `8` | 设置新密码时的最小字符数（按 Unicode 字符计，最大限制 256）；`0` 关闭最小长度限制，仅要求非空。已有账号的旧密码仍可正常登录 |
| `-register-max-per-hour` | `RMO_REGISTER_MAX_PER_HOUR` | `5` | 开放注册时同一客户端 IP 每小时最多成功发起的注册请求数，超出返回 429；`0` 关闭限流 |
| `-register-invite-code` | `RMO_REGISTER_INVITE_CODE` | 空 | 开放注册时的可选邀请码；设置后注册请求必须携带匹配的 `invite_code` |
| `-s3-endpoint` | `RMO_S3_ENDPOINT` | 空 | S3 兼容服务地址（如 Garage `http://192.168.1.5:3900`、SeaweedFS `http://127.0.0.1:8333`）；同时提供密钥与桶时启用对象存储 |
| `-s3-region` | `RMO_S3_REGION` | `garage` | S3 区域；Garage 和未配置 `-s3.region` 的 SeaweedFS 接受任意值；若 SeaweedFS 设置了 `-s3.region`，这里需填相同值 |
| `-s3-bucket` | `RMO_S3_BUCKET` | 空 | 存放游戏文件的对象存储桶（如 `rmo-test`） |
| `-s3-prefix` | `RMO_S3_PREFIX` | 空 | 可选：限定 S3 扫描、登记与上传的目标前缀（如 `rmo/games`） |
| `-s3-access-key` | `RMO_S3_ACCESS_KEY` | 空 | S3 Access Key；建议只通过运行时环境变量提供，不要写入仓库或前端 |
| `-s3-secret-key` | `RMO_S3_SECRET_KEY` | 空 | S3 Secret Key；建议只通过运行时环境变量提供，不会出现在日志或管理端响应中 |
| `-s3-path-style` | `RMO_S3_PATH_STYLE` | `true` | 使用 path-style 寻址（Garage / SeaweedFS / MinIO 推荐 `true`） |
| `-s3-upload-workers` | `RMO_S3_UPLOAD_WORKERS` | `8` | 本地游戏上传到对象存储时的并发上传 worker 数（1–32） |
| `-s3-cache-mb` | `RMO_S3_CACHE_MB` | `256` | S3 游戏文件内容内存缓存总容量（MiB） |
| `-s3-cache-entry-mb` | `RMO_S3_CACHE_ENTRY_MB` | `16` | 单个 S3 对象可进入内容缓存的最大大小（MiB，同时受总容量限制） |
| `-s3-cache-ttl-minutes` | `RMO_S3_CACHE_TTL_MINUTES` | `15` | S3 文件内容缓存 TTL（分钟） |
| `-pack-dir` | `RMO_PACK_DIR` | `<data>/packs` | 管理端“转换为压缩包”生成的 `.rmopk` 存放目录 |

### TOML 配置文件

通过 `-config <文件>` 或 `RMO_CONFIG=<文件>` 指定一个 TOML 文件，即可把配置写进文件而不是命令行或环境变量。未指定时不会自动读取配置文件。命令行参数与环境变量始终覆盖配置文件中的同名项，例如配置文件写 `addr = "0.0.0.0:8080"` 时仍可用 `-addr` 临时覆盖。

- 配置键与命令行参数同名（去掉开头的 `-`），采用 kebab-case；也接受下划线写法（如 `max_save_mb` 等价于 `max-save-mb`）。
- 值类型与参数类型一致：字符串用 `"..."`（Windows 路径建议用单引号字面量 `'C:\Games'` 避免转义）、整数直接写数字、布尔值写 `true`/`false`。
- `library-roots` 与 `trusted-proxies` 支持 TOML 字符串数组（如 `['C:\Games', '/mnt/nas/games']`），也兼容原来的分隔字符串写法。
- 只支持扁平键（与参数一一对应）；未知键、类型不符、重复键（仅大小写或 `_`/`-` 不同）或嵌套表会拒绝启动并给出明确错误，避免拼写错误被静默忽略。`config` 键不能写在配置文件内部，请用 `-config` 或 `RMO_CONFIG`。
- 配置文件中的相对路径按启动时的工作目录解析（与命令行参数一致），与配置文件所在目录无关。
- 含 Secret Key、加密口令等敏感信息时请限制配置文件权限（如 `chmod 600`）；也可以继续通过环境变量注入这些值（环境变量优先于配置文件）。

仓库根目录的 [`rmo.example.toml`](../rmo.example.toml) 提供了可直接修改的示例：

```toml
# 启动示例：rmo -config rmo.toml（或设置 RMO_CONFIG=rmo.toml）
addr = "0.0.0.0:8080"
data = "./data"
public-url = "https://rmo.example.com"
game-routing = "path"            # host / path / both
game-path-prefix = "/play"
game-scheme = "https"
cookie-secure = true

# 数组写法（也支持字符串 + 分隔符）
library-roots = ['C:\Games', '/mnt/nas/games']
trusted-proxies = ["127.0.0.1", "10.0.0.0/8"]

# 存档、快照与备份
max-save-mb = 32
history-keep = 10
snapshot-limit = 20
auto-snapshot-hours = 24
backup-hours = 24
backup-keep = 7
backup-dir = "./backups"

# 其余参数（S3、数据库、日志、超时等）同样可直接写成同名键
log-level = "info"
log-format = "text"
```

## 数据库后端（SQLite / PostgreSQL）

默认使用 `<data>/rmo.db` SQLite（WAL），适合零依赖单机部署。SQLite 写操作和读改写事务使用单个串行连接以保持版本号/配额/快照语义；PostgreSQL 使用可配置写连接池（`-db-write-conns`，默认 4），写事务通过按用户/游戏/权限域的 PostgreSQL advisory lock 串行化相关的读改写操作，不同用户之间的存档、快照、存储与游玩时长写入可并行提交。纯读查询默认使用独立只读连接池（`-db-read-conns`，默认 4，设为 1 可关闭，PostgreSQL 读事务使用可重复读快照），因此页面列表、启动数据、统计与游戏静态资源查询不再互相阻塞。设置 `-database-url`（或 `RMO_DATABASE_URL`）为 `postgres://...` / `postgresql://...` 后切换为 PostgreSQL，所有账号、会话、游戏登记、存档/历史/快照、内容块、封面、评价、公告、分组、运行偏好、插件存储、游玩时长与审计日志都存到 PostgreSQL。

```bash
# 准备数据库（需要业务用户拥有该库并可建表/建索引）
createdb -O rmo rmo

rmo -database-url 'postgres://rmo:change-me@127.0.0.1:5432/rmo?sslmode=disable' -data /srv/rmo
# 或
RMO_DATABASE_URL='postgres://rmo:change-me@127.0.0.1:5432/rmo?sslmode=disable' ./rmo -data /srv/rmo
```

说明：

- 首次启动会在目标数据库的当前 schema（默认 `public`，也可通过连接参数 `search_path=...` 指定）自动建表并建索引（schema v1 为完整初始结构）；Playwright/测试可用 `search_path` 隔离数据。PG 模式保留与 SQLite 相同的版本号/配额/快照事务语义：写事务按资源域获取事务级 advisory lock（同一用户的写事务串行，不同用户并行），写连接池大小由 `-db-write-conns` 控制（设为 1 可回到单连接完全串行）；纯读查询使用独立连接池（`-db-read-conns`，设为 1 回退单连接）。
- 管理员 `GET /api/v1/admin/info` 会返回 `"database_driver": "postgres"` 或 `"sqlite"`；管理概览的数据库占用在 PostgreSQL 下取自 `pg_database_size(current_database())`。
- 内置“下载数据库备份”和“从备份恢复”在 PostgreSQL 下也可用：备份会把全部业务表一致性导出为 SQLite 格式文件供离线保存/迁移，恢复会校验该 SQLite 备份后在单个 PostgreSQL 事务内替换全部业务表并重置自增序列；恢复后同样清除所有会话并要求重新登录。也可继续使用 `pg_dump`/`pg_restore` 做数据库级运维。
- 测试 PostgreSQL 后端：`RMO_TEST_PG_URL='postgres://user:pass@127.0.0.1:5432/your_test_db?sslmode=disable' go test ./...`（目标库需有创建/删除 schema 权限；测试会为每个用例创建独立 schema 并在结束时清理，建议本地加 `&synchronous_commit=off` 加速）。

## 在线存储后端（多对象存储 / SMB）

除环境变量配置的默认对象存储和本地/已挂载目录外，管理员还可以在 **存储后端** 页面（`/admin/storage`，API `/api/v1/admin/storage-backends`）在线添加、编辑、停用或删除多个存储后端：

- **对象存储（S3 兼容）**：名称、Endpoint、Region、Bucket、前缀、Access Key、Secret Key、是否使用 path-style。可同时配置多个 Garage / SeaweedFS / MinIO / S3 后端。
- **SMB/CIFS 共享**：名称、服务器地址、端口、共享名、子目录、用户名、密码、可选域。RMO 使用内置 SMB2 客户端直接访问共享，不依赖操作系统挂载；Linux / Windows 行为一致。
- **本地目录**：名称与服务器本机目录路径（例如 `D:\Games` 或挂载后的 NAS 路径 `/mnt/nas/games`）。该目录不可访问时（例如 NAS 离线）只会在扫描、检查与运行时提示“无法访问/暂时不可用”，不会影响其他存储源与游戏。
- **主存储后端**：可在同一页面选择一个已启用的后端作为“主存储后端”（`PUT /api/v1/admin/storage-backends/primary`，旧路径 `/default` 与 `default_storage_backend_id` / `is_default` 字段继续兼容，设置项保存在 `app_settings` 表并随数据库备份/恢复一起迁移）。它是系统自有的主存储位置：从其他来源转换为 `.rmopk` 压缩包时将优先写入该后端；未设置时沿用原存储位置。删除正在被游戏使用的后端或把它设为主存储会被拒绝；删除主存储后端会自动清空该设置。
- **主存储文件管理**：设置主存储后端后，存储管理页可浏览其上的文件/目录，并支持重命名/移动（`POST /api/v1/admin/primary-storage/move`，自动同步更新关联游戏及存储源的路径）、删除未被引用的文件/目录（`DELETE /api/v1/admin/primary-storage?path=`，仍被游戏引用的路径会被拒绝）、以及删除游戏时选择一并删除其在主存储上的当前文件/目录（`DELETE /api/v1/admin/games/{id}?delete_files=1`）。位于主存储后端上的游戏还可在详情页“替换游戏内容”：上传 zip/7z/tar 等压缩包，重新生成 `.rmopk` 写入主存储并替换游戏当前存储位置（云端存档、快照、评价和权限保留，旧主存储文件在替换成功后清理）。
- **远程存储本地缓存（SMB / 对象存储 / 远程存储节点）**：任意 S3、SMB 或远程存储节点上的游戏（不限于主存储，含目录型与压缩包型）都可使用本地磁盘缓存（目录为 `<data>/primary-cache`，不写入数据库）：
  - **自动缓存**：`PUT /api/v1/admin/primary-cache/settings`（`auto_cache`、`max_mb`，0 表示不限制）设置是否在访问游戏文件时按需写入本地缓存及未固定缓存的总容量上限；超过上限时按最近访问时间淘汰未固定的缓存条目。目录型游戏按访问的文件缓存，S3/SMB 单压缩包首次访问时整体缓存到本地；主存储不可用时会回退读取已缓存的文件/压缩包。
  - **手动指定**：游戏详情页“本地缓存”区域可将整个游戏（目录或压缩包）完整缓存到本地并固定（`POST /api/v1/admin/games/{id}/primary-cache`），固定条目不受自动缓存容量上限淘汰，主存储离线时仍可完整游玩；可随时移除（`DELETE /api/v1/admin/games/{id}/primary-cache`）或查看状态（`GET /api/v1/admin/games/{id}/primary-cache`）。
  - 全局状态与清理：`GET /api/v1/admin/primary-cache` 返回设置、占用统计与缓存条目，`DELETE /api/v1/admin/primary-cache` 清理未固定的自动缓存（`?include_pinned=1` 一并清理固定缓存）。替换游戏内容、移动/切换主存储路径或删除游戏时会自动失效对应缓存。主存储为本地目录时无需缓存。
- **按后端转换选项**：每个 S3 后端可单独启用“转换压缩包时直接通过 Range 读取（不下载本地临时包）”（`archive_direct`），每个 SMB 后端可单独启用“转换为 `.rmopk` 时先写本地临时包再上传到 SMB”（`pack_local_temp`）；未配置时分别回退到 `-s3-archive-direct` / `-smb-pack-local-temp` 全局默认值。
- **网页目录浏览器**：`GET /api/v1/admin/storage-browse?source=local|smb|s3|remote&backend_id=&path=` 按来源列出子目录（本地可快捷选择预设根目录/盘符，SMB 相对共享根目录，S3 按桶内前缀并受后端前缀限制，远程存储节点相对其根目录），管理端“游戏管理 → 扫描并登记游戏”的“浏览目录”按钮可直接点选扫描目录；来源离线或不可达时返回“无法访问该存储源”，不会抛出异常或影响其他来源。
- **凭据（Secret Key / SMB 密码）** 使用存储密钥进行 AES-256-GCM 加密后存入 `storage_backends` 表，接口只返回“已保存”标记与密钥指纹，永不返回明文。密钥来源优先级：`-storage-secrets-key`（`RMO_STORAGE_SECRETS_KEY`，base64/hex）→ `-storage-secrets-key-file`（`RMO_STORAGE_SECRETS_KEY_FILE`）→ `<data>/storage-secrets.key`（首次启动自动生成，权限 0600）。备份数据库时请一并备份该密钥；从备份恢复时如果备份中的存储后端凭据无法用当前密钥解密会被拒绝，需要配置原密钥后再恢复。
- 在 **游戏管理 → 扫描并登记游戏** 的“本地存储后端 / 对象存储 / SMB 网络共享 / 远程存储节点”来源中选择具体后端进行扫描和登记；本地目录后端只允许扫描和登记其根目录（或子目录）内的路径。游戏详情页的“上传到对象存储”可选择 S3 / SMB 目标后端并执行上传与存储切换（远程存储节点请先作为游戏来源或主存储后端使用）。每个游戏在 `games.storage_backend_id` 中记录所用在线或本地后端，原有环境变量默认对象存储继续以 id 0 兼容运行。
- **单个游戏多存储源**：游戏详情页的“存储源”区域可列出该游戏的所有存储位置（本地目录、SMB、对象存储、远程存储节点、`.rmopk` / `.tar` / `.zip` / `.7z` 压缩包等），并选择一个作为当前读取的存储源。切换当前源只更新游戏的生效存储配置，不影响云端存档、快照、评价和访问权限；源不可达或引擎不匹配时会拒绝添加/切换。上传到远程存储、打包转换或压缩包切换时，原存储位置会自动保留为可切换的源；也可在管理端手动添加位于本地存储后端、SMB 后端、对象存储或远程存储节点中的源（支持浏览目录）。对应 API：`GET/POST /api/v1/admin/games/{id}/sources`、`POST /api/v1/admin/games/{id}/sources/{sid}/select`、`DELETE /api/v1/admin/games/{id}/sources/{sid}`；当前源不能删除，删除源只移除记录不会删除实际文件。
- 仍被游戏使用的后端（包括作为当前源或备用存储源）不能删除；可先停用（相关游戏会返回明确的存储不可用提示）。内置“测试连接”按钮会调用 S3 `ListObjectsV2`、SMB 登录/挂载检查、本地目录访问检查或远程存储节点连通性探测。

## 远程存储节点（rmo node）

除 S3 / SMB / 本地目录外，还可以把另一台服务器上的游戏目录交给独立的存储节点进程，由主程序通过网络读取。节点只实现存储后端能力（列目录、读文件、打包转换），**不启动数据库、管理端、存档或账号功能**，与主程序使用同一可执行文件：

```powershell
# 节点服务器
.\rmo.exe node serve -config node.toml
```

仓库根目录的 [`node.example.toml`](../node.example.toml) 提供了完整示例（发布归档中也会附带），复制为 `node.toml` 后按实际目录和地址修改：

```toml
node_id = "node-1"
token = "change-me"
listen = "0.0.0.0:9443"            # 正向模式：主程序连节点（可配 tls_cert/tls_key 启用 https）
# main_url = "ws://192.168.1.10:9444/api/v1/node/ws"  # 反向模式：节点连主程序（wss:// 时走 TLS）
# proxy = "http://127.0.0.1:7890"  # 反向连接经 HTTP 代理出网时使用
cache_dir = "./node-pack-cache"
cache_max_mb = 2048
cache_ttl_hours = 24

[roots]
games = "D:/Games"
```

- 在主程序 **存储后端** 页面添加类型为“远程存储节点”的后端，填写节点 ID、令牌、根目录名称（节点只有一个根目录时可留空）、节点地址（正向用）以及连接模式与打包传输模式。节点令牌使用存储密钥加密保存。
- **两种连接模式**：`forward`（主程序通过 HTTP/HTTPS 访问节点，节点监听 `listen`）；`reverse`（节点主动向主程序的 `-node-addr` 监听地址发起 WebSocket 长连接，支持 `ws`/`wss`，适合节点位于 NAT 后；WebSocket 升级失败/被代理拦截时仍可通过正向访问）。`auto` 默认优先使用活跃的反向连接，否则回退正向。主程序启用反向监听：
  ```powershell
  .\rmo.exe -data .\data -node-addr 0.0.0.0:9444   # 可加 -node-tls-cert/-node-tls-key 启用 wss
  ```
  明文 `ws://` 不加密令牌与游戏数据，仅建议可信内网使用。
- 远程存储后端作为游戏来源支持扫描登记（来源选择“远程存储节点”）、目录浏览、运行期静态资源与 Range 读取、刷新、多存储源切换、检查连通性；节点与主程序后端均支持 `old_tokens`（兼容数组）在轮换期间同时接受旧令牌；管理概览与 Prometheus 指标暴露节点在线状态、探测延迟与节点打包缓存占用；也可作为主存储写入目标（打包转换、文件管理、DLsite 图片缓存）并支持节点上的 `.rmopk` / tar / zip / 7z 压缩包直接扫描、登记与读取。
- **远程打包**：对远程来源游戏执行“转换为压缩包”时由节点完成转换并回传，节点不会修改游戏原文件。传输模式自动选择：投递目标支持直接随机写（内置 pack 目录、本地主存储目录、支持直接随机写的 SMB）走 `stream`，节点边转换边发送、主程序直接写入目标并补写文件头，不在主程序本地缓存 pack 文件；目标为 S3 或只能顺序写的 SMB 时自动使用 `cached`，节点先在本机缓存并校验完整 `.rmopk`，主程序再按顺序流入 S3 分片上传或 SMB 上传（主程序同样不落本地缓存）。`pack_mode` 可强制 `stream` 或 `cached`。节点缓存按 `cache_ttl_hours` 与 `cache_max_mb` 自动清理，成功后主程序通知节点删除缓存。

## SMB / 网络共享（UNC）

SMB 游戏库复用本地目录存储，不需要额外配置或第三方 SMB 客户端：Windows 下只要共享已由系统挂载/认证（资源管理器可访问，或服务账号已建立 SMB 会话），即可在管理端的 **游戏管理 → 扫描并登记游戏** 中选择 **SMB 网络共享**，或直接在本地目录中填入 UNC 路径。`RMO_LIBRARY_ROOTS` / `-library-roots` 也可预设多个共享根目录（用 `;` 分隔），例如：

```powershell
$env:RMO_LIBRARY_ROOTS = "\\192.168.1.5\Disk1\test"
.\rmo.exe -data .\data
```

- **路径写法**：支持 `\\192.168.1.5\Disk1\test`、`//192.168.1.5/Disk1/test` 与 `\\?\UNC\192.168.1.5\Disk1\test`，登记时会统一规范为标准 `\\server\share\...` 形式；也支持映射后的盘符（如 `Z:\Games`）。
- **功能一致**：扫描与登记、刷新元数据、运行期静态资源与 Range 读取、`save/` 只读导入、`.rmopk` / `.tar` / `.zip` / `.7z` 直接读取与转换压缩包、上传到 S3 等功能都与本地目录相同；游戏目录始终保持只读，存档仍保存在数据库。
- **操作系统负责认证**：RMO 不保存 SMB 用户名或密码。若以 Windows 服务方式运行，请确保运行服务的账号能够访问该共享（必要时通过服务账号或 `New-SmbMapping` 建立连接）；共享断开或无法访问时，扫描、目录浏览、检查与运行期资源统一返回“无法访问该存储源”（5xx / 友好的无法访问提示），不会误报 404 或抛出异常，其他存储源与游戏不受影响。
- **Linux / macOS**：先用 `mount.cifs` / `mount_smbfs` 等方式挂载到本地目录（例如 `/mnt/smb/test`），再把该挂载点作为本地目录或 SMB 共享目录使用即可；挂载选项需保证运行 RMO 的用户可读（建议只读挂载）。
- **集成测试**：`go test ./...` 默认跳过需要真实共享的用例；设置 `RMO_TEST_SMB_PATH` 指向可访问的共享根目录后运行 `go test -run TestSMBSharedGameFlow ./... -v`。测试会在该根目录下创建独立临时目录、复制合成 MV 夹具并验证扫描/登记/运行/刷新/导入存档/打包，最后自动清理（不会改动共享上的其他文件）。

## 对象存储（S3 / Garage / SeaweedFS）

本地目录仍是默认游戏存储；配置 `RMO_S3_*`（或对应 `-s3-*` 参数）后额外启用对象存储能力。未配置或 S3 暂时不可用时只会影响 S3 游戏，本地游戏仍正常运行，服务启动也不会因 S3 检查失败而中止（启动时会异步检查一次连通性与桶权限并记录日志）。兼容标准 S3 实现，已用 Garage 与 SeaweedFS 实测扫描、上传切换、分页列举、分片上传、Range 读取与删除。S3、SMB 共享、远程存储节点或本地目录/挂载 NAS 离线时，详情页显示“存储状态：无法访问该存储源”，扫描、浏览、刷新、下载、打包、启动与运行期资源请求返回 503 和“无法访问该存储源”，游戏仍保留在库列表中，来源恢复后自动恢复可用。

- **文件布局**：游戏资源键为 `<游戏前缀>/<游戏内相对路径>`；例如 MZ 游戏首页在 `<前缀>/index.html`，MV 游戏在原目录 `www/` 下时 `www_prefix=www`，首页在 `<前缀>/www/index.html`。上传默认目标为 `<RMO_S3_PREFIX>/<游戏 key>/`（未配置前缀时为 `<游戏 key>/`）。
- **安全与边界**：桶无需公开、也不把 S3 地址暴露给浏览器；所有 `/_rmo/runtime` 资源请求由 RMO 校验运行 Cookie 后代理（支持 HEAD、Range、ETag、gzip 与有界的小文件/目录缓存）。继续阻止访问 `save/`、`/_rmo/` 与隐藏路径，并保证映射后的对象键不越出游戏前缀。S3 故障返回明确的 5xx 并记录日志，缺失对象仍是 404。
- **只读数据模型**：`games` 表包含 `storage_kind`（`local` / `s3` / `smb` / `remote` / `pack` / `tar` / `zip` / `7z`）、`s3_bucket`、`s3_prefix`、`web_prefix`；非本地游戏的 `root_path` 保存规范的 `s3://<bucket>/<prefix>`、`smb://...`、`remote://...` 或压缩包地址用于唯一约束和管理端展示。游戏 key、存档、历史版本、快照、封面、评价、访问权限与插件存储全部保留在 SQLite / PostgreSQL 中，游玩过程不会写入这些存储源。
- **扫描与登记**：游戏管理页可在“本地目录 / SMB 网络共享 / 对象存储 / 远程存储节点”之间切换来源，输入桶内前缀或节点内相对目录后最多向下扫描两层（S3 受 `RMO_S3_PREFIX` 范围限制），读取 `package.json`、`System.json` 并识别图标；登记只写数据库不复制对象，重复前缀会被识别为已登记，刷新游戏信息也会重新读取远端元数据。游戏详情会显示存储类型、`s3://...` 等地址，并可“检查存储可用性”。
- **上传并切换**：本地游戏管理页提供“上传到对象存储”。服务端在后台遍历本地游戏目录，跳过桌面版 `save/`、`cheat-settings/`、`.git`、隐藏文件与 `node_modules` 等非运行内容，其余文件原样并发上传（大文件分片）；已完成且大小一致的远端对象会在重跑时跳过。上传后核对文件数量、总大小以及 `index.html`/核心 JS 存在，全部通过后在单个数据库事务中切换存储并清空相关缓存、记录审计日志（`game_upload_s3`）。失败不会切换；本地目录不会被删除或修改，但切换后游戏不再读取它，“导入原目录存档”按钮会禁用（需要在切换前完成本地存档导入）。从管理器移除游戏同样不会删除桶里的对象。
- **本地缓存与连接优化**：S3 游戏文件元数据、目录列表、404 负缓存和 ≤`-s3-cache-entry-mb` 的内容会写入有界内存缓存（总容量 `-s3-cache-mb`、TTL `-s3-cache-ttl-minutes`），并发同对象读取会合并回源；Linux 下 S3 连接启用 `TCP_QUICKACK`，避免 Garage 长连接上的小 Range 响应受 delayed-ACK 影响（约 40 ms）。管理员可通过 `GET /api/v1/admin/s3/stats` 查看 S3 请求数、错误数、收发字节和各类缓存命中/未命中统计；响应中的 `backends` 列出每个已配置的 S3 与远程节点后端的独立缓存统计。
- **集成测试**：`go test ./...` 默认跳过需要真实 S3 的用例；设置 `RMO_TEST_S3_ENDPOINT`、`RMO_TEST_S3_BUCKET`、`RMO_TEST_S3_ACCESS_KEY`、`RMO_TEST_S3_SECRET_KEY`（可选 `RMO_TEST_S3_REGION`、`RMO_TEST_S3_PATH_STYLE`、`RMO_TEST_S3_PREFIX`）后运行 `go test -run TestS3IntegrationGarage ./... -v`。测试只使用 `<RMO_TEST_S3_PREFIX>/it-*` 形式的独立前缀并在结束时清理，仓库不包含任何真实密钥；该用例对 Garage、SeaweedFS 等 S3 兼容服务通用（函数名沿用历史名称）。

### SeaweedFS 快速启动

官方镜像自带一体化 `mini` 模式（master + volume + filer + S3 gateway + Admin UI），适合单机/测试部署。准备凭证配置（来自 `deploy/seaweedfs.s3.json.example`，注意替换访问密钥）：

```json
{
  "identities": [
    {
      "name": "rmo",
      "credentials": [{"accessKey": "CHANGE_ME_ACCESS_KEY", "secretKey": "CHANGE_ME_SECRET_KEY"}],
      "actions": ["Admin", "Read", "Write", "List", "Tagging"]
    }
  ]
}
```

```bash
mkdir -p /srv/seaweedfs/data /srv/seaweedfs/etc
cp deploy/seaweedfs.s3.json.example /srv/seaweedfs/etc/s3.json
# 编辑 /srv/seaweedfs/etc/s3.json 替换密钥
podman run -d --name seaweedfs --network host \
  -v /srv/seaweedfs/data:/data:Z \
  -v /srv/seaweedfs/etc/s3.json:/etc/seaweedfs/s3.json:ro,Z \
  docker.io/chrislusf/seaweedfs:4.59 \
  mini -dir=/data -s3.config=/etc/seaweedfs/s3.json -bucket=rmo-test
```

启动后 S3 端点为 `http://127.0.0.1:8333`，桶 `rmo-test` 已自动创建；用以下参数启动 RMO（或对应 `RMO_S3_*` 环境变量）：

```bash
rmo -s3-endpoint http://127.0.0.1:8333 -s3-bucket rmo-test \
  -s3-access-key CHANGE_ME_ACCESS_KEY -s3-secret-key CHANGE_ME_SECRET_KEY \
  -s3-region garage -s3-path-style=true
```

说明：

- SeaweedFS 默认不限制签名 region；如果启动参数设置了 `-s3.region=us-east-1`，RMO 的 `-s3-region` 也必须改为 `us-east-1`。
- S3 网关端口默认 `8333`，Filer UI `8888`，Master UI `9333`；生产部署请限制这些端口只对内网/本机开放，桶不需要公开。
- 官方镜像 `/data` 同时保存卷数据和 filer 元数据，`-dir` 指向其他路径时仍需保留 `/data` 持久卷；不要用临时容器目录承载生产数据。
- 验证连通性：`RMO_TEST_S3_ENDPOINT=http://127.0.0.1:8333 RMO_TEST_S3_BUCKET=rmo-test RMO_TEST_S3_ACCESS_KEY=... RMO_TEST_S3_SECRET_KEY=... RMO_TEST_S3_PREFIX=rmo-test go test -run TestS3IntegrationGarage ./... -v`。
