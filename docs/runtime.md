# 运行时、压缩包与触屏

## 自定义压缩包格式（.rmopk）

把游戏目录合并为单个 `.rmopk` 文件可显著减少文件数量，同时保留按文件随机读取能力（HTTP Range 可直接读取 store 条目）。默认策略按内容自适应：PNG/OGG/M4A/WebM 等已压缩媒体与 RPG Maker 加密资源直接存储；其他条目先采样试压，满足最小收益才做 zstd，完整压缩收益不足时回退存储，因此默认以“减少文件数”为主，不会为了压缩媒体或无收益数据消耗运行时 CPU。打包时按路径排序条目、对相同内容去重，并在文本量足够且估算有净收益时用游戏自身 JSON/JS 等样本训练每游戏 zstd 字典（随包存储在固定头部之后）；索引与字典元数据写在 64 字节固定头部，S3 首次读取无需 HEAD/尾部请求。完整格式规范、校验规则、转换与性能对比见 [`docs/PACK_FORMAT.md`](PACK_FORMAT.md)。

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
- 扫描页支持识别 `.rmopk` 与 `.tar` / `.zip` / `.7z` 文件并原地登记；包内会跳过 `save/`、`cheat-settings/`、隐藏文件与 `node_modules`，自动剥离压缩包的单层/两层包装目录，并在写入前验证确实存在 `index.html` 与核心脚本。直接读取 `.tar` 时以 1MiB 窗口按需扫描 header 并用 Seek 跳过数据；`.zip` 与 `.7z` 解析索引后按条目解压读取（S3 使用窗口化 Range 读取），包装目录前缀写入 `web_prefix`；`.tar.gz`/`.tar.zst` 仍需转换为 `.rmopk`。
- 本地 `.rmopk`、`.tar`、`.zip` 或 `.7z` 可像普通游戏一样切换到 S3：上传为单个对象后 `root_path` 为 `s3://<bucket>/<key>.rmopk`（或 `.tar` / `.zip` / `.7z`），运行期首次读取索引后按条目 Range 拉取，小文件进入现有 S3 内容缓存；S3 单对象 `.rmopk` 上的小文件读取还会按 256 KiB 对齐块预读并缓存相邻可缓存条目（块内无邻近小文件时保持精确 Range），减少冷启动 Range 请求数。S3 扫描也会发现 `.rmopk` / `.tar` / `.zip` / `.7z` 对象。
- 运行期读取继续经过统一 `gameFS`，静态资源、启动页注入、图标、作弊 UI 探测、运行时虚拟文件系统列目录与存档元数据识别都无需修改游戏包；存档/快照仍保存在数据库中。

## 工作原理

### 游戏运行与 NW.js 兼容层

RPG Maker MV/MZ 的桌面版依赖 NW.js。实测本地样本中，不少插件在加载阶段就调用 `require('nw.gui')`、`require('fs')`。运行时（`web/runtime`）在游戏脚本之前注入，提供：

- `nw` / `nw.gui`、`process`（含 `stdout`/`stderr`、`version`/`cwd`/`chdir`/`hrtime`/`memoryUsage`/`emitWarning`）、`Buffer`、`require` 白名单（`fs`、`fs/promises`、`path`、`buffer`、`os`、`util`、`util/types`、`events`、`crypto`、`zlib`、`stream`、`url`、`querystring`、`http`、`https`、`net`、`tls`、`dns`、`assert`/`assert/strict`、`constants`、`string_decoder`、`readline`、`tty`、`diagnostics_channel`、`perf_hooks`、`timers`/`timers/promises`、`async_hooks`、`v8`、`vm`、`cluster`、`worker_threads`、`stream/web`、`stream/consumers`、`dns/promises`、`module`、`punycode` 等；`_process` 作为 `process` 的别名提供），以及游戏目录内本地 JS/JSON/ESM 模块的同步 `require` 加载（支持相对路径、`package.json` 的 `main`/`exports`、`node_modules` 向上查找与 Windows 盘符路径；ESM 支持默认/命名/命名空间导入、`export * from`、`export * as ns from`、`export { ... } from`、动态 `import()` 与 `import.meta.url`/`dirname`/`filename`/`resolve`，模块引用改写会跳过字符串与注释避免误改）。
- **虚拟文件系统**：`<webroot>/save/**` 的读写进入内存并同步到服务端（支持嵌套子目录与 Unicode 文件名；存档总大小较大时启动包只下发元数据，首次读取时按需拉取；运行时会等待恢复与存档同步就绪后，在空闲时用异步请求预取最近的可读存档（最多 20 个/16 MB）并写入虚拟文件系统，避免进入读档界面时卡在同步 XHR；同一同步回合内的连续存档目录变更（如 MZ 保存时的备份重命名/删除序列）会合并为一次日志刷新，不会把临时备份写入日志或同步队列）；游戏目录其他位置只读（按需同步读取原始资源并缓存命中/缺失结果，`readdir`/`stat` 可通过运行时目录接口列出真实资源目录，常用目录列表会在启动后异步预取）；`<webroot>/cheat-settings/**` 会镜像到该游戏子域的 `localStorage`，刷新页面后仍保留（作弊插件等工具自己的设置）；其余写入只存在于当前会话的临时内存，绝不写回磁盘。
- 引擎因此继续使用自身的存档格式与读写逻辑（MV 的 `.rpgsave`、MZ 的 `.rmmzsave` 及 `_` 备份等），服务端只保存原始字节，不解析、不改写存档内容。
- 原始游戏目录中的 `save/` 不会被静态服务或虚拟文件系统读取，避免与桌面版本地存档混淆。
- 兼容层实现了 `fs` 的 fd 读写（`readSync`/`writeSync`/`fstatSync`/`ftruncateSync`）与常用 `constants`（`O_*`/`S_IF*`/`F_OK` 等）、`fs.promises.open` FileHandle 与流、读写流、`watch`/`watchFile`/`fs.promises.watch`、`cpSync`、`opendirSync`、`mkdtempSync`、递归 `readdir`、`symlink`/`readlink`/`chmod`、`stat` 的 `bigint` 选项、稳定的虚拟 `mtime`/`utimesSync`；`crypto` 的 `createHash`（md5/sha1/sha256/sha384/sha512/sha3-224/256/384/512）、`createHmac`、`createCipheriv`/`createDecipheriv`（AES CBC/ECB/CTR/CFB/CFB8/OFB/GCM）、`pbkdf2`、`scrypt`、`randomBytes`、`randomFill`、`hash`；`zlib` 的 deflate/inflate/gzip/gunzip/unzip（同步、回调与流，deflate 使用 LZ77 + fixed Huffman 压缩）；`stream`/`stream/web`/`stream/consumers`、`http`/`https`/`http2`（基于 fetch 的最简 HTTP/2 客户端 `connect`/`request` 接口，无真正服务端与多路复用）、`net`/`tls`/`dns`（含 `dns/promises`）、`inspector` 空实现 Session；`util` 的 `format`/`formatWithOptions`/`inspect`（含 `inspect.custom`）/`isDeepStrictEqual`/`promisify`/`callbackify`/`types` 与旧式类型判断、`assert` 常用断言与 `AssertionError`、`string_decoder`、`readline`、`tty`、`diagnostics_channel`、`perf_hooks`、`timers`/`timers/promises`（带 `ref`/`unref` 句柄与 `AbortSignal`）、`async_hooks` 的 `AsyncLocalStorage`/`AsyncResource`、`v8` 的 `serialize`/`deserialize`（使用与 Node 兼容的 V8 value-serializer 二进制格式版本 15，支持基础类型、Map/Set/Date/RegExp/TypedArray/ArrayBuffer/Buffer/DataView/BigInt、稀疏数组与附加属性、标准 Error 以及循环/共享引用，可与真实 Node 进程互相读写）与堆信息、`vm` 的 `Script`/`createContext`/`runInContext`/`runInNewContext`/`runInThisContext`/`compileFunction`（支持 filename 与 `parsingContext`；仍为轻量沙箱实现，无超时中断）、`cluster` 主进程标识与事件方法（`fork` 明确报错）、`worker_threads` 主线程标识与 `Worker`：脚本只使用纯计算/纯模块或虚拟 `fs`（`worker_threads`、`buffer`、`path`、`crypto`、`zlib`、`stream`、`events`、`url`、`querystring`、`timers`、`os`、`fs`/`fs/promises`、`util`/`util/types`、`assert`、`string_decoder`、`constants` 等）时会在浏览器中启动独立 Web Worker（`/_rmo/worker.js`）真正并行执行，自动打包本地相对依赖（CommonJS 与 ESM `import`/`export`/`import.meta`、字面量动态 `import()`）并支持 `workerData`、`parentPort` 双向消息、`online`/`message`/`error`/`exit` 事件与 `terminate`；并行 Worker 拥有独立的虚拟文件系统副本（静态资源、目录列表与元数据通过同源同步 XHR 读取，存档按需读取，存档写入/删除回传给主线程的虚拟文件系统与同步引擎；副本不会实时感知 Worker 执行期间主线程的后续写入，`save/` 之外的写入仅保留在 Worker 会话内，Worker 内无 `localStorage` 且 `fs.watch` 只观察 Worker 本地变更）；脚本依赖 `nw`/DOM、嵌套 Worker、非字面量动态 `import()`/`require()` 或不支持的 Node 模块时自动回退到主线程内协作式模拟，并通过运行诊断提示回退原因、`buffer` 的 `Blob`/`File`/`atob`/`btoa`、`module.createRequire`/`isBuiltin`；`nw.Menu` 弹出菜单、`nw.Tray`（浏览器内悬浮托盘按钮 + 菜单）、`nw.Screen` 屏幕信息、`nw.Window.getAll` 与 `loaded`/`document-start`/`document-end` 事件、`nw.App` 事件方法、`nw.Shortcut` 全局快捷键与子窗口基础行为。启动后还会根据目录列表异步预取 `data/*.json`（跳过按需预取的 `Map*.json`）、`js/*.js`、`js/plugins/*.js`、`img/system/*` 等常用资源（最多 80 个 / 12 MB，并发 4），同时写入虚拟文件系统资源缓存与浏览器 HTTP 缓存，使同步 `fs` 读取直接命中内存缓存。`window.__RMO__.version` 与 `window.__RMO__.metrics()` 可用于调试运行版本、启动/页面加载耗时、FPS、同步状态、待上传文件、诊断队列、堆内存与虚拟文件系统内存统计；运行时的资源缓存采用有界 LRU（默认最多 1024 项/32 MB），目录缓存与缺失资源集合也有上限，避免长时间游玩时无限增长。
- 运行诊断按批上报（`POST /_rmo/api/events` 同时兼容单条与 `{events:[...]}` 批量格式），自动捕获 `console.error` / `console.warn`（跳过 `[RMO]` 内部日志）、未捕获异常和 Promise rejection，并在页面离开时用 `sendBeacon` 补发。

### 内置作弊 UI（Cheat UI，已打包进 rmo.exe）

[RPG-Maker-MV-MZ-Cheat-UI-Plugin-Plus](https://github.com/233lol/RPG-Maker-MV-MZ-Cheat-UI-Plugin-Plus) 以 Git 子模块 `third_party/cheat-ui` 的形式集成，构建产物通过 `go:embed` 直接打进 `rmo.exe`。启动后**无需任何参数**，所有已登记游戏在浏览器中按 <kbd>Ctrl</kbd>+<kbd>C</kbd> 即可呼出/关闭作弊窗口（<kbd>Ctrl</kbd>+<kbd>P</kbd> 功能查找等快捷键同样可用）；游戏内还会在设置齿轮旁显示独立的 **作弊** 悬浮按钮，触屏平板可直接点击打开。作弊 UI 按需加载：首次按 <kbd>Ctrl</kbd>+<kbd>C</kbd>、点击作弊按钮或打开设置面板时才加载并挂载 Vue 应用，不占用游戏首屏启动时间。

- **零配置、零修改**：RMO 直接从二进制内的嵌入文件系统响应 `/cheat/*`，由 `runtime.js` 按启动数据中的作弊开关按需加载入口，不写入游戏目录，也不修改 `main.js` 或任何原文件。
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
  - 一键回滚：快照内文件恢复为当时内容（生成新的版本号，来源记为“快照回滚”，旧版本仍留在历史中），快照之后新增的存档会被删除（同样保留历史版本）；也可在快照的“文件”弹窗中单独下载或只恢复某一个存档文件，不影响其他存档；
  - 下载快照 zip 保存到本地；也可以点击“导入快照”上传之前下载的快照 zip（或同格式的自制 zip），服务端会校验压缩包条目路径、大小与配额后创建为一个新的手动快照，不会修改当前云端存档，名称/备注可填写或使用默认的“导入快照 时间”。
  - 删除不再需要的快照。每个游戏默认最多保留 `20` 个快照，由 `-snapshot-limit` 控制。
  - 快照按账号和游戏隔离；与历史版本不同，快照不会因为文件被多次保存而被自动清理。
- **自动快照与历史保留**：服务启动后及后台维护周期（每 30 分钟）会检查自动快照任务。默认每 24 小时（`-auto-snapshot-hours`）为每个有有效存档的用户/游戏检查一次，只有当前存档内容与最近一次自动快照不同才创建名为“自动快照 时间”的快照；自动快照超过 `-auto-snapshot-keep` 个时清理最旧的自动快照。设置 `-auto-snapshot-max-mb` 后还会限制每个用户/游戏自动快照的总逻辑大小，超出时优先清理最旧的未锁定自动快照，手动快照、已锁定快照与最近一次自动快照不会被容量淘汰。手动创建快照达到 `-snapshot-limit` 上限时会优先淘汰最旧的自动快照，自动快照在名额被手动快照占满时跳过。历史版本按 `-history-keep` 保留；设置 `-history-file-max-mb` 后单个存档文件的历史版本总大小超出上限时会删除最旧版本（始终保留最新版本）；设置 `-history-max-age-days` 后，后台维护任务还会删除超期的历史版本。管理员可在游戏详情的兼容性/运行配置中为单个游戏设置手动快照上限（`snapshot_limit`，0 使用服务器默认值）；替换主存储内容前的内容备份适用于本地/SMB/S3 与远程节点主存储。上述容量上限在写入时生效，并由后台维护任务对已有数据补做裁剪。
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
- **游戏元信息与自动获取**：游戏详情“编辑游戏信息”支持维护简介、标签、制作厂商、发行商、发行日期与来源链接。填写 `bgm.tv` / `bangumi.tv` 作品页链接（或 `api.bgm.tv/v0/subjects/{id}`）、DLsite 作品页链接（`product_id/RJ...`，也可直接填作品编号）、Steam（`steam:123456` 或商店链接）、VNDB（`v12345` 或链接）、Getchu（`getchu:123456` 或链接）或 FANZA（`fanza:d_123456` 或链接）后点击“自动获取”，服务端会请求对应站点并回填名称、简介、标签、制作厂商、发行商与发行日期；可在保存前继续修改。DLsite 作品会并行请求 `zh_CN` / `ja_JP` / `en_US` / `zh_TW` / `ko_KR` 页面：标签写入 `game_tags`（同一标签保存各语言名称，以 `localized_tags` 返回并随界面语言显示，跨语言点击筛选互通），完整多语言页面快照写入 `game_source_pages`，保存后在游戏详情出现“DLsite 页面”标签页，按当前界面语言展示标题、简介、标签、全部作品信息行与图片。管理员可在“存储后端”页面通过 `GET/PUT /api/v1/admin/dlsite-settings` 配置 DLsite 图片加载方式：`remote` 直接加载 DLsite 原始图片地址（CSP 放行 DLsite 图片域名），`primary` 在保存页面后异步下载图片到主存储后端 `_rmo_dlsite_images/<game_id>/<sha256>.<ext>`（本地/SMB/S3 均可），并通过同源 `/api/v1/games/{id}/dlsite/image` 从主存储读取并在首次访问时惰性补缓存。外部请求可通过 `-metadata-proxy` / `RMO_METADATA_PROXY`（如 `http://127.0.0.1:7890`）走代理，未配置时遵循环境变量代理或直连。接口为 `POST /api/v1/admin/metadata/fetch`（仅管理员），游戏详情也提供 `GET /api/v1/games/{id}/dlsite`。游戏列表、详情页、搜索与命令面板均会展示和检索制作厂商/发行商信息与多语言标签。
- **管理端国际化与主题**：`web/admin/src/i18n.ts` 提供以中文文案为 key 的轻量 i18n（支持 `zh` / `en` / `ja` / `zh-TW` / `ko`，与运行时语言一致；缺失翻译时自动回退中文），`theme.ts` 管理深色/浅色主题；顶部栏可一键切换语言与主题，偏好保存在 `localStorage`（`rmo_locale` / `rmo_theme`），`index.html` 内联脚本避免主题闪烁。API 错误响应统一为 `{error, code}`，并按 `Accept-Language` 返回中文或英文文案；运行时状态条、冲突弹窗与触屏虚拟手柄使用 `web/runtime/src/i18n.ts` 的消息字典（以英文文案为 key，内置 `en` / `zh` / `ja` / `zh-TW` / `ko` 目录与 `{name}` 占位符插值，跟随浏览器语言选择：`zh-Hant` / `zh-TW` / `zh-HK` / `zh-MO` 使用繁体中文，`ja-*` 使用日文；新增语言只需添加目录或调用 `registerMessageCatalog`，`web/runtime/tests/i18n.test.ts` 校验各语言 key 与占位符一致）。
- **插件存储同步**：运行时 `storage_sync.ts` 把所有非 `__rmo_*` 的 `localStorage` 键以 `ls:<key>`、把非 RMO 的 IndexedDB 数据库（如 localforage）记录以 `idb:<db>/<store>/<key>` 与 `idbmeta:` 模式定义同步到服务端 `game_storage` 表；启动快照 `window.__RMO_BOOT__.storage` 会先同步恢复 localStorage，再异步恢复 IndexedDB。每键独立版本，冲突时逐个询问用户选择本地覆盖或云端版本；默认限制为最多 500 条 / 总计 4 MB / 单条 256 KB（可用 `-storage-max-entries` / `-storage-max-total-kb` / `-storage-max-value-kb` 调整），运行设置面板显示当前占用与上限，支持 Map/Set/RegExp/Date/TypedArray/BigInt/Blob/File 等值（通过异步编码）。服务端为每个用户+游戏保留最近 500 条插件存储历史（更新/删除时记录旧值）；游戏详情“插件存储”区域提供导出 JSON、从导出文件导入及恢复任意历史版本，对应接口为 `GET/POST /api/v1/games/{id}/storage/{export,import,history,history/{id}/restore}`。
- **管理员用户存档管理**：`/api/v1/admin/users/{id}/games` 返回目标用户各游戏存档统计，`/api/v1/admin/users/{id}/games/{gid}/saves/...` 与 `/snapshots/...` 支持列表、下载、删除、历史版本与恢复、快照下载/回滚/删除；前端“用户管理 → 存档”进入目标用户存档页，所有写操作记入审计日志。
- **登录失败限流**：同一来源 IP 或同一账号（不区分 IP）在锁定窗口内连续输错密码或两步验证码达到阈值（默认 10 次）都会被临时锁定（默认 5 分钟），返回 HTTP 429。账号维度可阻止攻击者更换 IP 对单个账号持续爆破；成功登录会清除对应 IP 与账号的计数。可通过 `-login-max-fails 0` 关闭限流。服务位于反向代理后时请用 `-trusted-proxies` 配置代理地址或网段，限流与审计会使用 `X-Forwarded-For` 中最右侧的可信链路外客户端 IP；未配置可信代理时始终使用直连地址，客户端无法伪造请求头绕过限流。开放注册时可设置 `-register-max-per-hour` 按客户端 IP 限制注册频率，并可用 `-register-invite-code` 要求注册时填写邀请码。
- **游戏评分与评价**：`game_reviews` 表按 `(game_id, user_id)` 保存每位玩家对每个游戏的一条评价（1-5 星，可选最多 500 字评论）。`POST /api/v1/games/{id}/review` 提交或更新、`DELETE` 删除自己的评价，`GET /api/v1/games/{id}/reviews` 列出评价与平均分；`GET /api/v1/games/{id}` 与游戏列表也会返回 `rating_avg` / `rating_count` / `my_review`。管理员可用 `DELETE /api/v1/games/{id}/reviews/{userId}` 删除任意玩家评价并记入审计日志。详情页可评分、改评、删评；游戏库卡片展示评分并支持按评分排序。
- **站点公告**：`announcements` 表保存标题、内容、级别（`info` / `success` / `warning` / `error`）与启用状态。登录用户通过 `GET /api/v1/announcements` 获取最多 5 条启用公告，管理器顶部横幅可逐条关闭（`localStorage` 记录 `rmo_dismissed_announcements` 的 `id -> updated_at`，公告更新后会重新展示）；管理员在“公告管理”页通过 `GET/POST /api/v1/admin/announcements` 与 `PATCH/DELETE /api/v1/admin/announcements/{id}` 维护，写操作记入审计日志。
- **管理概览仪表盘**：`GET /api/v1/admin/overview` 汇总用户/管理员/禁用数、游戏数与启用数、有效云端存档数与字节数、历史版本/快照/插件存储的逻辑字节数、评价与平均分、生效公告、活跃管理会话/运行会话、去重内容块数量与体积、全站游玩时长、错误诊断数、数据库文件占用、启动包/摘要缓存统计、游戏游玩排行（前 5）、最近 8 条审计记录与备份健康状态；“管理概览”页展示存储容量构成（有效存档/历史版本/快照/插件存储/去重内容块）、备份时间与加密/异地/过期告警，并提供快捷入口与下载数据库备份。后台维护任务对已有自动快照和历史版本按容量上限批量裁剪（每用户一个事务）。
- **标签筛选与排序**：游戏库工具栏汇总各游戏标签，游戏卡片与详情页上的标签也可点击，支持同时选择多个标签筛选（需同时包含所选标签，可与搜索/收藏/玩过组合），并支持按评分最高、游玩时长、存档最多、名称等排序；多语言标签按当前界面语言显示并互通。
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
| 方向键 | ↑↓←→ | 移动、菜单光标；按钮模式下单指按住后可滑动切换方向，摇杆模式支持斜向移动 |
| A 确认 | Z (90) | 确定、交互、对话 |
| B 取消 | X (88) | 取消、返回、打开菜单 |
| 菜单 | Esc (27) | 地图菜单 / 取消 |
| 加速 | Shift (16) | 点按锁定加速（默认），再点取消；也可在设置中改回按住；游戏开启“始终奔跑”时不会反而松开加速 |

- 触屏设备默认显示；触控笔记本（鼠标为主）默认隐藏，可点击底部“手柄”按钮随时开启；显示/隐藏的选择按游戏保存在 localStorage。窄屏手机（≤640px）会把显示/隐藏按钮移到左上角，避免盖住右下角动作键。
- 多指同时按住（例如方向 + 确认）通过 Pointer Events 独立跟踪，每个手指单独释放；窗口失焦、切到后台、进入布局编辑、切换布局、旋转屏幕或调整窗口大小时自动松开所有按键并清除加速锁定，避免“卡键”。浮动摇杆按下位置作为起始中心并限制偏移，按下时不会跳到某个方向；松开后摇杆与方向键复位。
- 虚拟手柄覆盖层会阻止触摸事件继续传给游戏自身的 TouchInput，避免点按虚拟按键时同时触发游戏的点触寻路或触摸 UI；全屏触控按钮在粗指针设备上保持至少 44px 的可点区域（含小号缩放和手机紧凑布局）。方向键滑动切换、摇杆换向和锁定键会同步更新 `aria-pressed` 状态，并可按触屏震动设置提供轻震动反馈。
- 同步状态条在虚拟手柄显示时自动移到右上角，不与按键重叠；竖屏时顶部提示“横屏游玩体验更佳”。
- 原生手柄（Xbox/PlayStation 等）由运行时统一轮询并按“原生手柄映射/触屏键位”转换为合成按键事件；为避免 RPG Maker MV/MZ 自带的 `Input._pollGamepads()` 同时触发原生 `cancel`/`menu` 与合成 `Escape` 导致 Xbox B 键等偶发连击，游戏脚本看到的 `navigator.getGamepads()` 已由运行时屏蔽，仅运行时桥接保留真实读取；关闭“原生手柄”选项后不会再由引擎原生手柄逻辑绕过设置。
- 运行设置（齿轮）支持调整触屏手柄大小（小/中/大）、透明度（低/中/高）、布局、加速键模式（点按切换/按住不放）、方向键滑动斜向（可选）、摇杆起点（跟随按下位置/固定中心）、摇杆死区与灵敏度、按键映射、单键大小覆盖（特小/小/中/大/特大）、自定义额外按键（键码:标签，最多 16 个；追加 `:toggle` 可点按锁定/再点取消）、原生手柄独立键位（A/B/X/Start/方向/肩键/扳机/返回键/摇杆按下，左右摇杆均可移动）、摇杆死区/震动、显示 F5/F8 调试键、隐藏同步状态条、隐藏设置按钮（沉浸模式；右上角连点三次可重新打开设置）、立即同步、拖动触屏方向键/动作键区域调整位置、锁定横屏、全屏切换、返回管理器和恢复默认设置；还可把当前保存的键位/布局/显示设置导出为 JSON 文本并粘贴导入（方便跨游戏或跨设备分享，仅覆盖配置中出现的字段）；保存时勾选“同时设为所有游戏默认”可写入该账号的全局默认配置，之后没有单独配置的游戏会自动继承，也可在面板中“载入全局默认”覆盖当前游戏。面板内会实时显示存档同步、插件存储（含条目数与容量占用/上限）、超限提示和已连接手柄/电量状态；窄屏手机使用单列按键映射，粗指针设备下所有设置行、下拉框、输入框与按钮保持至少 44px 可点高度并使用动态视口高度适配软键盘/地址栏，重新打开面板会回到上次查看的标签页；设置按账号与游戏云端同步，离线修改会在联网/切回前台时重试上传。游戏页右侧提供独立的**全屏悬浮按钮**（位于设置齿轮上方；显示虚拟手柄时移到右上角），点击可随时进出全屏并记住当前游戏的全屏设置；默认进入游戏后自动全屏（若浏览器要求用户手势，会在首次点击/按键时补触发），按 <kbd>Esc</kbd> 或设置面板中的“进入游戏自动全屏”开关会同步更新该游戏的偏好，安装版 PWA 已处于全屏显示模式时自动隐藏该按钮。全屏在不支持标准 API 的浏览器上会回退到 `webkitRequestFullscreen` 或显示不支持提示。
- 检测到其他设备或标签页更新存档时会刷新引擎的 `DataManager.loadGlobalInfo()`（若存在）、派发 `rmo:remote-files-changed` 事件并显示提示；音频被浏览器自动播放策略挂起时会提示点击画面启用声音，首次交互会恢复挂起的 AudioContext 并重试被阻止的 HTMLAudio/HTMLMediaElement 播放。解锁监听在捕获阶段覆盖鼠标/键盘与触屏真正的用户激活事件（`pointerdown` 鼠标、`pointerup`、`touchend` 等），并在每次后续交互时持续重试、播放一次静音缓冲以激活音频输出，避免 Android Chrome 上触屏先触发 `touchstart`/`pointerdown` 或点击运行时悬浮按钮时被引擎/宿主拦截事件而导致无声。另外，RPG Maker MV 在移动端默认选择 `.m4a`/`.rpgmvm` 音频，而大量 PC 版 MV 游戏只包含 `.ogg`/`.rpgmvo` 文件；运行时会在这类 Android 设备上将 `AudioManager.audioFileExt()` 返回的 `.m4a` 回退为 `.ogg`（不改动 MZ 或插件已自定义的格式），保证 Android Chrome 与桌面一致地加载音频。
- 插件写入 `localStorage` 或 IndexedDB 时会被运行时监听并立即触发同步，不再只依赖定时全量扫描；同一游戏的其他标签页会通过 `BroadcastChannel` 收到插件存储变更通知并立即同步。运行时重置会按账号与游戏同步到其他标签页。若游戏运行期间浏览器存储被整体清空，运行时会恢复云端插件数据而不是把清空误判为删除；插件存储超限、同步失败等情况会在游戏内显示提示并写入运行诊断。
- 按键通过合成 DOM 键盘事件驱动引擎原生 `Input`，因此与键盘、手柄映射插件使用的输入链路一致。`tests/e2e/tablet.mjs` 会在真实 MV/MZ 游戏里用 CDP 真实触摸事件验证真实触摸从标题进入新游戏、地图菜单打开/取消返回、按住、滑动换向、加速锁定/取消、按住模式、多指按住、摇杆固定/浮点起点与死区、自定义键切换、实际角色移动与加速状态，以及手机竖屏/横屏布局（含 360×640 小屏）和 44px 触控目标。

> 平板通过局域网访问时，`*.localhost` 只在平板本机解析，必须使用真实域名 + 泛域名解析（见“生产部署”），或在平板配置 hosts 指向服务器。管理器 `RMO_PUBLIC_URL` 也应为平板可访问的地址。若使用 `-game-routing=path`，直接通过该地址下的 `/play/<key>/` 访问即可，无需泛域名。

## 存档冲突三方合并

运行时在存档同步冲突时会基于最近同步的基线版本做三方合并：支持多段非重叠的文本行修改（含 CRLF 与边界插入）以及 JSON 存档的字段级合并；自动合并成功后直接上传并提示，存在重叠修改或二进制存档时弹出冲突对话框，提供“尝试三方合并”“对比差异”“下载云端/本地副本”“用本地覆盖云端”“放弃本地修改并重载”等操作。

## 游戏资源浏览器缓存

静态游戏资源（相对与根路径的 XHR、fetch、图片、音频、字体、样式与 HTML/CSS 内引用）会在 URL 上附带 `rmo_v` 版本参数；后端仅在参数匹配当前游戏更新时间（或带客户端缓存代次后缀）时返回一年期 `private, immutable` 缓存，其余仍为短期缓存。游戏内容更新后所有 URL 版本自动变化，无需 Service Worker 拦截每个请求。HTML 与 CSS 响应会在服务端补写版本参数，运行时再包装动态 URL；旧版 `/_rmo/sw.js` 与 `rmo-game-assets:` Cache Storage 会在启动时清理旧缓存。切图调用 `reserveTransfer` 后，淡出期间会预取目标 `data/MapXXX.json` 并预热其图块、远景与 BGM；标题画面稳定进入空闲后会预取起始地图（`startMapId`）的同类依赖，`ImageManager.clear()` 通过有界 LRU 保留近期图块/角色位图（8 GB+ 内存设备提高上限），避免 MZ 每次切图重新解密解码。`window.__RMO__.clearAssetCache()` 会清理旧的缓存存储并推进本地缓存代次，使后续请求使用新的 URL 版本。
