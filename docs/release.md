# 发布流程

当前采用**手动发布**（暂未启用自动发布工作流）：维护者在本地完成构建、测试、打包与校验，再手动上传 Release 附件或推送镜像。

## 版本号与构建元数据

- 发布版本号遵循 SemVer，例如 `v1.2.3` 或 `1.2.3`；建议使用带前缀 `v` 的 Git 标签记录发布点。
- 构建脚本通过 `-ldflags` 注入以下信息（见 `internal/app/version.go`）：
  - `Version`：去掉前缀 `v` 的版本号（`RMO_VERSION` 可覆盖）；
  - `Commit`：提交短哈希（12 位，`RMO_COMMIT` 可覆盖）；
  - `BuildTime`：UTC 的 RFC3339 构建时间（`RMO_BUILD_TIME` 可覆盖）。
- 未显式注入时，`Version` 回退为 `dev`，`Commit` 会尝试从 Go 构建信息中的 VCS 版本读取。
- 可通过以下方式查看当前版本：
  - 命令行：`rmo version`（也支持 `-version` / `--version`）；
  - 管理器接口：`GET /api/v1/status` 返回 `version`、`commit`、`build_time`；
  - 指标端口：`/healthz`、`/readyz` 返回 `version` 与 `commit`，`rmo_build_info` 指标带 `version`、`commit`、`go_version`；
  - 容器镜像标签/标签元数据：`org.opencontainers.image.version` / `revision` / `created`。

## 本地构建

本地构建脚本在未指定 `RMO_VERSION` 时会从 `git describe --tags --always --dirty` 自动取版本（去掉前缀 `v`），并注入当前提交与 UTC 构建时间：

```bash
# 使用当前仓库版本信息构建（含 typecheck、前端构建与 Go 测试）
./build.sh
./rmo version

# 指定输出路径与发布版本元数据
RMO_OUTPUT=dist/rmo ./build.sh

# 显式指定版本信息并交叉编译
GOOS=linux GOARCH=arm64 RMO_OUTPUT=dist/rmo-linux-arm64 \
RMO_VERSION=1.2.3 RMO_COMMIT=abc123def456 RMO_BUILD_TIME=2026-01-01T00:00:00Z ./build.sh
```

Windows 使用 `.\build.ps1`，支持相同的 `RMO_VERSION`、`RMO_COMMIT`、`RMO_BUILD_TIME` 环境变量；`build.ps1` 输出 `rmo.exe` 并打印实际注入的版本与提交。

构建后可在另一个终端验证运行中的版本：

```bash
./rmo version
./rmo -data ./data          # 另开终端：curl http://127.0.0.1:8080/api/v1/status
```

## 自动打包发布归档

`scripts/package.mjs` 是跨平台（Windows / Linux / macOS）的打包脚本，内置 tar.gz / zip 写入器，不依赖系统 `tar`、`zip` 或 `sha256sum`：

```bash
# 默认构建并打包 Linux + Windows amd64 x86-64-v3 安装包到 dist/，
# 同时生成 checksums.txt（Linux 归档中的 rmo 具有 0755 可执行权限）
# 默认只执行 pnpm run check，不跑 Go 测试
pnpm run package

# 需要时额外运行 Go 测试
pnpm run package -- --with-tests

# 自定义目标与输出目录；首次运行已执行过 pnpm run check 时可跳过检查加速打包
pnpm run package -- --targets "linux/amd64/v3,windows/amd64/v3" --output dist --skip-check

# 指定版本信息
RMO_VERSION=1.2.3 pnpm run package
```

支持的参数：`--targets <os/arch[/goamd64],...>`（默认 `linux/amd64/v3,windows/amd64/v3`，也可用环境变量 `RMO_TARGETS`）、`--output <dir>`（默认 `dist`，也可用 `RMO_OUT_DIR`）、`--skip-check`、`--with-tests`（默认跳过 Go 测试）。版本元数据仍由 `RMO_VERSION` / `RMO_COMMIT` / `RMO_BUILD_TIME` 控制。

## 手动打包发布归档（可选）

如果需要分发多平台二进制，可在本地逐个平台交叉编译并归档（需要 `tar`、`zip`、`sha256sum`；Windows 可用 7-Zip 与 `certutil`）：

```bash
VERSION=1.2.3
COMMIT="$(git rev-parse --short=12 HEAD)"
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
mkdir -p dist

for target in "linux amd64" "linux arm64" "darwin amd64" "darwin arm64" "windows amd64" "windows arm64"; do
  set -- $target
  os="$1"; arch="$2"; ext=""
  [ "$os" = "windows" ] && ext=".exe"
  # 首次已执行过 ./build.sh 时，可只重跑 go build 复用已构建的前端产物
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X rpgmaker-online/internal/app.Version=${VERSION} -X rpgmaker-online/internal/app.Commit=${COMMIT} -X rpgmaker-online/internal/app.BuildTime=${BUILD_TIME}" \
    -o "dist/rmo-${os}-${arch}${ext}" .
  stage="dist/stage"
  rm -rf "$stage"; mkdir -p "$stage"
  cp "dist/rmo-${os}-${arch}${ext}" "$stage/rmo${ext}"
  cp README.md LICENSE rmo.example.toml node.example.toml "$stage/"
  if [ "$os" = "windows" ]; then
    (cd "$stage" && zip -qr "../rmo_${VERSION}_${os}_${arch}.zip" .)
  else
    tar -C "$stage" -czf "dist/rmo_${VERSION}_${os}_${arch}.tar.gz" .
  fi
done
rm -rf dist/stage dist/rmo-*
(cd dist && sha256sum rmo_* > checksums.txt)
```

归档命名建议保持：`rmo_<version>_<os>_<arch>.tar.gz`（Windows 为 `.zip`），并附 `checksums.txt`；归档内包含二进制 `rmo`（Windows 为 `rmo.exe`）、`README.md`、`LICENSE`、`rmo.example.toml` 与 `node.example.toml`。

## 容器镜像构建

本地构建时可通过 `--build-arg` 注入同样的构建元数据（不传时为 `dev` / `unknown`）：

```bash
docker build -t rpgmaker-online:1.2.3 \
  --build-arg VERSION=1.2.3 \
  --build-arg COMMIT=abc123def456 \
  --build-arg BUILD_TIME=2026-01-01T00:00:00Z \
  .

docker run --rm --entrypoint rmo rpgmaker-online:1.2.3 version

# 多架构构建示例（需先 docker login 目标镜像仓库）
docker buildx build --platform linux/amd64,linux/arm64 \
  --build-arg VERSION=1.2.3 --build-arg COMMIT=abc123def456 --build-arg BUILD_TIME=2026-01-01T00:00:00Z \
  -t <registry>/<owner>/rpg-maker-online:1.2.3 -t <registry>/<owner>/rpg-maker-online:latest \
  --push .
```

`Dockerfile` 使用 `--platform=$BUILDPLATFORM` 在构建机原生架构上运行 Go 测试并交叉编译目标架构，因此多架构构建不需要在 QEMU 下执行测试。是否附带 `latest` 标签请按实际发布策略决定（预发布版本建议不要移动 `latest`）。

## 手动发布步骤

1. 确认 `main` 分支的 CI 全部通过，并已完成需要的手动验证（如相关 E2E）。
2. 确认本次版本需要写入文档的变更已经提交（配置项变更需同步更新 `docs/configuration.md`，新功能/限制需同步更新对应文档）。
3. 在待发布的提交上打标签并推送（用于记录发布点）：

   ```bash
   git checkout main
   git pull --ff-only
   git tag -a v1.2.3 -m "RPG Maker Online v1.2.3"
   git push origin v1.2.3
   ```

4. 按上文执行本地构建、打包（可选）与容器镜像构建，验证 `rmo version` 输出。
5. 手动创建 GitHub Release（或在发布平台上传附件），上传归档与 `checksums.txt`，填写发布说明；如使用镜像仓库，手动推送并核对标签与 digest。
6. 通知部署方按 [`docs/operations.md`](operations.md) 的升级流程升级。

> 如果发布内容需要更正，删除对应 Release 与远端标签（`git push --delete origin v1.2.3`），修正后重新打标签并重新构建上传。

## 发布前检查清单

- [ ] `main` 的 CI（Go 测试、race/覆盖率、Windows 构建、前端 lint/typecheck/构建/单测、E2E）全部通过。
- [ ] 版本号遵循 SemVer。
- [ ] 配置项、部署说明、API 与功能文档随代码同步更新。
- [ ] 已在本地执行 `./build.sh`（或 `./build.ps1`）并确认 `rmo version` 输出正确。
- [ ] Dockerfile / `compose.yaml` 有改动时，已本地构建镜像并验证 `/api/v1/status` 与 `docker compose config`。
- [ ] 归档校验和与发布说明中的敏感信息已检查。
