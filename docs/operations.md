# 部署、升级、安全与已知限制

## 部署方式选择

| 方式 | 适合场景 | 入口 |
|---|---|---|
| 发布归档 + systemd | Linux 服务器，直接运行单个二进制 | [二进制 + systemd](#二进制--systemd) |
| Docker / Docker Compose | 容器化部署、需要一键升级与多架构镜像 | [Docker 与 Compose](#docker-与-docker-compose) |
| 源码构建 | 开发、自定修改或需要本地交叉编译 | [本地构建](#本地构建与交叉编译) |
| Windows 直接运行 / 服务 | Windows 服务器或桌面机器 | [Windows 部署](#windows-部署) |

所有方式都只运行**单个进程**，数据目录/数据库只对应一个 RMO 实例；高可用与升级细节见[单实例运行约束](#单实例运行约束不支持多副本)与[升级与回滚](#升级与回滚)。

## 获取发布版本

- **自行构建/打包**：运行 `./build.sh` 或 `.\build.ps1` 得到当前平台二进制（自动注入版本、提交与构建时间）；需要多平台归档或容器镜像时按 [`release.md`](release.md) 手动交叉编译、打包并用 `docker build` / `docker buildx` 生成，分发时附 `checksums.txt` 供校验。
- **已有发布包**：如部署方提供了 GitHub Releases 归档或私有镜像仓库中的镜像（例如自行推送的 `ghcr.io/<owner>/rpg-maker-online:<version>`），使用前先核对版本与 SHA-256；归档内通常包含 `rmo`（Windows 为 `rmo.exe`）、`README.md`、`LICENSE`、`rmo.example.toml` 与 `node.example.toml`。
- **验证版本**：`./rmo version`（或 `rmo.exe version`）输出 `rmo <version>`、`commit`、`built` 与 Go 版本；运行中的服务可通过 `GET /api/v1/status` 查看 `version` / `commit` / `build_time`，指标端口的 `/healthz`、`/readyz` 与 `rmo_build_info` 也会带版本与提交。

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

### 反向代理（Caddy / Nginx）

Caddy 示例（通配证书需按 Caddy 文档配置 DNS challenge）；仓库中的 `deploy/Caddyfile.example` 同时给出路径模式与子域模式：

```caddyfile
rmo.example.com, *.games.example.com {
    encode zstd gzip
    reverse_proxy 127.0.0.1:8080
}
```

Nginx 示例片段（仓库中的 `deploy/nginx.conf.example` 包含 80→443 跳转与 HTTP/2）：

```nginx
server {
    listen 443 ssl;
    server_name rmo.example.com *.games.example.com;
    # ssl_certificate ...; ssl_certificate_key ...;
    client_max_body_size 1100m; # 需超过 1 GiB 数据库恢复上传（含 multipart 开销）与 128 MiB 存档导入上限
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

以上示例中反向代理与 RMO 同机，因此启动 RMO 时加 `-trusted-proxies 127.0.0.1,::1`；若使用 Docker 端口映射或独立反代主机，请填写实际连接来源的 IP/网段（例如 Docker 网桥 `172.16.0.0/12`），并确保代理会设置/保留 `X-Forwarded-For`。程序只信任直连来源命中列表的代理头，并从右向左取第一个不可信地址用于登录限流、TOTP 校验、审计日志和登录设备 IP；未配置时所有请求仍按代理地址计数并共享限流额度。公网部署请保证 HTTPS，并限制管理端访问。

### 二进制 + systemd

以下以 Linux、`/opt/rmo` 安装目录、`/var/lib/rmo` 数据目录为例：

```bash
# 1. 下载并校验发布归档，解压到临时目录
sha256sum -c checksums.txt --ignore-missing
tar -xzf rmo_1.2.3_linux_amd64.tar.gz -C /tmp/rmo-release
/tmp/rmo-release/rmo version

# 2. 创建专用用户与目录（游戏目录只需只读权限）
sudo useradd --system --home-dir /var/lib/rmo --shell /usr/sbin/nologin rmo
sudo install -d -o rmo -g rmo /var/lib/rmo
sudo install -d /opt/rmo /etc/rmo
sudo install -m 0755 /tmp/rmo-release/rmo /opt/rmo/rmo

# 3. 准备配置：直接改 ExecStart 参数，或复制 rmo.example.toml 为 /etc/rmo/rmo.toml 并传 -config
sudo install -m 0600 /tmp/rmo-release/rmo.example.toml /etc/rmo/rmo.example.toml
sudo install -m 0600 /dev/null /etc/rmo/rmo.env   # 可选：数据库连接串、S3 密钥、备份加密口令等
# sudoedit /etc/rmo/rmo.env

# 4. 安装并启动 systemd 服务（按实际域名/路径修改 ExecStart）
sudo cp deploy/rmo.service /etc/systemd/system/rmo.service
sudo systemctl daemon-reload
sudo systemctl enable --now rmo
systemctl status rmo
journalctl -u rmo -f
```

`deploy/rmo.service` 已包含常用的 systemd 加固（`ProtectSystem=strict`、`StateDirectory=rmo`、`NoNewPrivileges` 等）和 `EnvironmentFile=-/etc/rmo/rmo.env`；服务收到 `SIGTERM` 后会优雅关闭 HTTP 服务（最多等待 15 秒），`TimeoutStopSec=30` 留出了收尾时间。若使用路径模式，可将 `ExecStart` 中的 `-game-routing both` 改为 `path`，去掉 `-game-domain` 并只保留一个域名。

### Docker 与 Docker Compose

仓库提供多阶段 `Dockerfile`（前端/运行时/作弊 UI → Go 构建 → 非 root Alpine 运行）与 `compose.yaml`、`.env.example`。首次使用：

```bash
cp .env.example .env
# 编辑 .env：设置 RMO_PUBLIC_URL、域名/路径模式、RMO_GAMES_PATH、RMO_DATA_PATH 等
mkdir -p games data

# 方式 A：本地构建镜像（首次或修改代码后）
docker compose up -d --build
docker compose logs -f rmo

# 方式 B：使用已推送到镜像仓库的镜像
# 在 .env 中设置 RMO_IMAGE=<registry>/<owner>/rpg-maker-online:1.2.3
docker compose pull
docker compose up -d --no-build
```

- `compose.yaml` 默认只把 `127.0.0.1:8080` 映射到宿主机，配合本机 Caddy/Nginx 暴露公网；如需直接映射到局域网，调整 `.env` 中的 `RMO_BIND_ADDR`。
- 数据目录挂载到容器 `/data`，游戏目录只读挂载到 `/srv/games`；容器内默认以 uid `10001` 运行，请确保宿主机数据目录对它可写（`chown -R 10001:10001 data` 或使用具名卷）。
- 环境变量通过 `.env` 注入（Compose 会自动读取根目录 `.env`）；不要将真实密钥提交到仓库。
- 容器内置健康检查访问 `http://127.0.0.1:8080/api/v1/status`；需要 Prometheus/健康检查独立端口时，在 `.env` 设置 `RMO_METRICS_ADDR=0.0.0.0:6061` 并取消 `compose.yaml` 中 6061 端口映射的注释。
- 如不使用 Compose，可直接 `docker run`（参数对应 `compose.yaml`）：

  ```bash
  docker build -t rpgmaker-online:local .
  docker run -d --name rmo --restart unless-stopped -p 127.0.0.1:8080:8080 \
    -v /srv/rmo-data:/data -v /srv/games:/srv/games:ro \
    -e RMO_ADDR=0.0.0.0:8080 -e RMO_DATA_DIR=/data \
    -e RMO_LIBRARY_ROOTS=/srv/games \
    -e RMO_GAME_ROUTING=both -e RMO_GAME_BASE_DOMAIN=games.example.com -e RMO_GAME_SCHEME=https \
    -e RMO_PUBLIC_URL=https://rmo.example.com -e RMO_COOKIE_SECURE=true \
    rpgmaker-online:local
  ```

> 使用 Docker Desktop / 独立反代主机时，RMO 看到的来源 IP 可能是 Docker 网桥或代理地址；请按实际网段配置 `RMO_TRUSTED_PROXIES`。

### Windows 部署

1. 下载 `rmo_<version>_windows_amd64.zip`（或 `arm64`），校验 `checksums.txt` 后解压到例如 `C:\rmo`。
2. 复制 `rmo.example.toml` 为 `C:\rmo\rmo.toml` 并按实际路径/域名修改，或通过环境变量配置；运行 `.\rmo.exe version` 确认版本。
3. 直接运行：`.\rmo.exe -config C:\rmo\rmo.toml -data C:\rmo\data`。
4. 注册为 Windows 服务可使用 [NSSM](https://nssm.cc/) 等包装工具，例如：

   ```powershell
   nssm install RMO "C:\rmo\rmo.exe" "-config C:\rmo\rmo.toml -data C:\rmo\data"
   nssm set RMO AppDirectory "C:\rmo"
   nssm set RMO AppStopMethodConsole 15000
   nssm start RMO
   ```

   也可用“任务计划程序”创建开机启动任务（触发器选“启动时”，勾选“不管用户是否登录都要运行”）；RMO 收到 Ctrl+C 或终止信号时会执行优雅关闭。
5. 用防火墙限制管理端口仅内网/反代可访问；若使用主机模式（`*.localhost` 仅本机可解析），远程访问请使用真实域名 + 泛域名解析/通配证书，或改用路径模式。

### 本地构建与交叉编译

- Windows 使用 `.\build.ps1`，Linux / macOS / WSL / Git Bash 使用 `./build.sh`；两者都会先构建前端/运行时/作弊 UI，再运行 Go 测试并编译二进制，并自动注入版本、提交与构建时间（`RMO_VERSION` / `RMO_COMMIT` / `RMO_BUILD_TIME` 可覆盖）。
- `./build.sh` 支持 `RMO_OUTPUT=dist/rmo` 指定输出路径，以及 `GOOS=windows GOARCH=amd64 RMO_OUTPUT=rmo.exe ./build.sh` 交叉编译。
- 完整发布流程、归档命名与版本元数据见 [`release.md`](release.md)。

## 升级与回滚

RMO 的数据库迁移是**只向前、不可逆**的：新版本启动时会把数据库 schema 迁移到最新并记录到 `schema_migrations`，旧版本二进制遇到更新的 schema 会拒绝启动。因此升级前务必先备份数据库与数据目录。

### 升级步骤

1. **备份**：等待自动备份完成，或在管理端下载在线备份；SQLite 也可先停止服务后复制整个数据目录（包括 `rmo.db`、`rmo.db-wal`、`rmo.db-shm`、`backups/`、`storage-secrets.key`）。使用 PostgreSQL 时用 `pg_dump` 或数据库快照备份，并保留连接串/密钥配置。
2. **准备新版本**：下载新归档并校验 SHA-256，解压后在新二进制上执行 `./rmo version` 确认版本与提交；Docker 部署则 `docker compose pull`。
3. **停止旧服务**：`sudo systemctl stop rmo`（或 `docker compose stop rmo`）。程序会优雅关闭，等待进行中的请求与后台任务结束。
4. **替换并启动**：
   - systemd：保留旧二进制用于回滚（例如 `mv /opt/rmo/rmo /opt/rmo/rmo.prev && install -m 0755 <new>/rmo /opt/rmo/rmo`），再 `sudo systemctl start rmo`；
   - Docker：更新 `.env` 中的镜像标签（如 `RMO_IMAGE=ghcr.io/<owner>/rpg-maker-online:1.2.4`），执行 `docker compose up -d --no-build`。
5. **验证**：`./rmo version`、`systemctl status rmo`、`curl -fsS http://127.0.0.1:8080/api/v1/status`（确认返回的 `version`/`commit` 正确），检查 `journalctl -u rmo` 或 `docker compose logs --tail=100 rmo` 是否有迁移或维护任务错误，并打开管理端确认游戏库、存档与备份状态正常。
6. 观察一段时间后再删除旧二进制与旧备份；如使用 `latest` 镜像标签，升级前先记录当前镜像 digest/版本标签，便于回滚。

### 回滚步骤

- **仅程序问题、数据库尚未迁移或迁移向后兼容**：停止服务，换回上一版二进制或上一版镜像标签（如 `RMO_IMAGE=...:1.2.3`），启动并验证。
- **数据库已被新版本迁移**：旧版本二进制会拒绝启动（schema 过新）。请停止服务，恢复升级前的数据库备份到数据目录/数据库（恢复会覆盖升级后产生的数据），再启动旧版本二进制或旧镜像。恢复方法见管理端在线备份恢复与 [`docs/features.md`](features.md) 中的备份说明；手工恢复 SQLite 时删除残留的 `rmo.db-wal` / `rmo.db-shm` 后再启动。

> 升级前保留一份可用的旧二进制与升级前数据库备份，是唯一可靠的回滚保障。

## 运维与日志监控

- **日志**：使用 `-log-format json` 输出结构化日志（`-log-level` 控制级别），API/页面/游戏启动请求默认记录 `request_id`、`surface`、`method`、`path`、`status`、`bytes`、`duration_ms`、`client_ip`，静态资源仅在出错或慢请求（≥2s）时记录；响应头带 `X-Request-ID`。systemd 下用 `journalctl -u rmo` 查看，Compose 下用 `docker compose logs -f rmo`。
- **指标与健康检查**：配置 `-metrics-addr`（或 `RMO_METRICS_ADDR`）后，独立监听端口提供 Prometheus 文本格式的 `/metrics`（HTTP 请求计数/耗时/在途请求/5xx、构建信息、运行时间、goroutine/堆、数据库大小与用户数、最近备份与维护时间戳、远程存储节点在线状态/延迟/打包缓存占用）以及 `/healthz`（存活）与 `/readyz`（数据库连通性）。`/metrics` 与 `pprof` 默认仅绑定本机地址，公网部署请勿直接暴露。
- **配置与密钥**：生产环境推荐用 `-config /etc/rmo/rmo.toml`（或 `RMO_CONFIG`）保存非敏感配置，用 `/etc/rmo/rmo.env`（systemd `EnvironmentFile`）或 Compose `.env` 注入密码与密钥；配置文件与环境文件权限设为 `600`，并确保备份加密口令、`RMO_STORAGE_SECRETS_KEY`、S3 Secret Key 不进入版本库或日志。
- **数据与备份**：数据目录（`rmo.db`、WAL 文件、`backups/`）需要可写并纳入备份；内置自动备份默认每 24 小时写入 `<data>/backups` 并保留 7 份，可配置 `-backup-encryption-key` 加密与 `-backup-s3-*` 异地上传。游戏目录以只读方式挂载/授权给服务进程即可，程序从不写入游戏目录。
- **网络部署提示**：若通过局域网 IP 直接访问，`*.localhost` 无法从其他设备解析；请使用真实域名 + 泛域名解析，或在各客户端配置 hosts，或改用路径模式（`-game-routing=path`）。`RMO_PUBLIC_URL` 必须设置为玩家实际访问管理器的地址。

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
- 安全响应头统一在 `internal/securityheaders/security_headers.go` 设置：管理端下发严格 CSP（`script-src 'self'`，主题初始化脚本为 `/theme-init.js`）、`X-Frame-Options: DENY`、`Permissions-Policy` 与 `Referrer-Policy: same-origin`；游戏子域保留 `nosniff` 与 `no-referrer`（不下发严格 CSP，避免破坏 RPG Maker 引擎的内联脚本/eval）。通过 HTTPS 直连或受信任反向代理（`X-Forwarded-Proto: https`）访问时，管理端与游戏子域都会下发 HSTS。
- 静态游戏文件通过 `os.OpenRoot` 限定在登记目录内，拒绝路径穿越；`/save/**`、`/_rmo/**` 与隐藏路径不对外提供。
- HTML 注入前对 JSON 做转义（`<` 等），避免游戏标题或存档名破坏脚本标签。
- 普通玩家访问游戏详情时不会返回服务器文件系统路径。
- 游戏本身是受信任的本地内容：默认子域模式下它与运行时同源，因此游戏脚本理论上可以调用当前游戏子域的存档 API；但无法读取管理器 Cookie 或其他游戏域的数据。路径模式下游戏与管理器同源，游戏脚本可访问管理器同源存储并携带管理器会话 Cookie 调用 API，因此仅适用于受信任的游戏/内部部署。
- 运行时不执行来自网络的 Node.js 代码，仅允许加载游戏目录内的本地 JS/JSON 模块；未支持的内置模块会返回空实现并记录到管理端“最近运行诊断”。

## 已知限制

- 不模拟完整 NW.js / Node.js：Steamworks/Greenworks、`child_process`、`dgram`、`wasi`、原生模块、系统级文件访问、写任意目录等功能不可用（`child_process` / `dgram` / `repl` / `wasi` 提供形状化占位实现并返回 `ERR_RMO_UNSUPPORTED`，同时记录兼容诊断）；`worker_threads.Worker` 对只依赖纯 Node 模块（`crypto`/`buffer`/`path`/`zlib`/`stream`/`events` 等）或虚拟 `fs`（资源/存档通过同源同步 XHR 读取，存档写入回传主线程持久化）与本地相对 CommonJS/ESM（`import`/`export`/`import.meta`、字面量动态 `import()`）文件的脚本会使用独立 Web Worker 真正并行执行；依赖 `nw`/DOM、嵌套 Worker、非字面量动态 `import()`/`require()` 或未支持模块的脚本会回退到主线程内协作式模拟，此时重计算仍会阻塞主线程，并在运行诊断中记录具体回退原因；并行 Worker 的虚拟文件系统是独立的启动快照（并行执行期间主线程的新写入不会实时同步给它，`save/` 之外的写入不持久化，Worker 内无 `localStorage`，`fs.watch` 仅观察 Worker 本地变更）；异步计时器过长时可能在 `exit` 之后才投递消息；`cluster` 只提供主进程标识并对 `fork` 报错；`vm` 为基于 `with` + `eval` 的轻量实现（不支持超时中断、动态 import 限制与完整上下文隔离语义）；`v8.serialize`/`deserialize` 使用与 Node 兼容的 V8 二进制格式（版本 15），支持常见结构化类型、标准 Error 与循环/共享引用，可与真实 Node 进程互相读写；`http2` 提供基于 fetch 的最简客户端（不支持真正 HTTP/2 服务端、流优先级与直接 TLS 套接字），`inspector` 为无操作会话模拟；`dgram`、`repl`、`wasi` 等未实现的内置模块仍以空实现兜底并记录到运行诊断，依赖这些功能的插件功能会退化，但核心游戏与存档通常可运行。
- 目前只镜像引擎经虚拟文件系统写入的存档与配置；插件写入 `localStorage` 与 IndexedDB（含 localforage）的数据会通过插件存储同步进入云端（默认上限 500 条 / 4 MB / 单条 256 KB，可通过 `-storage-max-entries`、`-storage-max-total-kb`、`-storage-max-value-kb` 调整；支持 Map/Set/RegExp/Date/TypedArray/BigInt/Blob/File 等常见值；超限条目会在游戏内解析出键名并跳过，不再阻塞其余条目同步；运行设置面板会显示当前条数与字节占用上限），但通过网络服务或仅在内存中保存的数据不会同步。
- 运行时没有拦截 `localforage` 等浏览器存储；MZ 在 NW 兼容模式下核心存档走的是虚拟文件系统。
- 同步 XHR 仍用于首次读取未缓存的游戏资源（同步 `fs` API 的固有约束）；常用目录列表与已读取/丢失的资源会缓存，存档较大时启动数据会延迟到首次读取再拉取。
- 游戏内音频自动播放受浏览器策略限制，通常需要一次点击/按键后才能播放（RPG Maker 标题画面一般会等待输入）。
- 存档摘要解析是尽力而为：经过深度魔改、额外加密的存档可能只显示文件名；可识别的槽位/自动存档若无法解析会标记为“未识别存档格式”；成员名优先读取存档中的运行时角色名（支持事件/插件动态改名），缺失时回退到 `Actors.json` 或“角色 N”；地点优先使用存档中保存的动态地图显示名（`map._displayName`），否则取当前地图在 `MapInfos.json` 中的名称。
- 离线 PWA 外壳只保证管理器界面可打开，不提供离线游戏或离线存档编辑。
- 虚拟手柄默认使用 MV/MZ 键位（Z / X / Esc / Shift / 方向键），可在游戏内“运行设置”中切换左手布局、自定义虚拟按键映射、启用原生手柄，并按需开启 F5/F8 调试键或配置额外按键；游戏页右侧的全屏按钮可随时切换全屏，并按游戏记住是否全屏（默认进入游戏自动全屏，“进入游戏自动全屏”开关可取消）；如果游戏插件完全重写了按键映射，可能需要进一步调整设置（也可导入其他游戏导出的配置 JSON）。
- iOS Safari 对非视频元素不提供标准全屏 API；可通过“添加到主屏幕”获得更沉浸的显示效果。横屏或全屏时请保持设备方向解锁。Android Chrome 在普通标签页中通过 Fullscreen API 进入全屏时会显示浏览器自带的底部“退出全屏”提示，网页无法隐藏；可“添加到主屏幕”后从主屏幕图标启动 PWA 全屏模式避开该提示。
- 默认使用 SQLite（WAL，单写连接 + 可配置只读连接池），单机与中小规模多用户足够；需要外部数据库时可通过 `-database-url` 切换到 PostgreSQL，两种后端支持完整功能与备份恢复。SQLite 写事务在单连接上串行化；PostgreSQL 写事务通过按用户/游戏/权限域的事务级 advisory lock 保持版本号/配额/快照检查的原子性，并使用可配置写连接池（`-db-write-conns`，默认 4）让不同用户的写操作并行执行；纯读查询通过 `-db-read-conns`（默认 4）并发执行。
- 未实现 OIDC / 反向代理单点登录等高级单点登录能力；存档内容已支持配置 `-save-encryption-key` 使用 AES-256-GCM 加密存储，并可通过 `-save-encryption-old-keys` 轮换密钥（详见 [`features.md`](features.md)）；TOTP 两步验证为可选功能（未开启时仅需密码）。登录限流为单进程内存计数（重启后清零）；按账号维度的临时锁定可能被用于短期锁定指定账号（默认 5 分钟），反向代理后需配置 `-trusted-proxies` 才能按真实客户端 IP 计数，公网部署请放在 HTTPS 后并限制不必要的访问。

## 命令行运维工具

`rmo` 二进制同时提供离线运维命令（会读取与服务端相同的 `RMO_*` 环境变量/TOML 配置，也支持 `-data <dir>`、`-database-url <url>`、`-config <file>`）：

- `rmo user list`：列出用户（ID、角色、禁用状态、配额、创建时间）。
- `rmo user create <name> [-password <pw>] [-role admin|user] [-quota-mb N]`：创建用户；未提供 `-password` 时读取 `RMO_CLI_PASSWORD` 或标准输入。
- `rmo user passwd <name> [-password <pw>]`：重置密码并吊销该用户的登录会话、运行会话与启动票据。
- `rmo user disable|enable <name>`、`rmo user delete <name>`（拒绝删除最后一个可用管理员）。
- `rmo backup [file] [-force]`：在线生成数据库备份（配置 `-backup-encryption-key` 时自动加密为 `.enc`），默认写入备份目录 `rmo-manual-时间戳.db`。
- `rmo restore <backup.db[.enc]> [-yes]`：离线恢复前先执行隔离校验与迁移，再替换当前数据库并吊销所有登录会话；建议先停止服务进程。
- `rmo doctor [-json]`：检查嵌入运行时资源、数据目录可写性、数据库连接与计数、游戏根目录、自动备份与加密配置，发现问题时返回非零退出码。
- `rmo sync -server <url> -token <rmo_pat_...> -game <key|id> -dir <save 目录> [-mode both|push|pull] [-prefer local|remote] [-dry-run]`：使用个人访问令牌在桌面版 `save/` 目录与云端存档之间双向同步（本地新增/修改上传、云端新增下载；双方不同默认报告冲突并按非零退出码返回，可用 `-prefer` 选择保留本地或云端；也可用 `RMO_SYNC_SERVER` / `RMO_SYNC_TOKEN` 提供默认值），适合配合任务计划/定时任务实现桌面存档自动直传。

