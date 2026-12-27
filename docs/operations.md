# 部署、安全与已知限制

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
        client_max_body_size 1100m; # 需超过 1 GiB 数据库恢复上传（含 multipart 开销）与 128 MiB 存档导入上限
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
- **日志与监控**：使用 `-log-format json` 输出结构化日志（`-log-level` 控制级别），API/页面/游戏启动请求默认记录 `request_id`、`surface`、`method`、`path`、`status`、`bytes`、`duration_ms`、`client_ip`，静态资源仅在出错或慢请求（≥2s）时记录；响应头带 `X-Request-ID`。配置 `-metrics-addr` 后，独立监听端口提供 Prometheus 文本格式的 `/metrics`（HTTP 请求计数/耗时/在途请求/5xx、构建信息、运行时间、goroutine/堆、数据库大小与用户数、最近备份与维护时间戳）以及 `/healthz`（存活）与 `/readyz`（数据库连通性）。`/metrics` 与 `pprof` 默认仅绑定本机地址，公网部署请勿直接暴露。
- **反向代理提示**：位于 Nginx / Caddy 等反向代理后时，请通过 `-trusted-proxies`（或 `RMO_TRUSTED_PROXIES`）填写代理的 IP 或 CIDR（例如 `127.0.0.1,::1` 或 Docker 网段 `172.16.0.0/12`），并确保代理会设置/保留 `X-Forwarded-For`。程序只信任直连来源命中列表的代理头，并从右向左取第一个不可信地址用于登录限流、TOTP 校验、审计日志和登录设备 IP；未配置时所有请求仍按代理地址计数并共享限流额度。公网部署请保证 HTTPS，并限制管理端访问。

部署提示：

- 游戏目录以只读方式挂载/授权给服务进程即可；程序从不写入游戏目录。
- 数据目录（`rmo.db`、WAL 文件）需要可写并纳入备份；使用 PostgreSQL 时请备份数据库并保护连接串中的密码。SQLite 备份前可先停止服务，或使用内置在线备份 / SQLite 在线备份。
- 若通过局域网 IP 直接访问，`*.localhost` 无法从其他设备解析；请使用真实域名 + 泛域名解析，或在各客户端配置 hosts，或改用路径模式（`-game-routing=path`）。`RMO_PUBLIC_URL` 必须设置为玩家实际访问管理器的地址。

### 单实例运行约束（不支持多副本）

RMO 设计为**每个数据目录 / 数据库只运行一个进程**，不要在同一数据库前挂多个副本做负载均衡或滚动更新之外的并发运行：

- 登录失败计数与临时锁定、注册限流保存在进程内存中（`internal/ratelimit`），多副本会各自计数，导致限流失效；
- 自动快照、自动备份、健康检查、定期清理、审计日志裁剪、后台扫描/上传/打包任务都由进程内的维护循环和任务表驱动，多副本会在同一时刻重复执行这些定时任务；
- 启动数据缓存、存档摘要缓存、游戏/S3 元数据缓存、`singleflight` 合并、文件变更监听等均为进程内状态，副本之间不会同步，可能出现已更新缓存未失效或重复回源；
- SQLite 只适合单机单进程；数据库切换到 PostgreSQL 可以解除单机限制，但上述内存状态和定时任务仍需先外置（如共享限流存储与任务租约）才能安全地水平扩展。

需要高可用时，请使用进程守护（systemd、Docker restart 策略等）自动拉起单实例，并用 PostgreSQL 的在线备份/主从复制与异地备份保障数据，而不是同时运行多个 RMO 进程。

## 安全说明

- 密码使用 Argon2id；设置新密码（初始化、注册、管理员创建/重置、CSV 导入、自助修改密码）时默认要求至少 8 个 Unicode 字符、最多 1024 个字符，最小长度可通过 `-password-min-length` 调整或设为 `0` 关闭；已有账号的旧密码不受影响，仍可正常登录。建议管理员使用足够强的密码；管理器会话与运行会话只保存随机令牌的 SHA-256 哈希；Cookie 均为 `HttpOnly`、`SameSite=Lax`，HTTPS 下应开启 `-cookie-secure`。
- 默认子域模式下管理器与游戏使用不同子域；运行 Cookie 仅在其游戏子域生效，存档 API 按运行会话绑定的用户 + 游戏隔离。路径模式下运行 Cookie 通过 `Path=/play/<key>/` 限定到对应游戏，游戏存储通过运行时作用域命名空间隔离，但游戏与管理器同源，无法提供子域模式的跨源安全边界。
- 所有写接口校验 `Origin` 与 Host 一致，配合 `SameSite=Lax` 降低 CSRF 风险（无 Origin 的非浏览器客户端请求不受影响）。
- 登录失败按来源 IP 和账号两个维度计数并在内存中临时锁定，密码与两步验证码错误都会累计；修改密码会吊销该账号的其他管理器会话和全部游戏运行会话。可选 TOTP 两步验证使用标准 HMAC-SHA1 动态验证码与一次性恢复码（恢复码仅保存 SHA-256 哈希）；TOTP 密钥需要参与验证码计算，因此以明文保存在本地数据库中，请保护数据目录、PostgreSQL 数据库与备份文件。
- 游戏静态资源、启动脚本与内置运行时响应带 `ETag` 并支持 `gzip` 压缩（含启动页 HTML），重复访问可通过 `304` 复用缓存；`/_rmo/runtime.js` 与启动数据中的运行时版本号来自内容哈希，重启后保持稳定。
- 安全响应头统一在 `internal/app/security_headers.go` 设置：管理端下发严格 CSP（`script-src 'self'`，主题初始化脚本为 `/theme-init.js`）、`X-Frame-Options: DENY`、`Permissions-Policy` 与 `Referrer-Policy: same-origin`；游戏子域保留 `nosniff` 与 `no-referrer`（不下发严格 CSP，避免破坏 RPG Maker 引擎的内联脚本/eval）。通过 HTTPS 直连或受信任反向代理（`X-Forwarded-Proto: https`）访问时，管理端与游戏子域都会下发 HSTS。
- 静态游戏文件通过 `os.OpenRoot` 限定在登记目录内，拒绝路径穿越；`/save/**`、`/_rmo/**` 与隐藏路径不对外提供。
- HTML 注入前对 JSON 做转义（`<` 等），避免游戏标题或存档名破坏脚本标签。
- 普通玩家访问游戏详情时不会返回服务器文件系统路径。
- 游戏本身是受信任的本地内容：默认子域模式下它与运行时同源，因此游戏脚本理论上可以调用当前游戏子域的存档 API；但无法读取管理器 Cookie 或其他游戏域的数据。路径模式下游戏与管理器同源，游戏脚本可访问管理器同源存储并携带管理器会话 Cookie 调用 API，因此仅适用于受信任的游戏/内部部署。
- 运行时不执行来自网络的 Node.js 代码，仅允许加载游戏目录内的本地 JS/JSON 模块；未支持的内置模块会返回空实现并记录到管理端“最近运行诊断”。

## 已知限制

- 不模拟完整 NW.js / Node.js：Steamworks/Greenworks、`child_process`、原生模块、系统级文件访问、写任意目录等功能不可用；`worker_threads.Worker` 为主线程内协作式模拟（支持文件/`eval`、`workerData`、消息、`terminate` 与常用事件），不提供真正并行或独立事件循环，重计算仍会阻塞主线程，异步计时器过长时可能在 `exit` 之后才投递消息；`cluster` 只提供主进程标识并对 `fork` 报错；`vm` 为基于 `with` + `eval` 的轻量实现（不支持超时中断、动态 import 限制与完整上下文隔离语义）；`v8.serialize`/`deserialize` 支持常见结构化类型与循环引用，但使用自定义格式而非 Node 二进制格式，不能与真实 Node 进程互相读取；`http2` 提供基于 fetch 的最简客户端（不支持真正 HTTP/2 服务端、流优先级与直接 TLS 套接字），`inspector` 为无操作会话模拟；`dgram`、`repl`、`wasi` 等未实现的内置模块仍以空实现兜底并记录到运行诊断，依赖这些功能的插件功能会退化，但核心游戏与存档通常可运行。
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
