# 测试与性能基准

## 测试

CI（`.github/workflows/ci.yml`）除运行 Go 测试（带 `-race` 与覆盖率输出）、前端类型检查/构建与单测（输出覆盖率）、合成夹具 API/浏览器回归、下载真实 MV/MZ 游戏的浏览器功能回归（含作弊 UI/平板/快照/公告/原目录导入/PWA/全新实例/新用户流程）以及合成夹具与真实游戏两套浏览器性能回归（`perf-browser.mjs`、`perf-real-games.mjs`，CI 使用 `RMO_PERF_SAMPLES=5` 与 `RMO_PERF_BUDGET_SCALE=1.5`）外，还会执行 `gofmt` 检查、`go vet ./...`、`go mod tidy -diff`、`staticcheck ./...`、`govulncheck ./...`、Go 覆盖率门禁（`RMO_GO_COVERAGE_MIN`，默认 70%）、Go fuzz 快速冒烟（每个目标 3 秒）、OpenAPI/Markdown 文档同步与路由一致性校验（`internal/apidoc` 与 `TestOpenAPIDocumentedRoutesMatchRouter`）、ESLint/Prettier 检查以及 i18n 完整性单测；管理端构建完成后还会通过 `web/admin/scripts/check-bundle.mjs` 检查入口包/启动 gzip/总 JS 与 CSS 预算，并确认每个路由视图都独立分块。依赖更新由 `.github/dependabot.yml` 每周检查（Go、根/管理端/运行时/E2E 的 npm、GitHub Actions 与 Docker）。提交前可先在本地运行 `gofmt -l *.go`、`go vet ./...`、`go mod tidy -diff`、`go run honnef.co/go/tools/cmd/staticcheck@latest ./...`、`go run golang.org/x/vuln/cmd/govulncheck@latest ./...`、`pnpm run lint`、`pnpm run format:check`、`pnpm --dir web/admin test` 与 `pnpm --dir web/runtime test`。

```powershell
go test ./...                       # Go 单元/集成测试（无需真实游戏）
RMO_TEST_PG_URL='postgres://user:pass@127.0.0.1:5432/rmo_test?sslmode=disable' go test ./...  # 全套测试切到 PostgreSQL（每用例独立 schema）
go test -race ./...                 # Go 竞态检测（CI 同款，耗时较长）
go test ./... -count=1 -covermode=atomic -coverprofile=coverage.out
go tool cover -func=coverage.out | tail -1   # Go 覆盖率摘要（当前约 77%）
RMO_GO_COVERAGE_MIN=70 node scripts/check-go-coverage.mjs coverage.out  # 覆盖率门禁（CI 同款：全局 70% + 各纯模块更高门槛）
go test ./internal/packfmt -run='^$' -fuzz='^FuzzParseIndex$' -fuzztime=30s      # 压缩包索引解析 fuzz
go test ./internal/app -run='^$' -fuzz='^FuzzWalkSaveZip$' -fuzztime=30s                  # 存档 zip 导入校验 fuzz
go test ./internal/backupcrypto -run='^$' -fuzz='^FuzzDecryptBackupFrames$' -fuzztime=30s  # 加密备份帧解析 fuzz
go test ./internal/savemeta -run='^$' -fuzz='^FuzzLZDecompressBase64$' -fuzztime=30s       # MV LZString 解压 fuzz
go test ./internal/gamemeta -run='^$' -fuzz='^FuzzParseDLsite$' -fuzztime=30s              # 元数据页面解析 fuzz
go run ./scripts/gen-openapi                                                                # 更新 docs/openapi.json 与 docs/api.md
go test ./internal/apidoc ./internal/app -run 'Test(OpenAPI|GeneratedDocs)' -count=1          # 文档同步与路由一致性校验
pnpm run test:runtime:coverage      # 运行时单测 + Node 覆盖率与阈值（当前基线 58%/48%/64%，行/函数/分支）
pnpm run test:admin:coverage        # 管理端单测 + Vitest V8 覆盖率（当前基线阈值 26%/22%/24%/25%，行/函数/分支/语句）
node tests/e2e/smoke.mjs            # 真实 MV/MZ 冒烟 + 截图（需先启动服务并登记游戏）
node tests/e2e/gameplay.mjs         # 真实游戏流程：标题与音频解锁 → 新游戏地图 → 菜单/存读档场景 → 切换地图 → 存档摘要 → 重载读档
node tests/e2e/archive.mjs          # 真实游戏打包 .rmopk → 扫描登记 → 打包内启动标题/音频/新游戏地图与 Range 媒体读取
node tests/e2e/convert.mjs          # 真实游戏管理端转换为 .rmopk → 源保留/切换 → 打包内运行 → 源往返切换与刷新
node tests/e2e/pathmode.mjs         # 真实游戏路径模式：/play/<key>/ 启动链接 → 完整 gameplay 回归（音频/地图/存读档/换图）
node tests/e2e/upload.mjs           # 真实游戏 tar 压缩包上传 → 转换任务 → 登记/审计 → 从生成的包运行
node tests/e2e/extended.mjs         # 持久化、版本恢复、双标签冲突、导入导出、删除/恢复
node tests/e2e/journal.mjs          # 断网写入 → 刷新后日志恢复上传
node tests/e2e/fresh-ui.mjs         # 全新实例：初始化 → 扫描登记 → 游戏库 → 创建用户（默认 8090 端口）
node tests/e2e/tablet.mjs           # 平板回归：768/1024 响应式布局 + 触屏虚拟手柄按键/多指/切换（默认 8090）
node tests/e2e/runtime-ui.mjs       # 运行时 UI 回归：设置状态/调试键/触屏布局拖拽/同步暂停/沉浸按钮恢复/重置（默认 8090）
node tests/e2e/features.mjs         # 原目录存档导入、槽位/摘要解析、PWA 离线外壳（默认 8090，会清空测试账号存档！）
node tests/e2e/cheat.mjs            # 内置作弊 UI：按需加载（Ctrl+C 首次触发）、嵌入资源、原目录未修改（默认 8090）
node tests/e2e/compat.mjs           # 单游戏运行配置：禁用内置作弊 UI 不注入、禁用存档显示提示并拒绝引擎存档
node tests/e2e/snapshots.mjs        # 存档快照、用户配额、自助修改密码 UI 回归（默认 8090，建议独立测试库）
node tests/e2e/reviews-announcements.mjs  # 评价提交/修改/管理员删除、游戏库标签筛选与评分、公告发布/关闭/编辑重显/停用/删除、管理概览（默认 8090）
node tests/e2e/ui-shots.mjs         # 可选：截取管理器各页面用于目视检查
node tests/e2e/api-fixtures.mjs     # 自包含 API 回归：用 tests/fixtures/games.mjs 生成合成 MV/MZ 夹具并自启服务，无需真实游戏或浏览器（含管理概览磁盘状态与存储密钥指纹）
node tests/e2e/browser-fixtures.mjs # 自包含浏览器 E2E：用合成夹具验证初始化、扫描登记、详情页分页/跨页勾选、游戏管理/概览/存储页、路径模式游戏运行、设置/全局默认/预设导出、插件存储同步、并行 worker_threads 虚拟 fs 与回退诊断（CI 使用）
node scripts/fetch-test-games.mjs && pnpm run e2e:real-games  # 下载/复用真实 MV/MZ 测试游戏并跑真实游戏功能 E2E
node tests/e2e/perf-real-games.mjs   # 真实游戏浏览器性能回归：冷启动到标题、资源读取、存档同步、新游戏/地图切换/Menu/Save/Load 场景加载（CI 同款）
node tests/e2e/perf-browser.mjs     # 自包含真实浏览器响应耗时：合成夹具 + 预置数据，测量管理端/运行时 API、冷/热启动缓存、gzip、304、页面导航与 SPA 点击耗时（需浏览器，见下）
pnpm --dir web/runtime test        # 运行时纯逻辑单测（偏好规范化、虚拟文件系统、合成按键事件、路径模式 URL/CSS 重写）
pnpm --dir web/admin test          # 管理端单测（i18n 完整性、存档/快照表格分页与页码收敛、Vue 组件交互）
```

`scripts/check-go-coverage.mjs` 在全局 70% 语句覆盖率之外，对自包含纯模块执行更高的按包门槛：`savemeta` 95%、`packfmt` 82%、`backupcrypto` 78%、`gamemeta` 72%，以及 `otp` 88%、`clientip` / `localpath` 94%、`lrucache` / `gamequery` 95%、`ratelimit` 82%、`singleflight` 98%、`quickack` 80%、`savecrypto` 86%、`nodeproto` 75%、`diskfree` 80%；新增/修改这些模块后请在本地跑 `pnpm run test:coverage` 确认不退化。

Go fuzz 目标（正常 `go test ./...` 会执行它们的种子语料；`-fuzz` 模式用于持续变异，CI 对每个目标跑 3 秒冒烟）：

- `internal/packfmt`：`FuzzParseHeader`、`FuzzParseFooter`、`FuzzParseIndex`、`FuzzNormalizeEntryName`、`FuzzChunkedReader`（分块 zstd 读取）；
- `internal/app`：`FuzzWalkSaveZip`（存档 zip 上传/导入的条目校验与解压上限）、`FuzzDirectArchiveIndexes`（直接读取的 zip/7z/tar 游戏压缩包索引）；
- `internal/backupcrypto`：`FuzzDecryptBackupFrames`（解密帧长度/认证/尾部校验）；
- `internal/savemeta`：`FuzzLZDecompressBase64`、`FuzzDecodeSaveJSON`、`FuzzSummarizeSaveJSON`；
- `internal/gamemeta`：`FuzzParseBangumi`、`FuzzParseDLsite`、`FuzzParseGenericCatalog`、`FuzzParseSteamAndVNDB`。

除 CI 的 3 秒冒烟外，`.github/workflows/fuzz-schedule.yml` 每周一自动运行更长的 fuzz（默认每个目标 20 秒，可手动触发并用仓库变量 `RMO_FUZZ_TIME` 调整）。

`fresh-ui.mjs`、`tablet.mjs`、`runtime-ui.mjs`、`features.mjs`、`cheat.mjs`、`snapshots.mjs`、`reviews-announcements.mjs` 默认连接 `http://localhost:8090`，请使用独立测试数据目录启动服务（例如 `.\rmo.exe -addr 127.0.0.1:8090 -data .\test-data`）。其中 `features.mjs` 会先删除管理员在测试实例中 MV/MZ 游戏下的现有云端存档再重新导入，`snapshots.mjs` 会执行整包回滚（移除快照之后新增的存档），`reviews-announcements.mjs` 会临时为测试游戏追加唯一标签并在结束后恢复、创建并删除测试玩家与公告，**均切勿指向存放真实进度的数据库**。

E2E 脚本默认使用 `http://localhost:8080`、管理员 `admin / admin12345`，需要库中至少各有一个 MV 与 MZ 游戏；可用环境变量 `RMO_BASE`、`RMO_USER`、`RMO_PASS`、`RMO_BROWSER`、`RMO_HEADLESS=0` 覆盖。脚本位于 `tests/e2e`，使用 `playwright-core` 驱动本机 Edge/Chrome，不额外下载浏览器。

### 真实测试游戏（自动下载 + 本地缓存）

真实游戏不提交到仓库。`tests/fixtures/real-games.json` 固定了两个公开游戏及来源版本，`scripts/fetch-test-games.mjs` 按需下载到被 gitignore 的 `test-games/`（可用 `RMO_TEST_GAMES_DIR` 覆盖）：

- MV：`GameDev: The Beginning`（`yancharkin/game_jams` 仓库 `[igmc_2017]_gamedev_the_beginning`，固定 commit，约 26 MB；代码 MIT、作者素材 CC BY-SA 4.0，内嵌插件保留各自许可）。
- MZ：`Hitori`（`J10Official/Hitori` Release `itch-build-2026-10-21`，固定 SHA-256，约 139 MB；免费游戏，内含 MZ 加密资源与 VisuStella 插件，第三方素材/插件不可再分发，仅从上游按需下载）。

```bash
node scripts/fetch-test-games.mjs              # 本地：首次下载并校验，之后直接复用 test-games/ 缓存
node scripts/fetch-test-games.mjs --refresh    # 忽略缓存强制重新下载（CI 使用）
node scripts/fetch-test-games.mjs --list       # 查看清单
pnpm run e2e:real-games                        # 独立实例登记两款游戏并跑完整真实游戏功能套件
node tests/e2e/real-games.mjs smoke cheat      # 只跑指定脚本（cheat 需要已构建内置作弊 UI）
pnpm run e2e:perf:real                         # 真实游戏浏览器性能回归
```

默认真实游戏套件包含：`smoke`、`gameplay`（真实游戏标题画面与用户手势音频解锁验证标题 BGM 播放，含 MZ 加密 `.ogg_` 资源；新游戏进入起始地图并检查插件/精灵集/无错误；进入真实插件定制的菜单/存档/读档场景；在运行中的地图上存档并验证云端槽位摘要；切换到另一张地图验证地图加载与精灵集；重新加载页面后通过引擎读档恢复原地图与队伍；同时确认运行诊断无错误且无失败资源请求）、`archive`（用 `rmo pack` 把两款真实游戏打成 `.rmopk`，在独立实例中仅扫描并登记压缩包，再验证打包内启动标题与 BGM、进入新游戏地图以及视频媒体 Range 读取）、`convert`（先扫描登记真实游戏原目录，再通过管理端 `POST /api/v1/admin/games/{id}/pack` 打包转换并轮询任务进度，确认输出包路径/大小、原目录与原始源保留、游戏切换到 pack 存储并从生成包运行；随后把 MV 游戏切换回保留的原目录源再切回压缩包并刷新信息）、`pathmode`（以 `-game-routing=path` 启动独立实例，确认真实游戏 launch 跳转为 `/play/<key>/_rmo/enter?...`，并在路径前缀下完整运行 gameplay 回归覆盖标题/音频/菜单与存读档场景/换图/跨页读档）、`upload`（把真实 MV 游戏目录以带包装目录的未压缩 `.tar` 经 `POST /api/v1/admin/games/upload` 上传，轮询转换任务并校验游戏元数据/输出包/原目录未修改/审计日志，再从服务端生成的 `.rmopk` 启动标题与新游戏地图）、`extended`、`journal`、`cheat`、`compat`（通过管理端 PATCH 单游戏运行配置：禁用作弊 UI 后真实 MV 启动无 `cheat` boot/脚本/样式请求与 `#app` 但游戏仍正常显示标题；禁用存档后真实 MZ 显示禁用横幅、引擎存档被服务端 403 拒绝且云端不落盘，结束后恢复配置）、`tablet`、`runtime-ui`、`snapshots`、`reviews-announcements`、`features`（用真实引擎生成存档夹具写入桌面 save 目录，验证 MV UI 导入与 MZ API 导入的槽位摘要、跳过非法文件名、原目录未修改、PWA/SW 离线外壳，结束后清理夹具）与 `fresh-ui`（独立干净实例验证初始化→扫描登记→建用户）。

CI 不使用 `actions/cache` 保存游戏目录，每次都用 `--refresh` 重新下载并校验；本地只在首次下载后复用缓存。`real-games.mjs` 会自动设置 `RMO_MV_ROOT`、`RMO_MZ_ROOT`、`RMO_MV_DIR`、`RMO_MZ_DIR`、`RMO_GAME_PATH` 等变量；`cheat.mjs`、`fresh-ui.mjs`、`features.mjs` 的默认路径也已指向该缓存。CI 会先执行 `pnpm run build:cheat` 使内置作弊 UI 参与真实游戏断言。

已用本机真实样本验证：

- MV：`CallGate`（`www/` 结构，含多个要求 NW.js 的插件）——到标题画面并正常渲染、真实插件启动写入的存档成功入库。
- MZ：`異世界モン娘悦楽記`（根目录结构，含 `fs`/`nw.gui` 插件）——到启动画面并正常渲染、存档往返成功。

## 性能基准与剖析

内置 Go 基准覆盖管理器 API、启动包构建/缓存、存档导出、快照下载/对比和 zip 导入：

```bash
go test -run '^$' -bench . -benchmem ./...   # 或 pnpm run bench
go test -run '^$' -bench 'BenchmarkExportSavesZip|BenchmarkServeBoot' -benchmem -benchtime=2s ./...
go test ./internal/app -run '^$' -bench '^BenchmarkPackRealGame$' -benchmem -benchtime=1s   # 真实规模 pack/tar/目录；夹具在 ./bench-data（可用 RMO_BENCH_DIR 覆盖）
go test ./internal/app -run '^$' -bench 'BenchmarkPack(Build|Read)RealCache' -benchmem -benchtime=1s   # 真实缓存 MV/MZ 游戏打包与资源读取；需要 test-games 缓存
go test -race ./... -count=1                 # 竞态检测
```

`BenchmarkPackRealGame` 会在仓库下 `bench-data/`（gitignore，可用 `RMO_BENCH_DIR` 改到其他磁盘目录，勿用 `/tmp` 内存盘）生成约 560 MiB / 3,054 文件的夹具并复用；`-bench '^BenchmarkPackRealGame$/ColdDisk'` 只跑逐次驱逐页缓存的冷磁盘场景。完整说明与结果见 [`docs/PACK_FORMAT.md`](PACK_FORMAT.md)。

`BenchmarkPackBuildRealCache` / `BenchmarkPackReadRealCache` 直接读取由 `scripts/fetch-test-games.mjs` 缓存的 `test-games/gamedev-the-beginning`（MV）与 `test-games/hitori`（MZ），可用 `RMO_TEST_GAMES_DIR` 指向其他缓存目录；缓存缺失时自动 skip。构建基准区分 `Core` 与 `CLIIncrementalVerify`（含写时增量校验 + 快速结构校验），读取基准对比 `LocalDir` 与 `PackZstdAuto` 的小文件资源读取以及最大资源的流式读取。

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

### 真实浏览器后端响应耗时测试

`tests/e2e/perf-browser.mjs` 面向真实浏览器端到端路径，而不是进程内 `httptest`：自动生成合成 MV/MZ 夹具并启动独立服务进程，预置 20 个普通用户（共 21 个账号）、66 个存档（含修订与运行时存档）、4 个快照、80 条插件存储和 200 条诊断事件，再用无头 Chromium 的真实 `fetch` / 页面导航读取 `PerformanceResourceTiming`，拆出首字节（`responseStart - requestStart`）、下载与总耗时（`responseEnd - startTime`），覆盖：

- 管理端 API：状态、游戏库/详情分页、存档列表/下载、快照、评价、统计、管理概览、用户/游戏分页、审计、事件流、存储用量等；
- 运行时平台：注入后的 index.html、`boot.js`（缓存冷/热）、`runtime.js`、`worker.js`、`sw.js`、gzip 压缩 JSON、1 MiB 二进制资源与路径模式 CSS 重写；
- 运行时 API：存档文件读写、资源列表/元数据探测、插件存储读写、运行偏好读写、心跳、诊断批量上报；
- 服务重启后的冷启动首请求、`If-None-Match` 304 条件请求，游戏库/详情/管理页面的真实导航 TTFB、页面完成耗时与页面内 API 子请求统计；
- 真实 SPA 点击：从游戏库点击侧边导航进入游戏管理/存储后端，从浏览器 `click` 事件计时到目标数据可见并完成两帧绘制，拆分点击到首个 API 返回、页面内 API 请求、路由懒加载 chunk 与长任务耗时（首次点击前清空浏览器缓存）。

```bash
go build -o rmo .
RMO_BIN=./rmo RMO_BROWSER=/path/to/chrome node tests/e2e/perf-browser.mjs
# 可选：RMO_PERF_SAMPLES=12（默认）、RMO_PERF_BUDGET_SCALE=1.5、RMO_PERF_JSON=1、RMO_PERF_PORT=18092
# 也可通过 pnpm run e2e:perf 运行（需先设置 RMO_BIN/RMO_BROWSER）
```

每个热路径用例先预热 2 次再采样（默认 12 轮），取中位数与 p95 并与内置预算比较，失败时退出码为 1；`RMO_PERF_JSON=1` 输出完整 JSON 供对比。所有请求使用 `cache: 'no-store'` 且禁用 Service Worker，避免浏览器缓存掩盖后端耗时；冷启动用例在重启服务进程后仅请求一次。示例基线（Linux / i5-12500 / Chromium 156 / 12 轮，仅作参考）：

```text
冷启动 boot.js（767 KB gzip）        首字节 4.80 ms   总耗时 6.20 ms
管理端 /api/v1/games/{id}（65 存档）  首字节 7.15 ms   总耗时 7.90 ms
管理端 /api/v1/admin/overview        首字节 0.70 ms   总耗时 1.20 ms
运行时 boot.js 热缓存                首字节 0.40 ms   总耗时 1.50 ms
运行时 Map001.json 热 gzip           首字节 0.65 ms   总耗时 1.55 ms
运行时 1 MiB 二进制资源              首字节 0.80 ms   总耗时 2.20 ms
ETag 304（boot.js）                  首字节 0.40 ms   总耗时 1.05 ms
真实 SPA 点击 游戏管理（首次/中位）  214 ms / 164 ms  （点击到数据可见，API 5 条最长 2.4 ms）
真实 SPA 点击 存储后端（首次/中位）  147 ms / 132 ms  （点击到数据可见，API 2 条最长 3.1 ms）
```

这组基线用于发现后端缓存、gzip、分页、存档/快照等平台组件的延迟回归；不同机器与磁盘应使用 `RMO_PERF_BUDGET_SCALE` 调整预算。SPA 点击耗时包含路由组件懒加载、首次渲染和页面内 API 往返，不等同于后端接口响应耗时（管理端接口本身在表中通常为 1–3 ms；点击链路还曾包含 180 ms 页面离场过渡与路由守卫强制 `/status` 请求，已在管理端改为离场即时卸载并仅在未就绪时拉取状态）。

### 真实游戏浏览器性能基准

`tests/e2e/perf-real-games.mjs`（`pnpm run e2e:perf:real`）使用 `test-games/` 缓存里的真实 MV/MZ 游戏启动独立服务与无头 Chromium，测量真实资源与真实引擎路径：

- 管理端 API：浏览器内 `fetch('/api/v1/games')` 热请求（先预热 2 次再采样）；
- 真实游戏冷启动到 `Scene_Title` 就绪：记录 `DOMContentLoaded`、资源数量、传输/解码字节数与标题就绪耗时；
- 真实静态资源读取：MV `img/system/Window.png`（明文）与 MZ `img/system/Window.png_`（加密）无缓存 `fetch` 往返；
- 真实引擎存档同步：通过引擎自己的 `StorageManager` 写入 64 KiB 存档并等待 `__RMO__` 进入 synced/pending=0；
- 场景加载（每个场景先在 `rAF` 内确认场景已 start 且子对象就绪，再等下一帧渲染）：
  - 标题 → 新游戏地图：真实调用标题命令 `commandNewGame()` 到起始地图 `Scene_Map` 就绪（包含标题淡出、地图 JSON 与图块/事件资源加载）；
  - 地图切换：通过 `$gamePlayer.reserveTransfer(id, 1, 1, 2, 2)` 切到不同的真实地图（`fadeType=2` 关闭淡入淡出以隔离地图加载），覆盖地图数据请求、场景重建、`Spriteset_Map` 与事件初始化；MZ 自动存档同步在测量窗口外等待完成；
  - `Scene_Menu` / `Scene_Save` / `Scene_Load`：先等待地图场景淡入结束（`isBusy() === false`），再计时 `SceneManager.push()` 到插件定制场景就绪，采样前预热 2 次。

支持 `RMO_PERF_SAMPLES`（默认 5）、`RMO_PERF_BUDGET_SCALE`、`RMO_PERF_JSON=1` 与 `RMO_PERF_REAL_PORT`（默认 18093）。CI 运行该基准时将样本设为 5、预算系数设为 1.5。示例（Linux / Chromium / `RMO_PERF_SAMPLES=3`，仅作参考）：

```text
浏览器 fetch /api/v1/games（热）                 中位 2.0 ms
GameDev: The Beginning 冷启动到标题               中位 1.45 s   传输 1.71 MB / 解码 7.67 MB
MV img/system/Window.png                           中位 170 ms
MV 真实引擎 64 KiB 存档 → 云端同步                 中位 294 ms
Hitori 冷启动到标题                                中位 1.16 s   传输 4.16 MB / 解码 22.79 MB
MZ img/system/Window.png_（加密）                  中位 446 ms
MZ 真实引擎 64 KiB 存档 → 云端同步                 中位 1.44 s
```

场景加载新增项示例（Linux / Chromium 159 / `RMO_PERF_SAMPLES=5`，仅作参考；场景耗时包含场景就绪后的首帧渲染，Hitori 为 1920×1080 且无头软件渲染下帧间隔较大）：

```text
MV 标题 → 新游戏地图（Controls #9）                中位 2.15 s
MV 地图切换（5 张不同地图，无淡入淡出）            中位 290 ms / p95 459 ms
MV Scene_Menu / Scene_Save / Scene_Load            中位 86 / 83 / 89 ms
Hitori 标题 → 新游戏地图（School Main #1）         中位 4.13 s
Hitori 地图切换（Class/Hallway/Hallway2）          中位 444 ms / p95 523 ms
Hitori Scene_Menu / Scene_Save / Scene_Load        中位 736 / 761 / 745 ms
```
