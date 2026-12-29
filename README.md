# RPG Maker Online

在浏览器里运行、管理多个 RPG Maker MV / MZ 游戏的自托管游戏管理器。

## 功能概览

- **运行与存储**：单个 Go 二进制提供管理端、游戏运行代理与存档 API；支持本地目录、SMB/UNC 网络共享、S3 兼容对象存储、远程存储节点及 `.rmopk` / tar / zip / 7z 压缩包，游戏原文件只读不修改。
- **云端存档**：MV/MZ 存档、配置与插件存储保存到 SQLite / PostgreSQL，支持历史版本、自动与整包快照回滚、存档对比和存储配额。
- **账号与权限**：Argon2id 密码、TOTP 两步验证、按游戏访问权限、用户分组、批量管理、审计日志与在线备份恢复。
- **游戏库与社区**：评分评价、标签筛选、游玩统计、站点公告、自定义封面、元数据自动获取与 PWA 管理端。
- **运维与扩展**：结构化日志与访问日志、Prometheus 指标与健康检查、持久化配置与可扩展的运行时消息字典（`en` / `zh`）。

完整功能说明见 [`docs/features.md`](docs/features.md)。构建元数据、手动发布与打包流程见 [`docs/release.md`](docs/release.md)。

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

也可以直接运行 `.\build.ps1`（Windows）或 `./build.sh`（Linux / macOS / WSL / Git Bash）完成子模块初始化、依赖安装、构建、测试、编译；`build.sh` 支持通过 `RMO_OUTPUT` 指定输出路径，以及用 `GOOS` / `GOARCH` 交叉编译。两个脚本都会自动从 Git 标签/提交注入版本、提交与构建时间（可用 `RMO_VERSION` / `RMO_COMMIT` / `RMO_BUILD_TIME` 覆盖），构建后可执行 `.\rmo.exe version`（或 `./rmo version`）查看。`pnpm run build:cheat` 会在子模块缺少生成文件时自动安装依赖并构建；已存在生成文件时默认跳过，更新子模块后可用 `pnpm run build:cheat:force` 强制重建。生成的作弊 UI 文件被其子模块 `.gitignore` 忽略，但会被打包进 `rmo.exe`，运行时无需额外目录。

也可以使用仓库根目录的 `compose.yaml` 与 `.env.example` 通过 Docker Compose 部署；如需分发预编译归档或多架构镜像，可按 [`docs/release.md`](docs/release.md) 手动构建打包。

启动后：

1. 打开 <http://localhost:8080>，首次进入按提示创建管理员账号。
2. 进入 **游戏管理**，输入服务器上的游戏目录或 SMB/UNC 共享路径并点击 **扫描目录 / 扫描共享**（会自动查找两层目录内的 MV/MZ 游戏）。
3. 勾选检测到的游戏并 **登记所选**。
4. 回到 **游戏库**，点击 **开始游戏**，游戏会在新标签页以独立子域（默认）或路径前缀运行。

本地模式下游戏地址形如 `http://g8k2m4q.localhost:8080/`。`*.localhost` 会被现代浏览器解析到本机回环地址，无需配置 hosts。若不想配置泛域名，可使用 `-game-routing=path`（或 `both`），游戏地址变为 `http://localhost:8080/play/g8k2m4q/`；详见“路径模式”。

> 修改前端或运行时源码后需要重新执行 `pnpm run build` 再 `go build`，因为构建产物通过 `go:embed` 编进二进制。`web/admin/dist` 与 `web/runtime/dist` 不纳入版本控制（仅跟踪 `placeholder.txt` 供 `go:embed` 匹配）；全新克隆后也必须先执行 `pnpm run build`，否则 Go 测试或编译出的程序会因缺少前端/运行时产物而无法启动。

## 文档

| 文档 | 内容 |
|---|---|
| [功能详情](docs/features.md) | 全部功能的分主题详细说明 |
| [配置与存储](docs/configuration.md) | 全部命令行参数/环境变量、SQLite/PostgreSQL、SMB/UNC、S3/Garage/SeaweedFS |
| [运行时、压缩包与触屏](docs/runtime.md) | `.rmopk` 使用说明、NW.js 兼容层、虚拟文件系统、存档同步、PWA 与虚拟手柄 |
| [压缩包格式规范](docs/PACK_FORMAT.md) | `.rmopk` 二进制布局、打包规则、转换性能与 S3 基准 |
| [部署、升级、安全与已知限制](docs/operations.md) | 发布包与容器部署、systemd/Compose/Windows 示例、反向代理、升级回滚、安全说明、已知限制 |
| [发布流程](docs/release.md) | 构建元数据、本地构建、手动打包与容器镜像、发版检查清单 |
| [测试与性能基准](docs/testing.md) | 测试命令、CI 覆盖、基准与 pprof 剖析 |
| [HTTP API 参考](docs/api.md) | 管理器与运行时接口约定、错误格式、主要端点速查 |
| [开发、目录结构与后续方向](docs/development.md) | 代码目录结构、内部包与后续可扩展方向 |

