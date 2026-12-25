# 测试与性能基准

## 测试

CI（`.github/workflows/ci.yml`）除运行 Go 测试（带 `-race` 与覆盖率输出）、前端类型检查/构建与单测（输出覆盖率）、合成夹具 API/浏览器回归外，还会执行 `gofmt` 检查、`go vet ./...`、`go mod tidy -diff`、`staticcheck ./...`、`govulncheck ./...`、Go 覆盖率门禁（`RMO_GO_COVERAGE_MIN`，默认 70%）、ESLint/Prettier 检查以及 i18n 完整性单测；管理端构建完成后还会通过 `web/admin/scripts/check-bundle.mjs` 检查入口包/启动 gzip/总 JS 与 CSS 预算，并确认每个路由视图都独立分块。依赖更新由 `.github/dependabot.yml` 每周检查（Go、根/管理端/运行时/E2E 的 npm、GitHub Actions 与 Docker）。提交前可先在本地运行 `gofmt -l *.go`、`go vet ./...`、`go mod tidy -diff`、`go run honnef.co/go/tools/cmd/staticcheck@latest ./...`、`go run golang.org/x/vuln/cmd/govulncheck@latest ./...`、`pnpm run lint`、`pnpm run format:check`、`pnpm --dir web/admin test` 与 `pnpm --dir web/runtime test`。

```powershell
go test ./...                       # Go 单元/集成测试（无需真实游戏）
RMO_TEST_PG_URL='postgres://user:pass@127.0.0.1:5432/rmo_test?sslmode=disable' go test ./...  # 全套测试切到 PostgreSQL（每用例独立 schema）
go test -race ./...                 # Go 竞态检测（CI 同款，耗时较长）
go test ./... -count=1 -covermode=atomic -coverprofile=coverage.out
go tool cover -func=coverage.out | tail -1   # Go 覆盖率摘要（当前约 77%）
RMO_GO_COVERAGE_MIN=70 node scripts/check-go-coverage.mjs coverage.out  # 覆盖率门禁（CI 同款阈值）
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
node tests/e2e/api-fixtures.mjs     # 自包含 API 回归：用 tests/fixtures/games.mjs 生成合成 MV/MZ 夹具并自启服务，无需真实游戏或浏览器（含管理概览磁盘状态与存储密钥指纹）
node tests/e2e/browser-fixtures.mjs # 自包含浏览器 E2E：用合成夹具验证初始化、扫描登记、详情页分页/跨页勾选、游戏管理/概览/存储页、路径模式游戏运行、设置/全局默认/预设导出与插件存储同步（CI 使用）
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

`BenchmarkPackRealGame` 会在仓库下 `bench-data/`（gitignore，可用 `RMO_BENCH_DIR` 改到其他磁盘目录，勿用 `/tmp` 内存盘）生成约 560 MiB / 3,054 文件的夹具并复用；`-bench '^BenchmarkPackRealGame$/ColdDisk'` 只跑逐次驱逐页缓存的冷磁盘场景。完整说明与结果见 [`docs/PACK_FORMAT.md`](PACK_FORMAT.md)。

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
