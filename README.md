# RPG Maker Online

在浏览器里运行、管理多个 RPG Maker MV / MZ 游戏的自托管游戏管理器。

- **Go 单二进制服务**：管理器站点 + 各游戏独立子域或 `/play/<key>/` 路径前缀 + 静态资源 + 存档同步 API + SQLite / PostgreSQL。
- **Vue 3 管理端**：中文界面，游戏库、存档历史/导入导出、管理员扫描登记、用户管理。
- **游戏原文件零修改**：原地只读挂载，不复制、不覆盖；`index.html` 只在 HTTP 响应中注入运行时。
- **SMB / Windows 网络共享（UNC）**：Windows 上可直接把已由系统挂载并认证的 SMB 共享 UNC 路径（如 `\\192.168.1.5\Disk1\test`，同时支持 `//server/share/...` 与 `\\?\UNC\...` 写法）作为本地游戏目录扫描、登记、运行、转换压缩包与导入原目录存档；Linux / macOS 将 SMB/CIFS 挂载到本地目录后同样可用。RMO 不保存 SMB 账号或凭据，认证由操作系统负责。
- **数据库云端存档**：MV/MZ 的存档、`config`、`global`、自动存档与备份文件以原始格式保存在数据库（默认 SQLite，可通过 `-database-url` 切换到 PostgreSQL）；换浏览器登录同一账号即可继续游玩。
- **存档识别与迁移**：自动解析存档槽位、游玩时间、所在地图与队伍角色；管理员可一键把原游戏目录 `save/` 中的桌面存档导入云端。
- **整包存档快照**：把当前全部云端存档冻结为命名时间点，可下载整包 zip、从导出的快照 zip 导入为新的命名快照，或一键回滚（快照之后新增的存档会被移除，历史版本仍保留）。
- **自动快照与历史保留**：服务端按配置间隔为内容有变化的存档自动创建快照（带“自动”标记，超出保留数量自动清理最旧的自动快照）；可配置历史版本最大保留天数，避免旧版本长期堆积。
- **账号与配额**：用户可自行修改密码并退出其他设备；新密码默认至少 8 位（可配置）；管理员可为每个用户设置云端存档存储配额。
- **两步验证（TOTP）**：用户可在顶部栏绑定任意 TOTP 验证器应用，登录时需输入 6 位验证码或一次性恢复码；管理员可在用户管理页重置其他用户的两步验证。
- **审计与运维**：管理员可查看安全相关操作的审计日志、强制用户下线、下载在线数据库备份（SQLite/PostgreSQL 均导出为 SQLite 格式备份并可恢复）；单游戏运行诊断支持级别筛选、分页与清空。
- **游玩统计与封面**：按 30 秒心跳自动统计游玩时长，提供个人/全站每日柱状图与游戏/玩家排行；管理员可为任意游戏上传自定义封面（PNG/JPEG/GIF/WebP）。
- **国际化与主题**：管理端支持中文/English 即时切换（含 Element Plus 组件语言），首次访问会按浏览器语言自动选择中文或英文；所有模板文案、动态提示与共享标签均覆盖英文翻译，缺失翻译会由单测拦截。偏好保存在浏览器本地，支持深色/浅色主题切换。
- **插件存储云同步**：游戏运行时把非 RMO 的 `localStorage` 键和 IndexedDB（含 localforage）记录同步到云端，换设备启动时自动恢复。
- **管理员查看用户存档**：用户管理页可进入任意用户的存档页，查看/下载/删除其云端存档、恢复历史版本，以及下载/回滚/删除快照。
- **游戏评分与评价**：玩家可给每个游戏打 1-5 星并写评价，游戏库卡片与详情页展示平均分；管理员可在游戏详情中删除任意玩家评价并记入审计日志。
- **站点公告**：管理员在“公告管理”发布/停用公告，启用中的公告显示在管理器顶部横幅，玩家可逐条关闭，公告更新后会重新展示。
- **管理概览仪表盘**：集中展示用户、游戏、云端存档、评价、快照、活跃会话、数据库占用与全站游玩时长，并提供游戏游玩排行与最近管理操作。
- **游戏库增强**：支持按标签筛选，按评分、游玩时长排序，快捷查看评分分布，并在顶部展示“继续游玩”卡片快速接着上次进度。
- **存档对比与快照保护**：支持对比同一存档的历史版本或任意两个快照；快照可编辑名称/备注并锁定，锁定后不会被自动清理、自动快照数量上限或手动淘汰移除。
- **运行时云端偏好**：每用户+游戏的运行设置（触屏手柄显示/布局、按键映射、原生手柄开关）云端同步；支持 Web Gamepad API 原生手柄。
- **兼容性诊断与运行配置**：管理员可在游戏详情页查看插件请求最多的缺失 Node 模块汇总，并可为单个游戏禁用内置作弊 UI。
- **按游戏设置访问权限**：管理员可在游戏详情的“管理员信息”中把单个游戏设为“所有玩家”或“指定玩家”，可直接选择玩家，也可选择用户分组。受限游戏只对管理员、选中的玩家及授权分组内的成员出现在游戏库中，其他玩家的库列表、详情、图标、存档/快照/评价接口与启动入口统一按不可见处理；修改权限会立即失效该游戏正在进行的运行会话和待使用的启动票据，并记录审计日志。
- **用户分组 / 团队**：管理员在“用户分组”页创建、编辑、删除分组并维护成员；把分组授权给受限游戏后，成员变动立即生效，移除成员或删除分组会立即失效受影响游戏中的运行会话与待使用启动票据。分组名称不区分大小写且唯一，所有操作记录审计日志。
- **管理员游戏列表快捷操作**：游戏管理页展示每个游戏的访问状态（所有玩家 / 指定玩家），可按访问权限筛选，并可直接切换公开或受限。切换为公开会清空当前单独配置的玩家与分组授权；切换为受限后普通玩家不可见，直到在游戏详情中分配玩家或分组。
- **批量管理**：管理员可批量编辑游戏（启用状态、标签）、批量编辑/导入用户（CSV 文本），并可批量删除/导出存档与快照（管理员查看用户存档页同样支持）。
- **对象存储游戏库（S3 / Garage / SeaweedFS）**：可选配置 S3 兼容对象存储后，可扫描并登记桶内已有 MV/MZ 游戏，或把本地游戏在后台并发上传（大文件分片、失败可安全重跑）并切换为从对象存储读取。游戏资源仍由 RMO 代理并在校验运行 Cookie 后返回，桶无需公开；存档、历史、快照、封面与插件存储继续保存在数据库中，本地原目录完整保留。
- **自定义游戏压缩包（`.rmopk`）、直接读取 `.tar` 与网页上传创建游戏**：把整个游戏目录打包为单个文件（支持目录、zip、7z、tar、tar.gz、tar.zst、tar.bz2 输入转换），条目按需存储或 zstd 压缩，运行期按文件/HTTP Range 直接读取，不整体解压；未压缩 `.tar` 也支持直接扫描/登记/运行（本地或 S3 单对象），无需先转换。管理端可在“游戏管理”页直接上传外部 zip/7z/tar 等压缩包创建游戏（分片断点续传、主动取消、客户端 SHA-256 校验与服务端比对，上传/校验百分比与后台转换进度轮询，会话与偏移持久化到数据库，支持刷新页面或服务重启后继续，转换完成后自动登记为 `.rmopk` 游戏），也可对已有本地游戏、本地 tar、S3 目录型游戏与 S3 tar 一键“转换为压缩包”：本地游戏生成 `.rmopk`，S3 目录型游戏和 S3 tar 则在线生成并切换到 S3 单对象 `.rmopk`（原目录/原对象保留，S3 tar 单次流式下载后转换）；压缩包也可上传为 S3 单个对象并按 Range 读取。后台清理、自动快照与定时备份拥有各自独立的检查周期。格式规范、命令与性能对比见 [`docs/PACK_FORMAT.md`](docs/PACK_FORMAT.md)。
- **可安装的 PWA 管理端**：带图标、manifest 与 Service Worker，可添加到平板主屏幕并在断网时打开管理器外壳。

## 快速开始

环境要求：Go 1.26+（`go.mod` 要求 Go 1.26）、Node.js 20+（CI 使用 22）、pnpm 10（CI 与 Dockerfile 使用 10，更新的兼容版本也可用）、Chromium 内核浏览器（Chrome / Edge）。

```powershell
# 0. 克隆仓库后初始化子模块（作弊 UI 源码，已初始化可跳过）
git submodule update --init --recursive

# 1. 构建作弊 UI、前端与运行时（产物生成到 third_party/.../cheat 与 web/*/dist）
pnpm install
pnpm --dir web/runtime install
pnpm --dir web/admin install
pnpm run check

# 2. 测试并编译（作弊 UI 与前端产物通过 go:embed 一起打进 rmo.exe）
go test ./...
go build -o rmo.exe .

# 3. 启动（示例：把本机 C:\Games 作为游戏库根目录）
$env:RMO_LIBRARY_ROOTS = "C:\Games"
.\rmo.exe -data .\data
```

也可以直接运行 `.\build.ps1`（Windows）或 `./build.sh`（Linux / macOS / WSL / Git Bash）完成子模块初始化、依赖安装、构建、测试、编译；`build.sh` 支持通过 `RMO_OUTPUT` 指定输出路径，以及用 `GOOS` / `GOARCH` 交叉编译。`pnpm run build:cheat` 会在子模块缺少生成文件时自动安装依赖并构建；已存在生成文件时默认跳过，更新子模块后可用 `pnpm run build:cheat:force` 强制重建。生成的作弊 UI 文件被其子模块 `.gitignore` 忽略，但会被打包进 `rmo.exe`，运行时无需额外目录。

启动后：

1. 打开 <http://localhost:8080>，首次进入按提示创建管理员账号。
2. 进入 **游戏管理**，输入服务器上的游戏目录或 SMB/UNC 共享路径并点击 **扫描目录 / 扫描共享**（会自动查找两层目录内的 MV/MZ 游戏）。
3. 勾选检测到的游戏并 **登记所选**。
4. 回到 **游戏库**，点击 **开始游戏**，游戏会在新标签页以独立子域（默认）或路径前缀运行。

本地模式下游戏地址形如 `http://g8k2m4q.localhost:8080/`。`*.localhost` 会被现代浏览器解析到本机回环地址，无需配置 hosts。若不想配置泛域名，可使用 `-game-routing=path`（或 `both`），游戏地址变为 `http://localhost:8080/play/g8k2m4q/`；详见“路径模式”。

> 修改前端或运行时源码后需要重新执行 `pnpm run build` 再 `go build`，因为构建产物通过 `go:embed` 编进二进制。`web/admin/dist` 与 `web/runtime/dist` 不纳入版本控制（仅跟踪 `placeholder.txt` 供 `go:embed` 匹配）；全新克隆后也必须先执行 `pnpm run build`，否则 Go 测试或编译出的程序会因缺少前端/运行时产物而无法启动。

## 配置

所有配置都可通过命令行参数或同名环境变量（`RMO_*`）设置：

| 参数 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `-addr` | `RMO_ADDR` | `127.0.0.1:8080` | 监听地址；局域网访问需改为 `0.0.0.0:8080`（并配置域名，见下文） |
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
| `-backup-s3-bucket` | `RMO_BACKUP_S3_BUCKET` | 空 | 可选异地备份 S3 桶；自动备份完成后上传并保留最近 `-backup-keep` 份（复用 `-s3-endpoint`/`-s3-region` 与访问密钥，需同时配置 endpoint/access/secret） |
| `-backup-s3-prefix` | `RMO_BACKUP_S3_PREFIX` | 空 | 异地备份在 S3 桶中的对象前缀 |
| `-maintenance-minutes` | `RMO_MAINTENANCE_MINUTES` | `30` | 后台清理周期（分钟）：清理过期会话/上传任务/临时文件/孤立存档块并执行历史版本、诊断、游玩时长与审计日志保留策略；`0` 关闭周期清理 |
| `-snapshot-check-minutes` | `RMO_SNAPSHOT_CHECK_MINUTES` | `30` | 自动快照检查周期（分钟）；实际创建间隔由 `-auto-snapshot-hours` 决定，`0` 关闭周期检查 |
| `-backup-check-minutes` | `RMO_BACKUP_CHECK_MINUTES` | `30` | 定时备份检查周期（分钟）；实际备份间隔由 `-backup-hours` 决定，`0` 关闭周期检查 |
| `-api-timeout-minutes` | `RMO_API_TIMEOUT_MINUTES` | `5` | 管理器与运行时 API 常规请求的读取/写入超时（分钟）；无效或非正值回退默认 |
| `-long-op-timeout-minutes` | `RMO_LONG_OP_TIMEOUT_MINUTES` | `30` | 备份上传恢复、备份下载与压缩包上传等长操作的超时（分钟） |
| `-archive-upload-timeout-minutes` | `RMO_ARCHIVE_UPLOAD_TIMEOUT_MINUTES` | `60` | 上传游戏压缩包时请求体的读取超时（分钟） |
| `-game-stream-idle-timeout-minutes` | `RMO_GAME_STREAM_IDLE_TIMEOUT_MINUTES` | `0` | 大型游戏文件流式下载的写入空闲超时（分钟）：每次写入前重置截止时间，`0` 不限制 |
| `-pack-prefetch-workers` | `RMO_PACK_PREFETCH_WORKERS` | `4` | S3 目录型游戏转换为 `.rmopk` 时的并发预取 worker 数（1–32） |
| `-pack-prefetch-max-mb` | `RMO_PACK_PREFETCH_MAX_MB` | `8` | 转换 S3 目录型游戏时可并发预取的单文件大小上限（MiB）；更大的文件保持顺序流式读取 |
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
| `-s3-cache-mb` | `RMO_S3_CACHE_MB` | `128` | S3 游戏文件内容内存缓存总容量（MiB） |
| `-s3-cache-entry-mb` | `RMO_S3_CACHE_ENTRY_MB` | `8` | 单个 S3 对象可进入内容缓存的最大大小（MiB，同时受总容量限制） |
| `-s3-cache-ttl-minutes` | `RMO_S3_CACHE_TTL_MINUTES` | `5` | S3 文件内容缓存 TTL（分钟） |
| `-pack-dir` | `RMO_PACK_DIR` | `<data>/packs` | 管理端“转换为压缩包”生成的 `.rmopk` 存放目录 |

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

- 首次启动会在目标数据库的当前 schema（默认 `public`，也可通过连接参数 `search_path=...` 指定）自动建表、建索引并做增量列迁移；Playwright/测试可用 `search_path` 隔离数据。PG 模式保留与 SQLite 相同的版本号/配额/快照事务语义：写事务按资源域获取事务级 advisory lock（同一用户的写事务串行，不同用户并行），写连接池大小由 `-db-write-conns` 控制（设为 1 可回到单连接完全串行）；纯读查询使用独立连接池（`-db-read-conns`，设为 1 回退单连接）。
- 管理员 `GET /api/v1/admin/info` 会返回 `"database_driver": "postgres"` 或 `"sqlite"`；管理概览的数据库占用在 PostgreSQL 下取自 `pg_database_size(current_database())`。
- 内置“下载数据库备份”和“从备份恢复”在 PostgreSQL 下也可用：备份会把全部业务表一致性导出为 SQLite 格式文件供离线保存/迁移，恢复会校验该 SQLite 备份后在单个 PostgreSQL 事务内替换全部业务表并重置自增序列；恢复后同样清除所有会话并要求重新登录。也可继续使用 `pg_dump`/`pg_restore` 做数据库级运维。
- 测试 PostgreSQL 后端：`RMO_TEST_PG_URL='postgres://user:pass@127.0.0.1:5432/your_test_db?sslmode=disable' go test ./...`（目标库需有创建/删除 schema 权限；测试会为每个用例创建独立 schema 并在结束时清理，建议本地加 `&synchronous_commit=off` 加速）。

## SMB / 网络共享（UNC）

SMB 游戏库复用本地目录存储，不需要额外配置或第三方 SMB 客户端：Windows 下只要共享已由系统挂载/认证（资源管理器可访问，或服务账号已建立 SMB 会话），即可在管理端的 **游戏管理 → 扫描并登记游戏** 中选择 **SMB 网络共享**，或直接在本地目录中填入 UNC 路径。`RMO_LIBRARY_ROOTS` / `-library-roots` 也可预设多个共享根目录（用 `;` 分隔），例如：

```powershell
$env:RMO_LIBRARY_ROOTS = "\\192.168.1.5\Disk1\test"
.\rmo.exe -data .\data
```

- **路径写法**：支持 `\\192.168.1.5\Disk1\test`、`//192.168.1.5/Disk1/test` 与 `\\?\UNC\192.168.1.5\Disk1\test`，登记时会统一规范为标准 `\\server\share\...` 形式；也支持映射后的盘符（如 `Z:\Games`）。
- **功能一致**：扫描与登记、刷新元数据、运行期静态资源与 Range 读取、`save/` 只读导入、`.rmopk` / `.tar` 直接读取与转换压缩包、上传到 S3 等功能都与本地目录相同；游戏目录始终保持只读，存档仍保存在数据库。
- **操作系统负责认证**：RMO 不保存 SMB 用户名或密码。若以 Windows 服务方式运行，请确保运行服务的账号能够访问该共享（必要时通过服务账号或 `New-SmbMapping` 建立连接）；共享断开或无法访问时，扫描返回“无法访问目录”，游戏资源请求返回 5xx 而不是误报 404。
- **Linux / macOS**：先用 `mount.cifs` / `mount_smbfs` 等方式挂载到本地目录（例如 `/mnt/smb/test`），再把该挂载点作为本地目录或 SMB 共享目录使用即可；挂载选项需保证运行 RMO 的用户可读（建议只读挂载）。
- **集成测试**：`go test ./...` 默认跳过需要真实共享的用例；设置 `RMO_TEST_SMB_PATH` 指向可访问的共享根目录后运行 `go test -run TestSMBSharedGameFlow ./... -v`。测试会在该根目录下创建独立临时目录、复制合成 MV 夹具并验证扫描/登记/运行/刷新/导入存档/打包，最后自动清理（不会改动共享上的其他文件）。

## 对象存储（S3 / Garage / SeaweedFS）

本地目录仍是默认游戏存储；配置 `RMO_S3_*`（或对应 `-s3-*` 参数）后额外启用对象存储能力。未配置或 S3 暂时不可用时只会影响 S3 游戏，本地游戏仍正常运行，服务启动也不会因 S3 检查失败而中止（启动时会异步检查一次连通性与桶权限并记录日志）。兼容标准 S3 实现，已用 Garage 与 SeaweedFS 实测扫描、上传切换、分页列举、分片上传、Range 读取与删除。

- **文件布局**：游戏资源键为 `<游戏前缀>/<游戏内相对路径>`；例如 MZ 游戏首页在 `<前缀>/index.html`，MV 游戏在原目录 `www/` 下时 `www_prefix=www`，首页在 `<前缀>/www/index.html`。上传默认目标为 `<RMO_S3_PREFIX>/<游戏 key>/`（未配置前缀时为 `<游戏 key>/`）。
- **安全与边界**：桶无需公开、也不把 S3 地址暴露给浏览器；所有 `/_rmo/runtime` 资源请求由 RMO 校验运行 Cookie 后代理（支持 HEAD、Range、ETag、gzip 与有界的小文件/目录缓存）。继续阻止访问 `save/`、`/_rmo/` 与隐藏路径，并保证映射后的对象键不越出游戏前缀。S3 故障返回明确的 5xx 并记录日志，缺失对象仍是 404。
- **只读数据模型**：`games` 表通过 `ensureColumn` 增加 `storage_kind`（`local` / `s3`）、`s3_bucket`、`s3_prefix`、`web_prefix`；S3 游戏的 `root_path` 保存规范的 `s3://<bucket>/<prefix>` 地址用于唯一约束和管理端展示。游戏 key、存档、历史版本、快照、封面、评价、访问权限与插件存储全部保留在 SQLite 中，游玩过程不会写入 S3。
- **扫描与登记**：游戏管理页可在“本地目录 / SMB 网络共享 / 对象存储”之间切换来源，输入桶内前缀后最多向下扫描两层（受 `RMO_S3_PREFIX` 范围限制），读取 `package.json`、`System.json` 并识别图标；登记只写数据库不复制对象，重复前缀会被识别为已登记，刷新游戏信息也会重新读取 S3 元数据。游戏详情会显示存储类型、`s3://...` 地址，并可“检查存储可用性”。
- **上传并切换**：本地游戏管理页提供“上传到对象存储”。服务端在后台遍历本地游戏目录，跳过桌面版 `save/`、`cheat-settings/`、`.git`、隐藏文件与 `node_modules` 等非运行内容，其余文件原样并发上传（大文件分片）；已完成且大小一致的远端对象会在重跑时跳过。上传后核对文件数量、总大小以及 `index.html`/核心 JS 存在，全部通过后在单个数据库事务中切换存储并清空相关缓存、记录审计日志（`game_upload_s3`）。失败不会切换；本地目录不会被删除或修改，但切换后游戏不再读取它，“导入原目录存档”按钮会禁用（需要在切换前完成本地存档导入）。从管理器移除游戏同样不会删除桶里的对象。
- **本地缓存与连接优化**：S3 游戏文件元数据、目录列表、404 负缓存和 ≤`-s3-cache-entry-mb` 的内容会写入有界内存缓存（总容量 `-s3-cache-mb`、TTL `-s3-cache-ttl-minutes`），并发同对象读取会合并回源；Linux 下 S3 连接启用 `TCP_QUICKACK`，避免 Garage 长连接上的小 Range 响应受 delayed-ACK 影响（约 40 ms）。管理员可通过 `GET /api/v1/admin/s3/stats` 查看 S3 请求数、错误数、收发字节和各类缓存命中/未命中统计。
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

## 自定义压缩包格式（.rmopk）

把游戏目录合并为单个 `.rmopk` 文件可显著减少文件数量，同时保留按文件随机读取能力（HTTP Range 可直接读取 store 条目）。默认策略按内容自适应：PNG/OGG/M4A/WebM 等已压缩媒体与 RPG Maker 加密资源直接存储；其他条目先采样试压，满足最小收益才做 zstd，完整压缩收益不足时回退存储，因此默认以“减少文件数”为主，不会为了压缩媒体或无收益数据消耗运行时 CPU。打包时按路径排序条目、对相同内容去重，并在文本量足够且估算有净收益时用游戏自身 JSON/JS 等样本训练每游戏 zstd 字典（随包存储在固定头部之后）；索引与字典元数据写在 64 字节固定头部，S3 首次读取无需 HEAD/尾部请求。完整格式规范、校验规则、转换与性能对比见 [`docs/PACK_FORMAT.md`](docs/PACK_FORMAT.md)。

```bash
# 离线把游戏目录或 zip/7z/tar/tar.zst 转换为 .rmopk（默认按内容自适应压缩文本）
./rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk
./rmo pack -src /srv/games/MyGame.zip -out /srv/games/MyGame.rmopk

# 只减文件数、不压缩
./rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk -compress none

# 校验已有包（默认解码全部条目并核对大小与 CRC32；-quick 仅校验头部/索引/尾部/边界）
./rmo pack verify /srv/games/MyGame.rmopk
./rmo pack verify /srv/games/MyGame.rmopk -quick -json
```

`rmo pack` 构建完成后默认立即执行完整校验（`-verify=true`，可用 `-verify=false` 关闭）；`rmo pack verify` 失败时以非零退出码返回并指出首个损坏条目，便于在切换存储前发现传输或磁盘损坏。

- 管理端 **游戏详情 → 管理员信息 → 转换为压缩包** 可转换已有本地目录游戏（后台任务、进度轮询、完成后原子切换数据库存储类型并清空缓存）；原目录完整保留但不再被读取，切换前请先完成“导入原目录存档”。
- 扫描页支持识别 `.rmopk` 与未压缩 `.tar` 文件并原地登记；包内会跳过 `save/`、`cheat-settings/`、隐藏文件与 `node_modules`，自动剥离压缩包的单层/两层包装目录，并在写入前验证确实存在 `index.html` 与核心脚本。直接读取 `.tar` 时以 1MiB 窗口按需扫描 header 并用 Seek 跳过数据，包装目录前缀写入 `web_prefix`；`.tar.gz`/`.tar.zst` 仍需转换为 `.rmopk`。
- 本地 `.rmopk` 或 `.tar` 可像普通游戏一样切换到 S3：上传为单个对象后 `root_path` 为 `s3://<bucket>/<key>.rmopk`（或 `.tar`），运行期首次读取索引后按条目 Range 拉取，小文件进入现有 S3 内容缓存；S3 单对象 `.rmopk` 上的小文件读取还会按 256 KiB 对齐块预读并缓存相邻可缓存条目（块内无邻近小文件时保持精确 Range），减少冷启动 Range 请求数。S3 扫描也会发现 `.rmopk` / `.tar` 对象。
- 运行期读取继续经过统一 `gameFS`，静态资源、启动页注入、图标、作弊 UI 探测、运行时虚拟文件系统列目录与存档元数据识别都无需修改游戏包；存档/快照仍保存在数据库中。

## 工作原理

### 游戏运行与 NW.js 兼容层

RPG Maker MV/MZ 的桌面版依赖 NW.js。实测本地样本中，不少插件在加载阶段就调用 `require('nw.gui')`、`require('fs')`。运行时（`web/runtime`）在游戏脚本之前注入，提供：

- `nw` / `nw.gui`、`process`（含 `stdout`/`stderr`、`version`/`cwd`/`chdir`/`hrtime`/`memoryUsage`/`emitWarning`）、`Buffer`、`require` 白名单（`fs`、`fs/promises`、`path`、`buffer`、`os`、`util`、`util/types`、`events`、`crypto`、`zlib`、`stream`、`url`、`querystring`、`http`、`https`、`net`、`tls`、`dns`、`assert`/`assert/strict`、`constants`、`string_decoder`、`readline`、`tty`、`diagnostics_channel`、`perf_hooks`、`timers`/`timers/promises`、`async_hooks`、`v8`、`vm`、`cluster`、`worker_threads`、`stream/web`、`stream/consumers`、`dns/promises`、`module` 等），以及游戏目录内本地 JS/JSON/ESM 模块的同步 `require` 加载（支持相对路径、`package.json` 的 `main`/`exports`、`node_modules` 向上查找与 Windows 盘符路径；ESM 支持默认/命名/命名空间导入、`export * from`、`export * as ns from`、`export { ... } from`、动态 `import()` 与 `import.meta.url`/`dirname`/`filename`/`resolve`，模块引用改写会跳过字符串与注释避免误改）。
- **虚拟文件系统**：`<webroot>/save/**` 的读写进入内存并同步到服务端（支持嵌套子目录与 Unicode 文件名；存档总大小较大时启动包只下发元数据，首次读取时按需拉取）；游戏目录其他位置只读（按需同步读取原始资源并缓存命中/缺失结果，`readdir`/`stat` 可通过运行时目录接口列出真实资源目录，常用目录列表会在启动后异步预取）；`<webroot>/cheat-settings/**` 会镜像到该游戏子域的 `localStorage`，刷新页面后仍保留（作弊插件等工具自己的设置）；其余写入只存在于当前会话的临时内存，绝不写回磁盘。
- 引擎因此继续使用自身的存档格式与读写逻辑（MV 的 `.rpgsave`、MZ 的 `.rmmzsave` 及 `_` 备份等），服务端只保存原始字节，不解析、不改写存档内容。
- 原始游戏目录中的 `save/` 不会被静态服务或虚拟文件系统读取，避免与桌面版本地存档混淆。
- 兼容层实现了 `fs` 的 fd 读写（`readSync`/`writeSync`/`fstatSync`/`ftruncateSync`）与常用 `constants`（`O_*`/`S_IF*`/`F_OK` 等）、`fs.promises.open` FileHandle 与流、读写流、`watch`/`watchFile`/`fs.promises.watch`、`cpSync`、`opendirSync`、`mkdtempSync`、递归 `readdir`、`symlink`/`readlink`/`chmod`、`stat` 的 `bigint` 选项、稳定的虚拟 `mtime`/`utimesSync`；`crypto` 的 `createHash`（md5/sha1/sha256/sha384/sha512/sha3-224/256/384/512）、`createHmac`、`createCipheriv`/`createDecipheriv`（AES CBC/ECB/CTR/CFB/CFB8/OFB/GCM）、`pbkdf2`、`scrypt`、`randomBytes`、`randomFill`、`hash`；`zlib` 的 deflate/inflate/gzip/gunzip/unzip（同步、回调与流，deflate 使用 LZ77 + fixed Huffman 压缩）；`stream`/`stream/web`/`stream/consumers`、`http`/`https`/`net`/`tls`/`dns`（含 `dns/promises`）；`util` 的 `format`/`formatWithOptions`/`inspect`（含 `inspect.custom`）/`isDeepStrictEqual`/`promisify`/`callbackify`/`types` 与旧式类型判断、`assert` 常用断言与 `AssertionError`、`string_decoder`、`readline`、`tty`、`diagnostics_channel`、`perf_hooks`、`timers`/`timers/promises`（带 `ref`/`unref` 句柄与 `AbortSignal`）、`async_hooks` 的 `AsyncLocalStorage`/`AsyncResource`、`v8` 的 `serialize`/`deserialize`（JSON 兼容实现）与堆信息、`vm` 的 `Script`/`createContext`/`runInContext`/`runInNewContext`/`runInThisContext`/`compileFunction`（轻量沙箱实现，无超时中断）、`cluster` 主进程标识与事件方法（`fork` 明确报错）、`worker_threads` 主线程标识、`buffer` 的 `Blob`/`File`/`atob`/`btoa`、`module.createRequire`/`isBuiltin`；`nw.Menu` 弹出菜单、`nw.Tray`（浏览器内悬浮托盘按钮 + 菜单）、`nw.Screen` 屏幕信息、`nw.Window.getAll` 与 `loaded`/`document-start`/`document-end` 事件、`nw.App` 事件方法、`nw.Shortcut` 全局快捷键与子窗口基础行为。启动后还会异步预取 `data/*.json` 等常用资源以预热 HTTP 缓存，缓解首次同步读取的延迟。`window.__RMO__.version` 与 `window.__RMO__.metrics()` 可用于调试运行版本、启动/页面加载耗时、FPS、同步状态、待上传文件、诊断队列、堆内存与虚拟文件系统内存统计；运行时的资源缓存采用有界 LRU（默认最多 1024 项/32 MB），目录缓存与缺失资源集合也有上限，避免长时间游玩时无限增长。
- 运行诊断按批上报（`POST /_rmo/api/events` 同时兼容单条与 `{events:[...]}` 批量格式），自动捕获 `console.error` / `console.warn`（跳过 `[RMO]` 内部日志）、未捕获异常和 Promise rejection，并在页面离开时用 `sendBeacon` 补发。

### 内置作弊 UI（Cheat UI，已打包进 rmo.exe）

[RPG-Maker-MV-MZ-Cheat-UI-Plugin-Plus](https://github.com/233lol/RPG-Maker-MV-MZ-Cheat-UI-Plugin-Plus) 以 Git 子模块 `third_party/cheat-ui` 的形式集成，构建产物通过 `go:embed` 直接打进 `rmo.exe`。启动后**无需任何参数**，所有已登记游戏在浏览器中按 <kbd>Ctrl</kbd>+<kbd>C</kbd> 即可呼出/关闭作弊窗口（<kbd>Ctrl</kbd>+<kbd>P</kbd> 功能查找等快捷键同样可用）；游戏内还会在设置齿轮旁显示独立的 **作弊** 悬浮按钮，触屏平板可直接点击打开。

- **零配置、零修改**：RMO 直接从二进制内的嵌入文件系统响应 `/cheat/*`，由 `runtime.js` 按启动数据中的作弊开关动态加载入口，不写入游戏目录，也不修改 `main.js` 或任何原文件。
- **资源来源优先级**：
  1. 显式 `-cheat-dir`（或 `RMO_CHEAT_DIR`）指向的磁盘目录（覆盖内置版本）；
  2. 游戏 web 根目录里已有的 `cheat/init/import.js`（游戏目录内安装的版本优先）；
  3. 内置嵌入的作弊 UI。
  当 `main.js` / `index.html` / `FOSSILindex.html` 已包含 `cheat/init/import.js` 引用时不会重复注入。
- **直接访问 Web 资源**：游戏地址（独立子域或 `/play/<key>/` 路径前缀）下的 `/cheat/init/import.js`、`/cheat/init/setup.js`、`/cheat/version.js`、`/cheat/standalone.html`、`/cheat/map.html` 及 CSS/字体/chunk 均由 `rmo.exe` 内置提供。
- **独立窗口 / 地图窗口**：作弊 UI 的 `standalone.html`、`map.html` 等 HTML 响应同样会注入 `/_rmo/runtime.js`，弹窗复用游戏窗口的 `nw` / `process` / `require` / 虚拟文件系统。
- **隐藏输入框兼容**：部分游戏/插件（如姓名输入辅助）会把焦点留在屏幕外的隐藏 `<input>` 上；运行时会把 Ctrl/Alt 等快捷键事件重定向到 `window`，确保此类游戏里 <kbd>Ctrl</kbd>+<kbd>C</kbd> 仍能正常呼出作弊窗口。
- **设置持久化**：插件数据（快捷键、外观、存档时间机器、快照等，位于 `<webroot>/cheat-settings/`）按游戏保存在浏览器 `localStorage`（路径模式下通过 `rmo:g:<key>:` 命名空间隔离），不进入云端存档数据库；清除站点数据会重置这些设置。游戏存档本身仍走云端同步。
- **禁用 / 更换版本**：`-no-cheat`（或 `RMO_NO_CHEAT=true`）可禁用内置作弊 UI；更新子模块后运行 `git submodule update --remote third_party/cheat-ui`、`pnpm run build:cheat:force` 并重新 `go build` 即可升级内置版本。
- **说明**：生成的作弊 UI JS 被其子模块自身 `.gitignore` 忽略，因此新克隆的子模块必须经过一次构建（`pnpm run build` / `pnpm run build:cheat` / `.\build.ps1` 已自动处理）才会被嵌入二进制；若未构建，RMO 会自动回退为不加载内置作弊 UI，不影响游戏运行。

默认（`-game-routing=host`）下每个游戏运行在独立子域，拥有独立的运行 Cookie 和同源策略边界；管理器的登录 Cookie 不会被游戏页面访问。

### 路径模式

设置 `-game-routing=path` 或 `-game-routing=both` 后，每个游戏也可以通过管理器同域的路径访问，例如 `https://rmo.example.com/play/<key>/`。适合无法配置泛域名解析/通配证书、只能通过 IP 或单个域名访问的环境。要点：

- 启动票据重定向到 `/play/<key>/_rmo/enter?ticket=...`；运行 Cookie `_rmo_rt` 使用 `Path=/play/<key>/`，不同游戏互不共享，管理器 API 也不会收到。
- 页面注入的 `/_rmo/boot.js`、`/_rmo/runtime.js`、启动数据的 `apiBase` 与静态资源请求全部自动带上前缀；`/play/<key>` 会以 308 跳转到 `/play/<key>/`，保证相对资源路径解析正确。
- 浏览器 `localStorage`、`sessionStorage` 与 IndexedDB 按 origin 隔离而非按路径隔离。运行时在路径模式下会在游戏脚本执行前安装作用域封装：localStorage/sessionStorage 键添加 `rmo:g:<key>:` 前缀，IndexedDB 数据库名同样加前缀，`indexedDB.databases()` 只暴露当前游戏的库；弹窗/独立页面也会通过 `opener` 或脚本地址推断前缀并安装相同封装。管理端自身的存储键、不同游戏的插件存储不会互相串扰，`storage_sync.ts` 上报云端的逻辑键名保持不变。
- 管理器 PWA 的 Service Worker 会跳过 `/play/`；若自定义 `-game-path-prefix`，其页面导航仍由网络优先处理，但不会被排除在页面缓存之外。
- 路径模式与管理器同源：游戏内脚本可以读取与管理器共享的 origin 存储，并可携带管理器的 `rmo_session` Cookie 调用 `/api/v1/*`。这只适合受信任的游戏/内部部署；需要隔离不可信游戏时请使用子域模式。
- 路径模式要求游戏使用相对路径加载资源（RPG Maker MV/MZ 默认如此）。若游戏或插件把资源写成根绝对路径（如 `/img/...`、`/data/...`、`/audio/...`），运行时会自动补全游戏前缀：服务端改写游戏 HTML 返回（`src`/`poster`/`srcset`、`<link href>`、内联与外部 CSS 的 `url()`/`@import`）以及 CSS 文件里的根绝对路径，客户端也会改写运行期 `XMLHttpRequest`、`fetch`、图片/媒体/脚本/iframe/输入/轨道/嵌入元素的 `src`、`poster`、`srcset` 与 `<link href>`，拦截 `setAttribute`、`style` 属性及 `CSSStyleDeclaration`（`setProperty` 与常用 `url()` 属性）、`innerHTML`/`outerHTML`/`insertAdjacentHTML`/`document.write`、`new Audio`/`new Image` 中的根绝对路径，并通过 MutationObserver 与 `CSSStyleSheet` 的 `insertRule`/`replaceSync`/`replace` 拦截动态插入的 `<style>` 及 CSSOM 样式中的根绝对路径，连开放 Shadow DOM（含后续 `attachShadow` 创建的根）中的动态样式与 `innerHTML` 也会被观察和改写；作弊 UI 的 `standalone.html`/`map.html` 等子窗口也会基于父窗口或脚本地址安装同样的路径模式改写。虚拟文件系统、引擎存档与存档同步 API 不受影响。
- 从子域模式切换到路径模式时，浏览器本地存储属于不同 origin，本地未同步日志和作弊插件设置不会自动迁移；已同步到云端的存档与插件存储会在路径模式下重新恢复。

### 启动流程

1. 管理器中点击“开始游戏”，向管理器提交一次性、2 分钟有效的启动票据。
2. 重定向到 `http://<key>.<domain>/_rmo/enter?ticket=...`（路径模式下为 `/play/<key>/_rmo/enter?ticket=...`），校验票据后设置该游戏作用域的 `HttpOnly` 运行 Cookie，再跳回游戏根地址 `/`（路径模式为 `/play/<key>/`）。
3. 服务端读取原始 `index.html`，仅在响应中注入：
   - `/_rmo/boot.js`：设置 `window.__RMO_BOOT__`，包含当前用户、游戏信息、运行会话以及该游戏全部存档文件快照（base64）；响应带 `ETag`（`private, no-cache`），存档/插件存储未变化时通过 `304` 复用，服务端也会缓存已生成的启动包；
   - `/_rmo/runtime.js`：运行时桥接脚本。
4. 运行时先恢复虚拟文件系统，再让游戏脚本执行。

### 存档同步

- 每个存档文件独立版本号。写入/删除都携带 `X-RMO-Base-Version`，服务端在事务中比对版本；版本不一致返回 `409`。
- 文件列表与其他设备/标签页冲突时，游戏右下角状态条显示 **存档冲突**，弹窗提供：
  - 用本地版本覆盖云端（服务端生成新版本，旧版本仍保存在历史中）；
  - 下载云端当前版本用于对比/留底；
  - 下载本地副本；
  - 放弃本地更改并重新加载。
- 每个文件保留最近 `history-keep` 个历史版本，可在管理器的 **存档管理 → 历史** 中下载或恢复。
- 存档内容按 SHA-256 去重保存在 `save_blobs`：当前存档、历史版本与快照只保存哈希引用，相同内容（例如未变化的槽位被重复快照）不会重复占用数据库空间；不再被任何存档、版本或快照引用的内容块会由后台维护任务清理。
- 已删除文件以墓碑（tombstone）形式保留版本号，并随启动快照下发，因此新开的页面可以正确重建同名存档而不会误报冲突。
- 已删除文件可以在历史弹窗中恢复。
- 管理端删除/恢复/导入与运行中的游戏同时操作时，运行端通过版本号检测冲突，不会静默覆盖。

**写入时机说明**：MV 的 `StorageManager.save` 是同步 API，浏览器无法在游戏调用栈里等待网络返回。运行时采用：

1. 内存立即可见；
2. 写入 `localStorage` 待同步日志（超过约 1 MB 的文件使用 IndexedDB 日志）；
3. 后台顺序同步到服务端，状态条实时显示“正在同步 / 云端已同步 / 同步失败 / 冲突 / 已暂停”以及分块上传进度百分比；
4. 同步成功后清除日志；失败时自动退避重试，并可点击状态条手动重试；
5. 页面关闭前若有未同步内容会触发浏览器离开确认；网络中断后刷新页面，日志会在启动时同步恢复并重新上传，不会丢失。
6. 窗口重新获得焦点、切回前台或网络恢复时，运行时会轻量拉取云端存档列表：其他设备修改或删除且本地没有未同步改动的文件会自动更新/移除；本地有改动的文件仍走正常上传与冲突处理。同一游戏的其他标签页通过 `BroadcastChannel` 互相通知并拉取变化。
7. 同步请求带超时；配额不足、文件名非法等 4xx 错误会停止自动重试并在状态提示中显示服务端原因；单个存档冲突不会阻塞其他存档继续同步。状态条会显示待上传文件数/字节数、待上传文件名、分块上传进度百分比及最近同步时间，多个冲突排队时也会显示剩余数量；冲突弹窗可在线对比本地与云端文本差异（二进制显示大小、首个差异偏移与十六进制片段）。设置面板支持暂停/继续同步与逐个取消待上传存档。
8. 同一游戏的多个标签页通过 Web Locks 串行化同步操作，并通过 `BroadcastChannel` 互相拉取更新；存档上传会自动尝试 gzip 压缩（> 8 KB 且确实变小时），超过 512 KB 的存档使用 512 KB 分块上传（分块前同样先 gzip；服务端持久化临时会话，网络中断后按已接收偏移断点续传并自动提交，过期会话由后台维护任务定期清理）。文本类多行存档若冲突双方修改的区域不重叠，会先尝试保守的 3 路行级自动合并，失败时再进入冲突弹窗。页面隐藏或长时间无操作（约 2 分钟）期间不计入游玩时长。
9. 插件存储冲突使用游戏内自定义弹窗逐个询问：用本地版本覆盖云端或采用云端版本；设置面板显示云端条目数、待上传存档列表（可取消单个排队改动），并提供需确认的“清除插件存储”操作；IndexedDB 写入会按变更的 store 增量扫描同步。存档文件名支持 Unicode 与最多 8 层 `save/` 子目录，管理器 zip 批量导入也会保留嵌套路径。

MZ 的保存链路本身是 Promise，但运行时仍按同一套机制处理以保持一致。数据库始终是已确认存档的事实来源，本地日志只是待上传队列。

### 存档管理

- 详情页列出云端全部存档文件（含已删除墓碑），支持下载、删除、历史版本下载/恢复；存档列表、普通详情快照列表与管理员用户存档页的存档/快照列表超过 20 条时自动分页（默认 50 条/页，可切换 20/50/100/200，勾选通过保留选择跨页保持）。
- **槽位识别与摘要**：列表会区分槽位、自动存档、配置、全局读档信息和插件数据，并尽量从引擎格式中提取：
  - 游玩时间（`system._framesOnSave`，按 60 帧/秒换算）；
  - 当前地图名（优先使用存档中的动态显示名 `map._displayName`，否则回退 `data/MapInfos.json` + `map._mapId`）；
  - 队伍成员（`party._actors`；优先使用存档中运行时角色名 `actors._data[id]._name`，否则回退 `data/Actors.json`，仍缺失则显示“角色 N”）；
  - 保存时间（优先取 `global` 存档中的时间戳）。
  - MV 使用 LZString Base64 解压，MZ 使用 zlib 解压，均在 Go 服务端完成；无法识别的自定义/插件存档只显示基础信息，不影响同步；无法解析的槽位/自动存档会标记为“未识别存档格式”。解析结果按文件哈希缓存。
- **导出全部** 将当前有效存档打包为 zip；**导入存档 / zip** 可多选桌面版 `save/` 目录下的原始文件，或直接上传包含存档文件的 zip 压缩包（压缩包内的目录、`__MACOSX` 等非存档文件会被自动跳过），导入为一个新版本。zip 上传会先写入临时文件并完整校验条目与体积，再逐个解压导入（总解压上限默认 128 MB，且始终至少允许单个存档上限大小），避免大压缩包占用大量内存。
- **导入原目录存档（管理员）**：详情页“管理员信息”卡片中的按钮会以只读方式读取原游戏 `save/` 目录（MV 为 `www/save/`，MZ 为根目录 `save/`），把其中合法的存档文件导入/覆盖到当前管理员的云端存档；内容未变化的文件会跳过，被覆盖的旧云存档保留在历史版本中。`Telegram@smzmj` 等不符合命名规则的文件或目录会被跳过并列在结果中。原始文件不会被修改或删除，适合把已有的桌面版进度迁移到云端。
- **整包快照（时间点备份）**：详情页的“存档快照”区域可以把当前全部有效云端存档冻结成一个命名快照（可写备注）。之后可以：
  - 下载快照为 zip（与“导出全部”相同结构）；
  - 一键回滚：快照内文件恢复为当时内容（生成新的版本号，来源记为“快照回滚”，旧版本仍留在历史中），快照之后新增的存档会被删除（同样保留历史版本）；
  - 下载快照 zip 保存到本地；也可以点击“导入快照”上传之前下载的快照 zip（或同格式的自制 zip），服务端会校验压缩包条目路径、大小与配额后创建为一个新的手动快照，不会修改当前云端存档，名称/备注可填写或使用默认的“导入快照 时间”。
  - 删除不再需要的快照。每个游戏默认最多保留 `20` 个快照，由 `-snapshot-limit` 控制。
  - 快照按账号和游戏隔离；与历史版本不同，快照不会因为文件被多次保存而被自动清理。
- **自动快照与历史保留**：服务启动后及后台维护周期（每 30 分钟）会检查自动快照任务。默认每 24 小时（`-auto-snapshot-hours`）为每个有有效存档的用户/游戏检查一次，只有当前存档内容与最近一次自动快照不同才创建名为“自动快照 时间”的快照；自动快照超过 `-auto-snapshot-keep` 个时清理最旧的自动快照。设置 `-auto-snapshot-max-mb` 后还会限制每个用户/游戏自动快照的总逻辑大小，超出时优先清理最旧的未锁定自动快照，手动快照、已锁定快照与最近一次自动快照不会被容量淘汰。手动创建快照达到 `-snapshot-limit` 上限时会优先淘汰最旧的自动快照，自动快照在名额被手动快照占满时跳过。历史版本按 `-history-keep` 保留；设置 `-history-file-max-mb` 后单个存档文件的历史版本总大小超出上限时会删除最旧版本（始终保留最新版本）；设置 `-history-max-age-days` 后，后台维护任务还会删除超期的历史版本。上述容量上限在写入时生效，并由后台维护任务对已有数据补做裁剪。
- **存储配额（管理员）**：用户管理页会显示每个用户当前云端存档占用与配额，以及有效存档、历史版本、存档快照、插件存储的全生命周期逻辑占用明细；管理员可以按 MB 设置上限（`0` 表示不限制）。玩家可在顶部栏“存储占用”查看自己的同样明细（`GET /api/v1/me/storage`）。超出配额后，新的游戏内存档写入、导入和历史恢复会被拒绝，已有存档与快照仍可读取/下载；删除存档会立即释放配额。
- **自助修改密码**：顶部栏“修改密码”可校验当前密码后设置新密码，同时保留当前设备登录、强制退出该账号的其他管理器会话与全部游戏运行会话。
- **两步验证（TOTP）**：顶部栏“两步验证”会生成 Base32 密钥与 `otpauth://` 链接（可手动添加到 Google Authenticator、Microsoft Authenticator、1Password 等验证器应用），输入验证器中的 6 位验证码后启用，并一次性展示 8 个恢复码。启用后登录时，密码校验通过不会立即创建会话，而是返回 5 分钟有效的登录验证挑战；第二步需提交验证器 6 位验证码（允许前后 1 个 30 秒时间窗）或恢复码（每个恢复码只能使用一次）。关闭两步验证需要输入当前密码确认；管理员可在用户管理页重置其他用户的两步验证（不能通过管理接口重置自己）。启用与关闭操作会记入审计日志，用户列表会显示 `2FA` 标记。
- **登录设备管理**：顶部栏“登录设备”列出当前账号未过期的管理器会话及其 IP、浏览器标识、登录时间与最近活跃时间；可单独让某台其他设备退出登录，当前设备需使用“退出”按钮。
- **管理员强制下线与密码重置**：用户管理页可对任意其他用户点击“强制下线”，立即吊销其全部管理器登录会话并终止正在运行的游戏会话；管理员重置用户密码时也会自动吊销其已有会话。
- **数据库在线备份与恢复**：管理员在游戏管理页点击“下载数据库备份”，服务端会生成一致性备份（包含账号、游戏登记、存档、历史版本与快照）并下载：SQLite 通过 `VACUUM INTO` 在独立连接上生成文件，PostgreSQL 通过逻辑导出生成同格式的 SQLite 备份文件，不会长时间阻塞请求；后台维护任务还会按 `-backup-hours` 自动写入 `-backup-dir` 并保留最近 `-backup-keep` 份。游戏管理页“从备份恢复”可上传 SQLite 备份文件（支持旧明文备份与`.db.enc` 加密备份），服务端会先在临时副本上校验完整性、迁移到当前结构并确认包含用户账号，再在单个事务内替换全部业务表（PostgreSQL 下同步重置自增序列）；恢复成功后清空所有登录会话并清除内存缓存，需要重新登录。配置 `-backup-encryption-key` 后，定时备份与“下载数据库备份”都会用 AES-256-GCM + Argon2id 加密（分块认证、头部与结束帧防篡改/截断），恢复时若备份已加密但服务器未配置相同密钥会拒绝导入。配置 `-backup-s3-bucket` 后，自动备份会额外上传到 S3 异地桶并按 `-backup-keep` 清理旧对象；管理概览页显示上次备份时间、文件大小、加密/异地状态以及过期或失败告警。
- **审计日志（管理员）**：管理端“审计日志”页记录登录成功/失败、退出、改密、撤销登录设备、用户增删改、配额变更、重置密码、强制下线、游戏登记/移除/刷新、原目录导入、数据库备份、存档导入/导出/删除/恢复与快照操作，最多保留最近 5000 条，支持分页加载。
- **运行诊断增强**：游戏详情页“最近运行诊断”支持按错误/警告/信息筛选、分页加载更多以及管理员一键清空（`GET/DELETE /api/v1/admin/games/{id}/events`）。
- **游玩时长统计**：游戏页面可见时运行时每 30 秒发送一次心跳，服务端按上次心跳间隔（单次最多 180 秒）累计到 `user_games.playtime_seconds` 与 `playtime_daily`；“游玩统计”页提供最近 7/14/30/90 天的每日柱状图、各游戏时长与启动次数，管理员可切换查看全站游戏排行与玩家排行。
- **自定义游戏封面**：管理员在游戏详情“编辑游戏信息”中可上传（最大 2 MB、自动嗅探 PNG/JPEG/GIF/WebP）或移除自定义封面；封面保存在 `game_covers` 表，存在时优先于游戏原目录图标并通过 `/api/v1/games/{id}/icon` 带 ETag 输出，移除后自动回退原目录图标。
- **管理端国际化与主题**：`web/admin/src/i18n.ts` 提供以中文文案为 key 的轻量 i18n（缺失英文时自动回退中文），`theme.ts` 管理深色/浅色主题；顶部栏可一键切换语言与主题，偏好保存在 `localStorage`（`rmo_locale` / `rmo_theme`），`index.html` 内联脚本避免主题闪烁。API 错误响应统一为 `{error, code}`，并按 `Accept-Language` 返回中文或英文文案；运行时状态条、冲突弹窗与触屏虚拟手柄也跟随浏览器语言显示中文/英文。
- **插件存储同步**：运行时 `storage_sync.ts` 把所有非 `__rmo_*` 的 `localStorage` 键以 `ls:<key>`、把非 RMO 的 IndexedDB 数据库（如 localforage）记录以 `idb:<db>/<store>/<key>` 与 `idbmeta:` 模式定义同步到服务端 `game_storage` 表；启动快照 `window.__RMO_BOOT__.storage` 会先同步恢复 localStorage，再异步恢复 IndexedDB。每键独立版本，冲突时逐个询问用户选择本地覆盖或云端版本；默认限制为最多 500 条 / 总计 4 MB / 单条 256 KB（可用 `-storage-max-entries` / `-storage-max-total-kb` / `-storage-max-value-kb` 调整），运行设置面板显示当前占用与上限，支持 Map/Set/RegExp/Date/TypedArray/BigInt/Blob/File 等值（通过异步编码）。
- **管理员用户存档管理**：`/api/v1/admin/users/{id}/games` 返回目标用户各游戏存档统计，`/api/v1/admin/users/{id}/games/{gid}/saves/...` 与 `/snapshots/...` 支持列表、下载、删除、历史版本与恢复、快照下载/回滚/删除；前端“用户管理 → 存档”进入目标用户存档页，所有写操作记入审计日志。
- **登录失败限流**：同一来源 IP 或同一账号（不区分 IP）在锁定窗口内连续输错密码或两步验证码达到阈值（默认 10 次）都会被临时锁定（默认 5 分钟），返回 HTTP 429。账号维度可阻止攻击者更换 IP 对单个账号持续爆破；成功登录会清除对应 IP 与账号的计数。可通过 `-login-max-fails 0` 关闭限流。服务位于反向代理后时请用 `-trusted-proxies` 配置代理地址或网段，限流与审计会使用 `X-Forwarded-For` 中最右侧的可信链路外客户端 IP；未配置可信代理时始终使用直连地址，客户端无法伪造请求头绕过限流。开放注册时可设置 `-register-max-per-hour` 按客户端 IP 限制注册频率，并可用 `-register-invite-code` 要求注册时填写邀请码。
- **游戏评分与评价**：`game_reviews` 表按 `(game_id, user_id)` 保存每位玩家对每个游戏的一条评价（1-5 星，可选最多 500 字评论）。`POST /api/v1/games/{id}/review` 提交或更新、`DELETE` 删除自己的评价，`GET /api/v1/games/{id}/reviews` 列出评价与平均分；`GET /api/v1/games/{id}` 与游戏列表也会返回 `rating_avg` / `rating_count` / `my_review`。管理员可用 `DELETE /api/v1/games/{id}/reviews/{userId}` 删除任意玩家评价并记入审计日志。详情页可评分、改评、删评；游戏库卡片展示评分并支持按评分排序。
- **站点公告**：`announcements` 表保存标题、内容、级别（`info` / `success` / `warning` / `error`）与启用状态。登录用户通过 `GET /api/v1/announcements` 获取最多 5 条启用公告，管理器顶部横幅可逐条关闭（`localStorage` 记录 `rmo_dismissed_announcements` 的 `id -> updated_at`，公告更新后会重新展示）；管理员在“公告管理”页通过 `GET/POST /api/v1/admin/announcements` 与 `PATCH/DELETE /api/v1/admin/announcements/{id}` 维护，写操作记入审计日志。
- **管理概览仪表盘**：`GET /api/v1/admin/overview` 汇总用户/管理员/禁用数、游戏数与启用数、有效云端存档数与字节数、历史版本/快照/插件存储的逻辑字节数、评价与平均分、生效公告、活跃管理会话/运行会话、去重内容块数量与体积、全站游玩时长、错误诊断数、数据库文件占用、启动包/摘要缓存统计、游戏游玩排行（前 5）、最近 8 条审计记录与备份健康状态；“管理概览”页展示存储容量构成（有效存档/历史版本/快照/插件存储/去重内容块）、备份时间与加密/异地/过期告警，并提供快捷入口与下载数据库备份。后台维护任务对已有自动快照和历史版本按容量上限批量裁剪（每用户一个事务）。
- **标签筛选与排序**：游戏库工具栏汇总各游戏标签，支持点击标签筛选（可与搜索/收藏/玩过组合），并支持按评分最高、游玩时长、存档最多、名称等排序。
- 注意：游戏内读档列表由引擎的 `global` 存档维护。单独删除/恢复某个槽位后，游戏内列表可能要等 `global` 刷新；整批导入/导出的语义更一致。界面中对此有提示。

## 平板与触屏支持

### 管理器界面

- 响应式布局：iPad / Android 平板横屏（如 1024×768）与竖屏（768×1024）均无页面级横向溢出；游戏库自动排成 2–3 列，详情页统计卡片自适应列数，表格在窄屏内横向滚动。
- 触控优化：粗指针设备自动增大按钮、输入框、导航项和分页切换的点击区域；关闭触屏上容易“粘住”的卡片悬停位移效果；弹窗上边距缩小，给横屏留出更多空间。
- 移动端管理端：窄屏下页面标题与操作按钮自动换行，表格取消右侧固定操作列改为整表横向滑动，表单项、分页和批量操作栏自适应宽度；弹窗与确认框按视口宽度铺开并限制最大高度，长表单在弹窗内部滚动。
- 支持刘海/圆角屏安全区域（`env(safe-area-inset-*)`）与 `viewport-fit=cover`；“添加到主屏幕”后以独立窗口运行。

### 安装到主屏幕（PWA）

管理器站点提供 `manifest.webmanifest`、192/512 图标、maskable 图标与 `apple-touch-icon`。Chrome / Edge 地址栏会出现“安装应用”，iPadOS / Android 浏览器可通过“添加到主屏幕”以独立窗口打开管理器；安装后的 PWA 优先以 `fullscreen` 模式启动（`display_override: ["fullscreen", "standalone", "minimal-ui"]`），在 Android 上可避开普通 Chrome 标签页通过 Fullscreen API 进入全屏时浏览器自带的底部“退出全屏”提示。普通浏览器标签页里由 Fullscreen API 触发的该提示属于 Chrome 原生界面，网页无法隐藏。

Service Worker（`/sw.js`）只在生产构建中注册：

- 页面导航采用网络优先，离线时回退到已缓存的管理器外壳；
- 带哈希的 `/assets/*`、图标和 manifest 采用缓存优先；
- 不拦截 `/api/`、`/launch/`、`/play/` 和游戏运行路径 `/_rmo/`，因此登录、存档同步和游戏运行始终访问实时服务端；
- 离线能力仅覆盖管理器界面外壳，离线时游戏无法运行，联网后重新登录即可。
- Service Worker 的缓存版本号在构建时由所有管理端构建产物（JS/CSS/HTML/manifest/图标，不含 `sw.js` 自身）的内容哈希自动生成并注入，无需手工递增版本号，构建检查脚本会校验注入结果。

### 游戏内虚拟手柄

运行时会在注入的首页中把 viewport 规范为 `width=device-width, initial-scale=1, viewport-fit=cover`，让引擎按平板实际宽度缩放画布；并在右下角提供**触屏虚拟手柄**：

| 按键 | 映射键码 | 说明 |
|---|---|---|
| 方向键 | ↑↓←→ | 移动、菜单光标，可多指组合斜向移动 |
| A 确认 | Z (90) | 确定、交互、对话 |
| B 取消 | X (88) | 取消、返回、打开菜单 |
| 菜单 | Esc (27) | 地图菜单 / 取消 |
| 加速 | Shift (16) | 按住加速移动，可与方向键同时按 |

- 触屏设备默认显示；触控笔记本（鼠标为主）默认隐藏，可点击底部“手柄”按钮随时开启；显示/隐藏的选择按游戏保存在 localStorage。
- 多指同时按住（例如方向 + 加速）通过 Pointer Events 独立跟踪，每个手指单独释放；窗口失焦或切到后台时自动松开所有按键，避免“卡键”。
- 同步状态条在虚拟手柄显示时自动移到右上角，不与按键重叠；竖屏时顶部提示“横屏游玩体验更佳”。
- 运行设置（齿轮）支持调整触屏手柄大小（小/中/大）、透明度（低/中/高）、布局、按键映射、单键大小覆盖（特小/小/中/大/特大）、自定义额外按键（键码:标签，最多 16 个）、原生手柄独立键位（A/B/X/Start/方向/肩键/扳机/返回键/摇杆按下，左右摇杆均可移动）、摇杆死区/震动、显示 F5/F8 调试键、隐藏同步状态条、隐藏设置按钮（沉浸模式；右上角连点三次可重新打开设置）、立即同步、拖动触屏方向键/动作键区域调整位置、锁定横屏、全屏切换、返回管理器和恢复默认设置；还可把当前保存的键位/布局/显示设置导出为 JSON 文本并粘贴导入（方便跨游戏或跨设备分享，仅覆盖配置中出现的字段）；保存时勾选“同时设为所有游戏默认”可写入该账号的全局默认配置，之后没有单独配置的游戏会自动继承，也可在面板中“载入全局默认”覆盖当前游戏。面板内会实时显示存档同步、插件存储（含条目数与容量占用/上限）、超限提示和已连接手柄/电量状态；设置按账号与游戏云端同步，离线修改会在联网/切回前台时重试上传。全屏在不支持标准 API 的浏览器上会回退到 `webkitRequestFullscreen` 或显示不支持提示。
- 检测到其他设备或标签页更新存档时会刷新引擎的 `DataManager.loadGlobalInfo()`（若存在）、派发 `rmo:remote-files-changed` 事件并显示提示；音频被浏览器自动播放策略挂起时会提示点击画面启用声音，首次交互会恢复挂起的 AudioContext 并重试被阻止的 HTMLAudio/HTMLMediaElement 播放。解锁监听在捕获阶段覆盖鼠标/键盘与触屏真正的用户激活事件（`pointerdown` 鼠标、`pointerup`、`touchend` 等），并在每次后续交互时持续重试、播放一次静音缓冲以激活音频输出，避免 Android Chrome 上触屏先触发 `touchstart`/`pointerdown` 或点击运行时悬浮按钮时被引擎/宿主拦截事件而导致无声。另外，RPG Maker MV 在移动端默认选择 `.m4a`/`.rpgmvm` 音频，而大量 PC 版 MV 游戏只包含 `.ogg`/`.rpgmvo` 文件；运行时会在这类 Android 设备上将 `AudioManager.audioFileExt()` 返回的 `.m4a` 回退为 `.ogg`（不改动 MZ 或插件已自定义的格式），保证 Android Chrome 与桌面一致地加载音频。
- 插件写入 `localStorage` 或 IndexedDB 时会被运行时监听并立即触发同步，不再只依赖定时全量扫描；同一游戏的其他标签页会通过 `BroadcastChannel` 收到插件存储变更通知并立即同步。运行时重置会按账号与游戏同步到其他标签页。若游戏运行期间浏览器存储被整体清空，运行时会恢复云端插件数据而不是把清空误判为删除；插件存储超限、同步失败等情况会在游戏内显示提示并写入运行诊断。
- 按键通过合成 DOM 键盘事件驱动引擎原生 `Input`，因此与键盘、手柄映射插件使用的输入链路一致。

> 平板通过局域网访问时，`*.localhost` 只在平板本机解析，必须使用真实域名 + 泛域名解析（见“生产部署”），或在平板配置 hosts 指向服务器。管理器 `RMO_PUBLIC_URL` 也应为平板可访问的地址。若使用 `-game-routing=path`，直接通过该地址下的 `/play/<key>/` 访问即可，无需泛域名。

## 生产部署

公网使用需要（子域模式，`-game-routing=host` 或 `both`）：

- 一个管理器域名，如 `rmo.example.com`；
- 一个泛域名指向同一服务，如 `*.games.example.com`（通配 DNS 记录 + 通配 TLS 证书）；
- 反向代理保留原始 `Host` 头并转发到 Go 服务（Go 根据 Host 区分管理器与游戏子域）。

若使用纯路径模式（`-game-routing=path`），只需要一个域名（或直接 IP/内网地址），反向代理无需泛域名解析或通配证书；启动后访问 `/<prefix>/<key>/` 即可。此时 `-public-url` 仍建议设置为实际访问地址。

示例配置：

```powershell
$env:RMO_ADDR = "127.0.0.1:8080"
$env:RMO_PUBLIC_URL = "https://rmo.example.com"
$env:RMO_GAME_BASE_DOMAIN = "games.example.com"
$env:RMO_GAME_SCHEME = "https"
$env:RMO_COOKIE_SECURE = "true"
$env:RMO_TRUSTED_PROXIES = "127.0.0.1,::1"   # 本机 Nginx / Caddy 反代地址或网段
$env:RMO_LIBRARY_ROOTS = "D:\RPGMakerGames"
.\rmo.exe -data D:\rmo-data
```

Caddy 示例（通配证书需按 Caddy 文档配置 DNS challenge）：

```caddyfile
rmo.example.com, *.games.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

Nginx 示例片段：

```nginx
server {
    listen 443 ssl;
    server_name rmo.example.com *.games.example.com;
    # ssl_certificate ...; ssl_certificate_key ...;
    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        client_max_body_size 64m;
    }
}
```

以上示例中反向代理与 RMO 同机，因此启动 RMO 时加 `-trusted-proxies 127.0.0.1,::1`；若使用 Docker 端口映射或独立反代主机，请填写实际连接来源的 IP/网段（例如 Docker 网桥 `172.16.0.0/12`）。

### 跨平台构建与部署示例

- **本地构建**：Windows 使用 `.\build.ps1`，Linux / macOS / WSL / Git Bash 使用 `./build.sh`；两者都会先构建前端/运行时/作弊 UI，再运行 Go 测试并编译二进制。
- **Docker**：仓库根目录提供 `Dockerfile` 与 `.dockerignore`（先执行 `git submodule update --init --recursive`，因为 `.git` 不会进入构建上下文）：
  ```sh
  docker build -t rpgmaker-online .
  docker run -d --name rmo -p 8080:8080 \
    -v /srv/rmo-data:/data \
    -v /srv/games:/srv/games:ro \
    -e RMO_ADDR=0.0.0.0:8080 \
    -e RMO_LIBRARY_ROOTS=/srv/games \
    -e RMO_GAME_ROUTING=both \
    -e RMO_PUBLIC_URL=https://rmo.example.com \
    -e RMO_COOKIE_SECURE=true \
    rpgmaker-online
  ```
  容器内以非 root 用户运行，数据卷挂载到 `/data`；`/api/v1/status` 用作健康检查。
- **systemd / 反向代理**：`deploy/rmo.service` 提供 systemd 单元示例（含 `ProtectSystem=strict` 与数据目录可写权限），`deploy/Caddyfile.example` 与 `deploy/nginx.conf.example` 提供路径模式/子域模式的 Caddy / Nginx 反向代理示例；按实际域名、证书与游戏目录修改即可。
- **反向代理提示**：位于 Nginx / Caddy 等反向代理后时，请通过 `-trusted-proxies`（或 `RMO_TRUSTED_PROXIES`）填写代理的 IP 或 CIDR（例如 `127.0.0.1,::1` 或 Docker 网段 `172.16.0.0/12`），并确保代理会设置/保留 `X-Forwarded-For`。程序只信任直连来源命中列表的代理头，并从右向左取第一个不可信地址用于登录限流、TOTP 校验、审计日志和登录设备 IP；未配置时所有请求仍按代理地址计数并共享限流额度。公网部署请保证 HTTPS，并限制管理端访问。

部署提示：

- 游戏目录以只读方式挂载/授权给服务进程即可；程序从不写入游戏目录。
- 数据目录（`rmo.db`、WAL 文件）需要可写并纳入备份；使用 PostgreSQL 时请备份数据库并保护连接串中的密码。SQLite 备份前可先停止服务，或使用内置在线备份 / SQLite 在线备份。
- 若通过局域网 IP 直接访问，`*.localhost` 无法从其他设备解析；请使用真实域名 + 泛域名解析，或在各客户端配置 hosts，或改用路径模式（`-game-routing=path`）。`RMO_PUBLIC_URL` 必须设置为玩家实际访问管理器的地址。

## 安全说明

- 密码使用 Argon2id；设置新密码（初始化、注册、管理员创建/重置、CSV 导入、自助修改密码）时默认要求至少 8 个 Unicode 字符、最多 1024 个字符，最小长度可通过 `-password-min-length` 调整或设为 `0` 关闭；已有账号的旧密码不受影响，仍可正常登录。建议管理员使用足够强的密码；管理器会话与运行会话只保存随机令牌的 SHA-256 哈希；Cookie 均为 `HttpOnly`、`SameSite=Lax`，HTTPS 下应开启 `-cookie-secure`。
- 默认子域模式下管理器与游戏使用不同子域；运行 Cookie 仅在其游戏子域生效，存档 API 按运行会话绑定的用户 + 游戏隔离。路径模式下运行 Cookie 通过 `Path=/play/<key>/` 限定到对应游戏，游戏存储通过运行时作用域命名空间隔离，但游戏与管理器同源，无法提供子域模式的跨源安全边界。
- 所有写接口校验 `Origin` 与 Host 一致，配合 `SameSite=Lax` 降低 CSRF 风险（无 Origin 的非浏览器客户端请求不受影响）。
- 登录失败按来源 IP 和账号两个维度计数并在内存中临时锁定，密码与两步验证码错误都会累计；修改密码会吊销该账号的其他管理器会话和全部游戏运行会话。可选 TOTP 两步验证使用标准 HMAC-SHA1 动态验证码与一次性恢复码（恢复码仅保存 SHA-256 哈希）；TOTP 密钥需要参与验证码计算，因此以明文保存在本地数据库中，请保护数据目录、PostgreSQL 数据库与备份文件。
- 游戏静态资源、启动脚本与内置运行时响应带 `ETag` 并支持 `gzip` 压缩（含启动页 HTML），重复访问可通过 `304` 复用缓存；`/_rmo/runtime.js` 与启动数据中的运行时版本号来自内容哈希，重启后保持稳定。
- 静态游戏文件通过 `os.OpenRoot` 限定在登记目录内，拒绝路径穿越；`/save/**`、`/_rmo/**` 与隐藏路径不对外提供。
- HTML 注入前对 JSON 做转义（`<` 等），避免游戏标题或存档名破坏脚本标签。
- 普通玩家访问游戏详情时不会返回服务器文件系统路径。
- 游戏本身是受信任的本地内容：默认子域模式下它与运行时同源，因此游戏脚本理论上可以调用当前游戏子域的存档 API；但无法读取管理器 Cookie 或其他游戏域的数据。路径模式下游戏与管理器同源，游戏脚本可访问管理器同源存储并携带管理器会话 Cookie 调用 API，因此仅适用于受信任的游戏/内部部署。
- 运行时不执行来自网络的 Node.js 代码，仅允许加载游戏目录内的本地 JS/JSON 模块；未支持的内置模块会返回空实现并记录到管理端“最近运行诊断”。

## 已知限制

- 不模拟完整 NW.js / Node.js：Steamworks/Greenworks、`child_process`、原生模块、系统级文件访问、写任意目录等功能不可用；`worker_threads` 仅提供主线程标识与基础常量，`new Worker` 会报错；`cluster` 只提供主进程标识并对 `fork` 报错；`vm` 为基于 `with` + `eval` 的轻量实现（不支持超时中断、动态 import 限制与完整上下文隔离语义）；`v8.serialize` 为 JSON 兼容格式而非 Node 二进制格式；`http2`、`dgram`、`repl`、`inspector`、`wasi` 等未实现的内置模块仍以空实现兜底并记录到运行诊断，依赖这些功能的插件功能会退化，但核心游戏与存档通常可运行。
- 目前只镜像引擎经虚拟文件系统写入的存档与配置；插件写入 `localStorage` 与 IndexedDB（含 localforage）的数据会通过插件存储同步进入云端（默认上限 500 条 / 4 MB / 单条 256 KB，可通过 `-storage-max-entries`、`-storage-max-total-kb`、`-storage-max-value-kb` 调整；支持 Map/Set/RegExp/Date/TypedArray/BigInt/Blob/File 等常见值；超限条目会在游戏内解析出键名并跳过，不再阻塞其余条目同步；运行设置面板会显示当前条数与字节占用上限），但通过网络服务或仅在内存中保存的数据不会同步。
- 运行时没有拦截 `localforage` 等浏览器存储；MZ 在 NW 兼容模式下核心存档走的是虚拟文件系统。
- 同步 XHR 仍用于首次读取未缓存的游戏资源（同步 `fs` API 的固有约束）；常用目录列表与已读取/丢失的资源会缓存，存档较大时启动数据会延迟到首次读取再拉取。
- 游戏内音频自动播放受浏览器策略限制，通常需要一次点击/按键后才能播放（RPG Maker 标题画面一般会等待输入）。
- 存档摘要解析是尽力而为：经过深度魔改、额外加密的存档可能只显示文件名；可识别的槽位/自动存档若无法解析会标记为“未识别存档格式”；成员名优先读取存档中的运行时角色名（支持事件/插件动态改名），缺失时回退到 `Actors.json` 或“角色 N”；地点优先使用存档中保存的动态地图显示名（`map._displayName`），否则取当前地图在 `MapInfos.json` 中的名称。
- 离线 PWA 外壳只保证管理器界面可打开，不提供离线游戏或离线存档编辑。
- 虚拟手柄默认使用 MV/MZ 键位（Z / X / Esc / Shift / 方向键），可在游戏内“运行设置”中切换左手布局、自定义虚拟按键映射、启用原生手柄，并按需开启 F5/F8 调试键或配置额外按键；如果游戏插件完全重写了按键映射，可能需要进一步调整设置（也可导入其他游戏导出的配置 JSON）。
- iOS Safari 对非视频元素不提供标准全屏 API；可通过“添加到主屏幕”获得更沉浸的显示效果。横屏或全屏时请保持设备方向解锁。Android Chrome 在普通标签页中通过 Fullscreen API 进入全屏时会显示浏览器自带的底部“退出全屏”提示，网页无法隐藏；可“添加到主屏幕”后从主屏幕图标启动 PWA 全屏模式避开该提示。
- 默认使用 SQLite（WAL，单写连接 + 可配置只读连接池），单机与中小规模多用户足够；需要外部数据库时可通过 `-database-url` 切换到 PostgreSQL，两种后端支持完整功能与备份恢复。SQLite 写事务在单连接上串行化；PostgreSQL 写事务通过按用户/游戏/权限域的事务级 advisory lock 保持版本号/配额/快照检查的原子性，并使用可配置写连接池（`-db-write-conns`，默认 4）让不同用户的写操作并行执行；纯读查询通过 `-db-read-conns`（默认 4）并发执行。
- 未实现 OIDC / 反向代理单点登录、存档加密存储等高级安全功能；TOTP 两步验证为可选功能（未开启时仅需密码）。登录限流为单进程内存计数（重启后清零）；按账号维度的临时锁定可能被用于短期锁定指定账号（默认 5 分钟），反向代理后需配置 `-trusted-proxies` 才能按真实客户端 IP 计数，公网部署请放在 HTTPS 后并限制不必要的访问。

## 测试

CI（`.github/workflows/ci.yml`）除运行 Go 测试（带 `-race` 与覆盖率输出）、前端类型检查/构建与单测（输出覆盖率）、合成夹具 API/浏览器回归外，还会执行 `gofmt` 检查、`go vet ./...`、ESLint/Prettier 检查以及 i18n 完整性单测；管理端构建完成后还会通过 `web/admin/scripts/check-bundle.mjs` 检查入口包/启动 gzip/总 JS 与 CSS 预算，并确认每个路由视图都独立分块。提交前可先在本地运行 `gofmt -l *.go`、`go vet ./...`、`pnpm run lint`、`pnpm run format:check`、`pnpm --dir web/admin test` 与 `pnpm --dir web/runtime test`。

```powershell
go test ./...                       # Go 单元/集成测试（无需真实游戏）
RMO_TEST_PG_URL='postgres://user:pass@127.0.0.1:5432/rmo_test?sslmode=disable' go test ./...  # 全套测试切到 PostgreSQL（每用例独立 schema）
go test -race ./...                 # Go 竞态检测（CI 同款，耗时较长）
go test ./... -count=1 -covermode=atomic -coverprofile=coverage.out
go tool cover -func=coverage.out | tail -1   # Go 覆盖率摘要（当前约 77%）
pnpm run test:runtime:coverage      # 运行时单测 + Node 覆盖率与阈值（当前基线 58%/48%/64%，行/函数/分支）
pnpm run test:admin:coverage        # 管理端单测 + Vitest V8 覆盖率（当前基线阈值 26%/22%/24%/25%，行/函数/分支/语句）
node tests/e2e/smoke.mjs            # 真实 MV/MZ 冒烟 + 截图（需先启动服务并登记游戏）
node tests/e2e/extended.mjs         # 持久化、版本恢复、双标签冲突、导入导出、删除/恢复
node tests/e2e/journal.mjs          # 断网写入 → 刷新后日志恢复上传
node tests/e2e/fresh-ui.mjs         # 全新实例：初始化 → 扫描登记 → 游戏库 → 创建用户（默认 8090 端口）
node tests/e2e/tablet.mjs           # 平板回归：768/1024 响应式布局 + 触屏虚拟手柄按键/多指/切换（默认 8090）
node tests/e2e/runtime-ui.mjs       # 运行时 UI 回归：设置状态/调试键/触屏布局拖拽/同步暂停/沉浸按钮恢复/重置（默认 8090）
node tests/e2e/features.mjs         # 原目录存档导入、槽位/摘要解析、PWA 离线外壳（默认 8090，会清空测试账号存档！）
node tests/e2e/cheat.mjs            # 内置作弊 UI：自动注入、Ctrl+C 开关、嵌入资源、原目录未修改（默认 8090）
node tests/e2e/snapshots.mjs        # 存档快照、用户配额、自助修改密码 UI 回归（默认 8090，建议独立测试库）
node tests/e2e/reviews-announcements.mjs  # 评价提交/修改/管理员删除、游戏库标签筛选与评分、公告发布/关闭/编辑重显/停用/删除、管理概览（默认 8090）
node tests/e2e/ui-shots.mjs         # 可选：截取管理器各页面用于目视检查
node tests/e2e/api-fixtures.mjs     # 自包含 API 回归：用 tests/fixtures/games.mjs 生成合成 MV/MZ 夹具并自启服务，无需真实游戏或浏览器
node tests/e2e/browser-fixtures.mjs # 自包含浏览器 E2E：用合成夹具验证初始化、扫描登记、详情页分页/跨页勾选、路径模式游戏运行、设置/全局默认/预设导出与插件存储同步（CI 使用）
pnpm --dir web/runtime test        # 运行时纯逻辑单测（偏好规范化、虚拟文件系统、合成按键事件、路径模式 URL/CSS 重写）
pnpm --dir web/admin test          # 管理端单测（i18n 完整性、存档/快照表格分页与页码收敛、Vue 组件交互）
```

`fresh-ui.mjs`、`tablet.mjs`、`runtime-ui.mjs`、`features.mjs`、`cheat.mjs`、`snapshots.mjs`、`reviews-announcements.mjs` 默认连接 `http://localhost:8090`，请使用独立测试数据目录启动服务（例如 `.\rmo.exe -addr 127.0.0.1:8090 -data .\test-data`）。其中 `features.mjs` 会先删除管理员在测试实例中 MV/MZ 游戏下的现有云端存档再重新导入，`snapshots.mjs` 会执行整包回滚（移除快照之后新增的存档），`reviews-announcements.mjs` 会临时为测试游戏追加唯一标签并在结束后恢复、创建并删除测试玩家与公告，**均切勿指向存放真实进度的数据库**。

E2E 脚本默认使用 `http://localhost:8080`、管理员 `admin / admin12345`，需要库中至少各有一个 MV 与 MZ 游戏；可用环境变量 `RMO_BASE`、`RMO_USER`、`RMO_PASS`、`RMO_BROWSER`、`RMO_HEADLESS=0` 覆盖。脚本位于 `tests/e2e`，使用 `playwright-core` 驱动本机 Edge/Chrome，不额外下载浏览器。

已用本机真实样本验证：

- MV：`CallGate`（`www/` 结构，含多个要求 NW.js 的插件）——到标题画面并正常渲染、真实插件启动写入的存档成功入库。
- MZ：`異世界モン娘悦楽記`（根目录结构，含 `fs`/`nw.gui` 插件）——到启动画面并正常渲染、存档往返成功。

## 性能基准与剖析

内置 Go 基准覆盖管理器 API、启动包构建/缓存、存档导出、快照下载/对比和 zip 导入：

```bash
go test -run '^$' -bench . -benchmem ./...   # 或 pnpm run bench
go test -run '^$' -bench 'BenchmarkExportSavesZip|BenchmarkServeBoot' -benchmem -benchtime=2s ./...
go test -run '^$' -bench '^BenchmarkPackRealGame$' -benchmem -benchtime=1s .   # 真实规模 pack/tar/目录；夹具在 ./bench-data（可用 RMO_BENCH_DIR 覆盖）
go test -race ./... -count=1                 # 竞态检测
```

`BenchmarkPackRealGame` 会在仓库下 `bench-data/`（gitignore，可用 `RMO_BENCH_DIR` 改到其他磁盘目录，勿用 `/tmp` 内存盘）生成约 560 MiB / 3,054 文件的夹具并复用；`-bench '^BenchmarkPackRealGame$/ColdDisk'` 只跑逐次驱逐页缓存的冷磁盘场景。完整说明与结果见 [`docs/PACK_FORMAT.md`](docs/PACK_FORMAT.md)。

示例基线（Linux / i5-12500 / `-benchtime=5x`，用于回归对比，不代表所有机器）：

```text
BenchmarkAPIStatus-6                 60589 ns/op       9964 B/op   107 allocs/op
BenchmarkAPIGameList-6              309259 ns/op      14187 B/op   206 allocs/op
BenchmarkAPIGameDetailWithSaves-6  2524759 ns/op    2812089 B/op  1416 allocs/op
BenchmarkServeBootJSCacheHit-6       19399 ns/op      10830 B/op   105 allocs/op
BenchmarkServeBootJSCold-6         1444308 ns/op    5319055 B/op   860 allocs/op
BenchmarkBuildBootPayload-6         1343144 ns/op    2633496 B/op    82 allocs/op
BenchmarkExportSavesZip-6          1198775 ns/op 1093.38 MB/s    3095107 B/op   855 allocs/op
BenchmarkSnapshotDownloadZip-6     1357394 ns/op  965.61 MB/s    2880320 B/op   858 allocs/op
BenchmarkSnapshotDiff-6            6078756 ns/op    6381668 B/op  2900 allocs/op
BenchmarkImportSavesZip-6          1781464 ns/op     289297 B/op  1366 allocs/op
```

需要实时剖析时启动服务时加 `-pprof-addr 127.0.0.1:6060`（或 `RMO_PPROF_ADDR=127.0.0.1:6060`），然后访问 `http://127.0.0.1:6060/debug/pprof/` 获取 goroutine、heap、CPU profile。该端口独立于管理器站点，不要直接暴露到公网。

## 目录结构

```text
.
├─ server.go / config.go / client_ip.go     入口、配置、Host 路由、SPA 服务与客户端 IP 解析
├─ store.go                                 核心存储、SQLite/PostgreSQL 架构与迁移、用户与内容块
├─ store_postgres.go                        PostgreSQL 驱动、? 占位符转换与 DDL 适配
├─ backup.go                                在线备份/恢复与自动备份
├─ backup_cross.go                          PostgreSQL ↔ SQLite 备份逻辑导出/导入
├─ store_auth.go                            管理器会话、启动票据与运行会话
├─ store_games.go                           游戏登记、访问权限与用户游戏状态
├─ store_saves.go                           存档版本、历史、快照文件与配额
├─ store_events.go                          运行诊断、保留期清理辅助
├─ auth.go                                  密码、登录/注册/登出、Cookie 与注册限流
├─ admin_users.go                           管理员用户管理、批量导入与配额
├─ game_urls.go                             管理器/游戏访问地址与 Cookie 路径推导
├─ totp.go                                  可选 TOTP 两步验证、恢复码与登录挑战
├─ games.go                                 MV/MZ 扫描、元数据、登记、刷新
├─ api.go                                   管理器核心 API、游戏详情/图标/启动
├─ api_saves.go                             存档列表、导入导出、zip 解析与下载
├─ api_admin.go                             管理员 API、备份恢复与游戏批量管理
├─ runtime.go                               运行时 API（存档同步、事件、存储等）
├─ runtime_html.go                          HTML 注入、路径模式 CSS/URL 重写与 MIME
├─ runtime_host.go                          游戏宿主入口、HTML 响应与作弊注入
├─ runtime_boot.go                          启动包 ETag/缓存构建与 boot.js 输出
├─ runtime_static.go                        游戏静态资源、作弊文件与运行时鉴权
├─ game_storage.go                         游戏文件存储抽象、本地 os.Root 实现与存储身份
├─ local_path.go                           本地/SMB UNC 路径规范化与共享路径识别
├─ s3.go                                    S3 客户端、缓存、范围读取与对象存储实现
├─ s3_stats.go                              S3 请求/字节/缓存统计与管理员诊断
├─ s3_upload.go                             本地游戏上传到 S3、校验切换与存储检查
├─ singleflight.go                          同 key 并发请求合并
├─ save_zip.go                              流式 zip 导出与内容块读取
├─ saves_meta.go                            MV/MZ 存档解码（LZString/zlib）与槽位摘要
├─ reviews.go                          游戏评分/评价模型、统计与 API
├─ announcements.go                    站点公告模型与管理员/玩家 API
├─ overview.go                         管理概览统计与仪表盘 API
├─ snapshots.go                        整包存档快照（创建/下载/回滚/删除/锁定）与 API
├─ savediff.go                         历史版本与快照差异对比
├─ runtime_prefs.go                    每用户+游戏的运行时偏好存储与 API
├─ compat.go                           缺失模块兼容诊断与单游戏运行配置
├─ batch_ops.go                        存档/快照批量删除与导出
├─ local_import.go                     原目录 save/ 只读导入
├─ embed.go                            go:embed 管理端、运行时与内置作弊 UI
├─ app_test.go / saves_meta_test.go    Go 单元/集成测试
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
├─ Dockerfile / .dockerignore          多阶段构建镜像（前端/运行时/作弊 UI + Go 二进制，非 root 运行）
├─ deploy/                             systemd 单元与 Caddy / Nginx 反向代理示例
└─ package.json                        根构建脚本（pnpm）
```

## 后续可扩展方向

- OIDC / 反向代理单点登录。
