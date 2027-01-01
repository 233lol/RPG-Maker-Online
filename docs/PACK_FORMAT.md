# RMO 自定义游戏压缩包格式（`.rmopk`）

本文档说明自定义 `.rmopk` 包格式的二进制布局、打包规则、转换方式、网页管理端操作、S3 单对象存储方式以及不同方案的性能对比。

目标只有一个：**把成百上千个游戏文件合并为单个文件**，同时保持运行期按文件随机读取（包括 HTTP Range），不要求把整个包解压到磁盘或内存。PNG、OGG、M4A 等媒体本身已压缩，因此默认不会对它们做压缩。

相关实现文件：

| 文件 | 作用 |
| --- | --- |
| `internal/packfmt/packfmt.go` | 包格式常量、头部/尾部/索引编解码、`packWriter`、分块 zstd 条目编解码（含预压缩与单次写入快路径） |
| `game_pack.go` | `packSource`（本地/S3 Range）、`packGameFS`、索引与解码缓存 |
| `pack_dict.go` | 按游戏文本采样并训练每游戏 zstd 字典 |
| `game_tar.go` / `game_tar_scan.go` | 直接读取 `.tar`：轻量 header 扫描器 + 本地 16KiB / 远端自适应窗口、`Seek` 跳过数据、复用 `packGameFS` 读取 |
| `game_archive.go` | 直接读取 `.zip` / `.7z`：解析中央目录/7z 头建立索引，本地文件或 S3 范围读取后按条目流式解压 |
| `pack_build.go` | 目录/zip/7z/tar/tar.gz/tar.zst/tar.bz2 转 `.rmopk`，跳过规则与包装目录剥离 |
| `pack_convert.go` | 管理端“转换为压缩包”后台任务 |
| `pack_cli.go` / `pack_verify.go` | `rmo pack` 离线命令与 `verify` 完整性校验 |
| `game_pack_test.go` / `game_pack_bench_test.go` | 正确性测试与本地性能基准 |
| `game_pack_real_bench_test.go` | 约 560 MiB / 3,054 文件的磁盘目录真实规模基准（顺序/随机、热缓存/冷磁盘） |
| `game_pack_real_cache_bench_test.go` | 缓存真实 MV/MZ 游戏的打包（Core / CLIIncrementalVerify）与资源读取（本地目录 vs pack）基准 |
| `s3_pack_bench_test.go` | 真实 S3（Garage / SeaweedFS）目录 vs 单对象包延迟/请求数基准 |
| `s3_io_bench_test.go` | 真实 S3 上传/下载 I/O 吞吐基准（含 32MiB 大文件） |
| `s3_real_bench_test.go` | 真实游戏规模（约 560 MiB / 3,054 文件）S3 上传与读取对比：目录 vs `.tar` vs `.rmopk`（Silo 实测见 4.4） |

---

## 1. 二进制布局

所有整数均为小端序（little-endian）。路径为 `/` 分隔的 UTF-8 相对路径，禁止绝对路径、`..`、反斜杠和 NUL。

```
偏移 0 .. 64                固定头部（魔数、版本、索引与字典元数据）
偏移 64 .. 64+dictSize      可选的每游戏 zstd 字典（dictSize 可为 0）
64+dictSize .. indexOffset  条目数据区（每个条目 store 或 zstd 压缩）
indexOffset .. footer       索引区（可选用 zstd 压缩）
最后 48 字节                尾部（footer，冗余索引元数据/工具校验）
```

### 1.1 固定头部（64 字节）

| 偏移 | 类型 | 字段 | 说明 |
| --- | --- | --- | --- |
| 0 | `[8]byte` | magic | 固定 `"RMOPACK1"` |
| 8 | `uint32` | version | 当前为 `1` |
| 12 | `uint32` | flags | bit0：索引区使用 zstd 压缩 |
| 16 | `uint64` | indexOffset | 索引区起始偏移 |
| 24 | `uint64` | indexSize | 索引区实际存储字节数 |
| 32 | `uint64` | indexRawSize | 解压后的索引字节数 |
| 40 | `uint32` | indexCRC32 | 索引区存储字节的 IEEE CRC32 |
| 44 | `uint32` | dictSize | 紧随头部之后的字典字节数（0 表示无字典，上限 256 KiB） |
| 48 | `uint32` | dictCRC32 | 字典字节的 IEEE CRC32（无字典时为 0） |
| 52 | `[12]byte` | reserved | 必须为 0 |

读取时先读取固定 64 字节头部（S3 上为第一次 Range GET），校验魔数、版本、保留位、索引边界和 `dataStart = 64 + dictSize`；若 `dictSize > 0`，再读取字典并校验 CRC。随后直接按 `indexOffset/indexSize` 以 1 MiB 分块读取索引，无需 HEAD 对象大小，也无需读取尾部/footer。尾部仍保留 48 字节冗余元数据（`"RMOPKEND"` + 版本/flags/index 信息）供工具或校验使用，但运行期索引加载不依赖它。

### 1.2 索引区

索引未压缩时的布局：

```
uint32 count
重复 count 次：
    uint16 nameLen
    [nameLen]byte name
    uint8  method        // 0 = store，1 = zstd（分块格式）
    uint8  flags         // bit0 = 1 表示 zstd 条目后有 chunkSize 与分块大小表；store 为 0
    uint64 offset        // 数据区中的起始偏移（从文件头开始计）
    uint64 compSize      // 数据区中实际占用字节数
    uint64 size          // 解压后字节数
    uint32 crc32         // 解压后内容的 IEEE CRC32
    int64  modTime       // Unix 秒
    // 仅 zstd 条目（flags bit0=1）继续读取：
    uint32 chunkSize     // 原始分块大小
    [ceil(size/chunkSize)]uint32 chunkCompSize // 每块压缩后字节数，总和等于 compSize
```

`store` 条目在固定字段后直接结束，不携带任何 chunk 字段；`chunkCount` 不落盘，读取时由 `ceil(size/chunkSize)` 推导并校验。

约束与校验：

- `count <= 1000000`，索引解压后不超过 256 MiB；解析前先按索引长度校验声明条目数（每条至少 41 字节）再分配内存，避免小体积畸形索引触发大分配。
- **分块/流式解析**：索引区通过 `packChunkReader` 按固定 1 MiB 分块 Range 读取（本地包为 `SectionReader`，S3 为多次 1 MiB Range GET），经 64 KiB 缓冲流式解压（如启用）并逐条解析；全过程中不保存完整的压缩索引字节或解压索引字节，只保留解析后的条目表（路径字符串 + 定长条目结构）。CRC32 在流式读取存储字节时同步计算，解析结束后校验长度和 CRC。查表与列目录直接对有序条目做二分查找，不再维护额外的 `map`/名称数组副本。
- 路径读取后再次按安全规则校验；重复路径、越界偏移（必须满足 `dataStart <= offset` 且 `offset + compSize <= indexOffset`）、未知 method/flags、`store` 条目 `compSize != size` 或 flags 非 0 均视为损坏；`zstd` 条目要求 flags bit0=1、`chunkSize > 0`、按 `ceil(size/chunkSize)` 推导的块数读取完整分块表、每块压缩大小非零且总和等于 `compSize`。分块表随索引一起加载，读取条目时无需额外前缀读取；格式不保留旧版单帧整条 zstd 兼容路径。
- 解析完成后按路径排序并建立查表；`List` 通过对有序路径做前缀二分查找得到直接子目录和文件，不额外存储目录树。
- 每个条目的内容 CRC32 用于生成 ETag（`W/"p-<crc>-<size>"`）；热读路径不会每个请求重新校验全文 CRC。

### 1.3 条目数据

- `store`（0）：直接存放原始字节，`compSize == size`。本地包直接 `ReadAt`/`io.SectionReader`，HTTP Range 直接按偏移读取，零解压、零额外内存。
- `zstd`（1）：统一使用分块 zstd 格式，`compSize` 是各分块压缩帧字节数之和；分块元数据（`chunkSize`、每块压缩大小）保存在索引条目中，数据区只连续存放 `chunkCount` 个独立 zstd 帧。每帧最多 `chunkSize` 字节原始内容，可带每游戏字典；索引校验会核对分块数与压缩大小总和。读取时直接根据索引中的分块表计算目标偏移所在分块的压缩区间，对本地/S3 只发一次目标 Range 请求（跨块时为一个连续 Range），逐块解码并跳过首块内的偏移；请求只覆盖块内一段时流式丢弃前缀并只读取所需字节。不超过默认分块大小的压缩条目只有 1 块（`chunkCount=1`）；`ChunkSize` 默认为 0（按条目大小自动选择：≤256 KiB 用单块、≤4 MiB 用 64 KiB 块、≤16 MiB 用 256 KiB 块、>16 MiB 用 512 KiB 块），也可通过 `WriteOptions.ChunkSize` 或 `rmo pack -chunk-kb <16-4096>` 显式指定。单块压缩结果不得超过 uint32。
- 索引本身默认尝试 zstd 压缩（仅当比原始索引更小时采用，并在 flags 标记）。

### 1.4 每游戏 zstd 字典

- 字典可选：`dictSize == 0` 表示无字典；有字典时原始字典字节紧跟在固定头部之后（偏移 64 起），字典 CRC 记录在头部。字典不参与条目索引，也不额外压缩。
- 入口文件压缩时使用该字典作为 zstd 历史内容，帧内带字典 ID（训练后固定为 1）；每个分块独立帧也使用同一字典。读取端加载索引时一并读取并缓存字典，所有 `zstd` 条目（以及 S3 块预读解码）使用带字典的 zstd 解码器，无字典帧也由同一解码器正常解码。
- 自动训练条件：`compress` 不为 `none` 时，从目录、ZIP、7z、TAR/TAR.GZ/TAR.ZST/TAR.BZ2 或 `gamePackFS` 的文本候选扩展名（`.json/.js/.ts/.html/.css/.xml/.svg/.txt/.map/.yml/.yaml/.toml` 等）中抽取样本（每个最多 8 KiB、最多 128 个文件，FS 最多 32 个，总样本上限 1 MiB）；至少 8 个样本且总量 ≥128 KiB 才调用 `zstd.BuildDict`，以约 64 KiB 历史内容生成字典；字典训练级别可用 `WriteOptions.DictLevel` / `rmo pack -dict-level`（以及管理端/API 的 `dict_level`）设置，0 为默认 `SpeedFastest`，1–22 映射到对应 zstd 级别，只影响字典训练而不改变条目压缩级别。训练后用同一批样本分别做无字典/有字典压缩并估算整包文本可节省字节，只有估算收益达到字典大小 2 倍才随包写入字典；训练失败、样本不足或无收益时静默跳过，不阻塞打包。
- 默认自动启用；`packBuildOptions.DisableDictionary` 可关闭（测试/对比用）。媒体占绝大多数的包通常达不到文本样本阈值，因而不会白付字典开销。

### 1.5 缓存与失效

- 本地包索引缓存键包含：绝对路径 + 文件大小 + mtime 纳秒；替换同路径的 `.rmopk` 会立即重新读取索引。实际读取本地条目时会再次校验打开文件的 size/mtime 版本，防止替换过程中旧索引配新数据；S3 包缓存版本包含对象 ETag（来自首次前缀 Range GET），在 `S3CacheTTLMinutes` 到期后刷新并自然淘汰旧解码缓存。
- 索引缓存保存的是解析后的条目表（按条目结构、路径字符串和字典的实际内存估算计入 LRU 预算，总预算 256 MiB），不是整个原始索引字节。S3 包索引/小文件解码缓存默认使用现有 `S3CacheTTLMinutes`（默认 15 分钟）；`刷新信息`、存储切换、上传成功会清理运行时缓存。zstd 解码器按字典池化复用，分块读取跨块复用同一解码器。
- 去重条目在索引中共享同一个数据偏移；解析校验只要求每个条目自身的区间位于数据区内，不要求区间互不重叠；`ETag` 仍由各自条目的 CRC32 与大小生成。
- 小文件（不超过单条缓存上限且未被单次读取上限截断）会把解压后的内容放入 LRU 缓存；S3 包为 `S3CacheEntryMB` 上限，本地包上限为 1 MiB；大媒体不缓存，按 Range 读取。S3 单对象包上的小文件读取还使用对齐块预读（默认 256 KiB，可由 `-pack-readahead-kb` / `RMO_PACK_READAHEAD_KB` 调整，16–4096 KiB；孤立块的跳过判定会被缓存以免重复扫描，预读原始块使用独立的有界缓存预算，避免与解码后文件争用同一 LRU）：当目标条目完整落在该块内且块内至少有两个可缓存小条目时，先按块 Range GET 一次并缓存原始块，随后解码邻近条目时直接从缓存块切片（若目标孤立无邻近小条目则仍只读取精确条目区间，不放大读取范围）。本地包只做条目级解码缓存、不做块预读。
- `gameStorageIdentity` 对本地包包含文件大小和 mtime，保证启动数据、存档元数据等缓存随换包失效。

---

## 2. 打包与转换规则

入口：`PackToFile(ctx, src, out, opts)`（CLI、网页任务共用）。支持输入：

- 普通目录（游戏目录作为包根）
- `.zip`（`archive/zip`；对非 UTF-8 的 Windows/GBK 文件名做 GBK 解码尝试）
- `.7z`（`github.com/bodgit/sevenzip`，纯 Go）
- `.tar`、`.tar.gz`/`.tgz`、`.tar.zst`/`.tzst`、`.tar.bz2`/`.tbz2`

### 2.1 跳过规则

与“上传到对象存储”的运行时文件清单保持一致，打包时跳过：

- 任意层级的隐藏文件/目录（`.` 开头）
- 目录：`save/`、`cheat-settings/`、`_rmo/`、`node_modules/`、`__MACOSX/`
- 文件：`thumbs.db`、`desktop.ini`

桌面版 `save/` 不属于运行资源（运行期存档走数据库/会话内存），因此不进入包；`cheat/` 会保留（会被注入逻辑读取）。原目录不会被修改。

### 2.2 包装目录自动剥离

压缩包内经常是 `GameName/www/...` 或 `GameName/js/...` 结构。打包时读取全部候选文件名，按照与 `detectGameFS` 一致的四个引擎候选规则寻找最多两层的包装目录；找到后从条目路径中剥离，使包内根目录直接符合 `www/` 或 `js/` 结构。普通目录输入不自动剥离（用户指定的目录即根）。

### 2.3 压缩策略

- 媒体/加密资源直接 `store`：按扩展名识别图片（PNG/JPG/WebP/GIF 等）、音频（OGG/M4A/MP3/FLAC 等）、视频（WebM/MP4 等）、Web 字体（WOFF/WOFF2）和 RPG Maker MV/MZ 加密资源（`.rpgmvp/.rpgmvo/.rpgmvm/.png_/.ogg_/.m4a_`），并按文件头识别常见已压缩格式和 `RPGMV`/`RPGMZ` 加密头；这些条目不做压缩。
- `auto`（默认）：其余条目在 `0 < size <= 16 MiB`（默认上限，可由 `WriteOptions.MaxCompressBytes` / `rmo pack -max-compress-mb` / 管理端及下载参数 `max_compress_mb` / `-pack-max-compress-mb`（`RMO_PACK_MAX_COMPRESS_MB`）统一覆盖，0 表示沿用模式默认）时先取前 64 KiB 用 zstd 试压，只有节省至少 32 字节且至少 5% 才尝试压缩；所有压缩条目都写成统一分块格式，按配置的块大小（默认 256 KiB）切成独立 zstd 帧并计入分块头/表开销（小条目为单块）；压缩级别可用 `WriteOptions.Level` 或 `rmo pack -level` 调整（默认 0=SpeedDefault，1–22），字典训练级别另由 `WriteOptions.DictLevel` / `-dict-level` 控制（默认 0=SpeedFastest，1–22）。完整压缩后若实际收益不足（例如前段可压、后段不可压）会回退为 `store`，不会保留压后更大的条目。无法识别的扩展名、`.wasm`、字体等可压缩内容也能自动识别，避免只依赖扩展名白名单。
- `none`：所有条目 store。只减少文件数量、零解压开销时使用。
- `all`：所有 `<= 64 MiB`（默认上限，同样可由上述最大压缩文件大小配置覆盖）的候选条目按同样规则尝试（预压缩/加密资源仍直接 store，采样或最终收益不足则回退 store），适合文本/二进制混合且以压缩体积为目标的场景。
- 压缩后的索引通常较小，会自动选择是否压缩索引。
- 本地目录转换在一次 `WalkDir` 中同时收集条目元数据与字典采样，CLI 进度估算复用同一扫描结果，避免打包前多次遍历大目录；`packDirectory` 也不再有逐条目 `filepath.Abs` 开销。`<= 4 MiB` 的条目走内存缓冲的单次写入快路径：先计算 CRC、检查去重，再决定 store/zstd 并一次性写入输出（压缩条目不再先写原始内容再覆盖）；目录、ZIP、7z 与 S3 目录型转换使用有界 worker 池并发预取并预压缩条目，再按路径顺序提交写入（大文件仍由 writer 串行流式读写）；TAR/TAR.GZ/TAR.ZST/TAR.BZ2 保持归档顺序，小条目并行预压缩并按归档顺序提交，大文件串行流式写入。TAR 首次扫描同时收集元数据与字典采样：未压缩 tar 通过 `Seek` 跳过大文件数据后按记录偏移回放，压缩 tar 首次解压时流式缓存到有界临时文件（空间不足、超限或写入失败自动回退为二次解压），避免字典采样和打包各自重复解压。已提交内容的 CRC/size 指纹会在并行预压缩前做快速预检，重复条目可跳过压缩；普通可随机读输出直接用解码内容逐字节确认（避免对 zstd 很快的解码再加哈希开销），只有前向流式输出才对内存目标数据记录 SHA-256 摘要用于去重，CRC/size 碰撞仍会回退为独立存储。字典采样读缓冲、大文件压缩探针缓冲和分块压缩的原始块缓冲使用 `sync.Pool`/批次内复用，减少大量文件和高分块场景的分配。压缩级别在显式 `level` 为 0/未指定时默认使用 zstd `SpeedDefault`；对大于等于 8 MiB 且样本判定为非文本（控制字节比例 >5%）的超大二进制条目自动切到 `SpeedFastest` 以优先吞吐，大文本/JSON/JS 仍保持 `SpeedDefault` 以保住压缩率，显式 `-level` 始终覆盖所有条目。小文件 zstd 读取直接解码进调用方预分配缓冲区（不再经过中间 chunk 缓冲和二次拷贝），解码器缓存复用索引加载时计算的字典键而不再每次读取复制整本字典，`ReadFile` 也按声明大小一次分配。`rmo pack` 默认在写入阶段用后台 worker 对每个唯一数据区增量解码并核对大小/CRC32（worker 数约为可用 CPU 的一半、最多 4，验证线程复用 decoder 与 64KiB 缓冲且不再每轮新建 chunk 分配），写入完成后再做一次快速结构校验，不再在打包结束后把所有条目完整解码第二遍。
- 并发预取/预压缩 worker 默认自动选择（0）：按 `GOMAXPROCS` 取 1–8，并根据平均小文件大小对接近 `-pack-prefetch-max-mb` 的大文件压低并发；仍可通过 `-pack-prefetch-workers` 显式指定 1–32。并行预压缩与索引压缩的 zstd encoder 都按 level + window + dict 键控进入跨任务有界对象池（索引压缩按索引大小选择有界 window），复用后不再为每个打包任务重新分配历史表与状态内存；pending 窗口同时受条目数和字节预算约束（字节预算保持与原 worker × 单文件上限同量级），头部慢文件未写入时仍能在预算内提前读取/预压缩后续小文件。
- ZIP/7z/S3 目录型来源的大条目仍按顺序写入，但非 seekable 大条目会通过有界 4×256 KiB read-ahead 预取，把归档解压/对象读取与压缩写入重叠；S3 目录列表返回的 Size/ETag/LastModified 会写入元数据缓存并复用，打包时不再对每个文件额外发 HEAD；远程节点流式打包对已准备/缓冲的小条目按摘要启用去重，不再整包关闭去重。
- 大文件的分块压缩在有界批次内复用 encoder 池并行编码，但读写仍按分块顺序串行；本地可 seek 源直接写入压缩块，若整体压缩收益不足再回退源文件重写原文，避免旧路径的“先写原文再回写压缩结果”双写；不可 seek 源继续使用 spool 回退路径。

### 2.4 校验与原子写入

- 先写入同目录隐藏临时文件 `.rmopk-*.tmp`，全部条目、字典、索引写完后再回填 64 字节固定头部并 `fsync` 一次。可通过 `WriteOptions.NoSync` / `rmo pack -no-sync` / `-pack-no-sync`（`RMO_PACK_NO_SYNC`）让本地临时包跳过最终 `fsync`；SMB/远程直写和流式输出目标仍保持同步。
- 写完后用 `packGameFS` + `detectGameFS` 验证包内确实存在可识别的 MV/MZ 游戏（`index.html` + 核心脚本）；
- 验证通过后再原子重命名为目标 `.rmopk`；任一步失败删除临时文件，不覆盖已有输出（除非显式 `-force`）。

### 2.5 条目顺序与内容去重

- 目录、ZIP、7z 和 `packGameFS`（S3 目录等）转换时先按规范化条目路径排序再写入数据区，使 `www/data/*.json`、`www/js/*.js` 等常用小文本在包内连续，便于 S3 预读覆盖相邻条目；流式 TAR 输入仍按归档顺序写入，但索引始终按路径排序。数据区顺序不影响随机读取。
- 相同内容的条目只存一份：打包时对每个条目使用已有的 CRC32 + 大小作为候选键，命中时再逐字节比较已写入内容（压缩条目会解压比较）确认真实相同后才复用已有 `offset/compSize/method`，因此 CRC 碰撞不会导致不同文件共享数据。去重条目在索引中仍保留各自路径、CRC 与修改时间，读取器已支持多个条目指向同一数据区间；`packIndexDescription`/转换结果中的已存储字节按唯一数据区间统计。去重只减少包体，不改变按文件随机读取与 HTTP Range 行为。

---

## 3. 使用方式

### 3.1 离线命令 `rmo pack`

```bash
# 目录 -> 包
rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk

# 压缩包 -> 包（自动剥离包装目录）
rmo pack -src /srv/games/MyGame.zip -out /srv/games/MyGame.rmopk
rmo pack -src /srv/games/MyGame.7z -out /srv/games/MyGame.rmopk
rmo pack -src /srv/games/MyGame.tar.zst -out /srv/games/MyGame.rmopk

# 只减文件数、不压缩；或用更宽的候选上限（压不动仍回退存储）
rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk -compress none
rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk -compress all

# 覆盖已有输出；本地临时包可跳过最终 fsync（慢盘更快，断电持久性需要自行权衡）
rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk -force
rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk -force -no-sync

# 校验已有包：完整校验（默认）或快速结构校验，支持 -json 供脚本读取
rmo pack verify /srv/games/MyGame.rmopk
rmo pack verify /srv/games/MyGame.rmopk -quick -json

# 查看、列出、解包和重打包
rmo pack info /srv/games/MyGame.rmopk -json
rmo pack list /srv/games/MyGame.rmopk
rmo pack extract /srv/games/MyGame.rmopk /srv/games/extracted -prefix www/data/ -exclude map_test
rmo pack repack /srv/games/MyGame.rmopk -out /srv/games/MyGame-new.rmopk -compress all -level 9 -dict-level 9 -chunk-kb 64 -max-compress-mb 256

# verify/info/list/extract/repack 也支持 s3://bucket/key.rmopk 远端对象
RMO_S3_ENDPOINT=https://s3.example.com RMO_S3_ACCESS_KEY=... RMO_S3_SECRET_KEY=... \
  rmo pack info s3://my-bucket/games/MyGame.rmopk
```

不指定 `-out` 时：目录输出为 `<dir>.rmopk`；压缩包去掉已知扩展名后加 `.rmopk`。命令结束时输出文件数、原始字节、包体字节、压缩比例、引擎与包内 Web 根目录。

构建命令默认在写入期间增量校验每个唯一数据区的大小与 CRC32，提交前再执行一次头部/尾部/索引/边界的快速结构校验（`-verify=false` 可跳过）；仍可单独执行完整校验。`rmo pack verify` 的完整模式依次校验：固定头部与保留位、可选字典 CRC32、索引区解压后长度与 CRC32、索引条目路径/边界/排序/唯一性、尾部与头部字段一致且文件无截断或尾随数据，最后并行解码每个条目（租用一个共享文件句柄，store 直接校验，zstd 使用包内字典解码）并核对大小与 CRC32；`-quick` 跳过最后的条目内容解码，只做结构与边界校验。

### 3.2 管理端网页转换已有游戏

在 **游戏管理 / 游戏详情 → 管理员信息** 中，本地目录游戏会出现 **“转换为压缩包”**：

1. 服务端异步遍历游戏原目录（跳过规则同上），打包并写入目标存储：若在 **存储后端** 页配置了主存储后端，则按主存储后端类型保存到 S3 单对象 `.rmopk`、SMB 共享单文件 `.rmopk` 或本地目录后端的 `<根目录>/<游戏 key>.rmopk`；未配置主存储后端时保持原有位置（本地/SMB 源存到 `-pack-dir`（默认 `<数据目录>/packs/<游戏 key>.rmopk`），S3 源上传到其当前 S3 后端前缀）。**源为远程存储节点时**，转换在节点上执行（`rmo node serve` 只负责存储与打包），自动选择两种回传方式：投递目标支持随机写（内置 pack 目录、本地主存储、直接随机写的 SMB）使用**流式**，节点用前向流式 writer 边转边发，主程序直接写入目标临时文件并在结束时补写文件头（`NewStreamWriter` 不依赖回退/随机写，去重关闭，文件头由 `FinalHeader` 返回）；目标为 S3 或顺序写 SMB 时使用**后端缓存后顺序发送**，节点先在本地缓存生成并校验完整 `.rmopk`，主程序按顺序流入 S3 分片上传 / SMB 上传，整个过程主程序本地不缓存 pack 文件。**目标为 SMB 时默认直接通过 SMB 随机读写把 `.rmopk` 写入远端临时文件 `<key>.rmopk.tmp`，校验通过后重命名为最终 `<key>.rmopk`，不在本地磁盘生成打包结果临时文件**；失败或取消会删除远端临时文件，残留的 `.tmp` 会在下次转换时被覆盖。若 SMB 实现不支持可靠的随机读写，可在“存储后端”页面为该 SMB 后端启用“先写本地临时包再上传”，或设置全局默认 `-smb-pack-local-temp=true`（`RMO_SMB_PACK_LOCAL_TEMP=true`）。无论目标是哪种存储，原目录/原压缩包/原 S3 对象/原 SMB 文件都不会被修改或删除。
2. 界面每秒轮询 `GET /api/v1/admin/games/{id}/pack` 显示已处理文件数/字节和进度；`POST /api/v1/admin/games/{id}/pack` 启动任务，可选 JSON 参数 `{"compress":"auto|none|all","chunk_kb":0,"level":0,"dict_level":0,"max_compress_mb":0}`；`DELETE /api/v1/admin/games/{id}/pack` 可取消运行中的任务。上传到 S3 / SMB 前会核对远端包体大小、条目数与总大小（SMB 还会验证可识别的游戏目录）；管理端 SMB 上传单个压缩包时在流式上传中同步计算本地哈希（不再预先整读一遍），SMB 目录校验按上传 worker 数并行核对远端文件元数据/哈希。管理端打包/节点打包任务的进度回调按约 100ms 或每 50 个文件批量刷新一次（结束时补发最新值），避免每个小文件都去争用任务状态锁。任务受 `-long-op-timeout-minutes` 超时限制，完成的最近任务会记录在任务历史中（`GET /api/v1/admin/pack/jobs`，管理概览返回最近 10 条）。
3. 成功后在一个数据库事务里把游戏切换为 `storage_kind=pack`，写入 `root_path`（本地路径、`smb://<后端 id>/...` 或 `s3://<bucket>/<key>`）、`web_prefix`（包内 web 根）和展示用 `web_root`（`<包>!/<web 前缀>`）；记录审计 `game_pack`。
4. 原目录完整保留但不再被读取；切换后“导入原目录存档”按钮禁用（需要在转换前完成）。运行会话通过现有 `gameFS` 立即从包读取。
5. `刷新信息` 会重新读取包内元数据；`扫描目录` 也会识别 `.rmopk` 文件并直接登记（重复路径识别为已登记）。

`-pack-dir` 对应的环境变量为 `RMO_PACK_DIR`。若输出目录位于游戏目录内部，打包遍历会跳过输出目录，避免递归打包。

### 3.3 放到 S3（单对象压缩包）

压缩包可以作为一个对象放到 S3，再按需通过 HTTP Range 读取：

- 本地包游戏在详情页点击 **“上传到对象存储”**：
  - 上传目标 key 为 `<S3 前缀>/<游戏 key>.rmopk`，上传单个对象并把 `root_path` 切为 `s3://<bucket>/<key>`；
  - 界面保持轮询上传/校验状态；上传后读取远端头部、大小并验证包可识别；
  - 打包前或转换后的原目录/本地包文件不被删除。
- 也可以直接把 `.rmopk` 对象放到桶里：在扫描页选择“对象存储”，输入前缀后扫描；扫描会同时发现目录型 S3 游戏和 `.rmopk` 对象（最多两层），也可直接登记 `s3://bucket/path/game.rmopk`。
- 运行期 `packGameFS` 对 S3 的读取方式：
  - 首次访问用一个前缀 Range GET（64 字节头部 + 最多 64 KiB）同时取回头部和默认大小以内的字典，前缀若已覆盖索引区（小包）则直接复用，否则再以 1 MiB 分块 Range 流式读取索引；之后命中内存 LRU；无需 HEAD 对象大小或读取尾部 footer；
  - `store` 条目直接用 Range 读取目标区间；
  - `zstd` 条目直接根据索引中的分块表 Range 拉取目标偏移覆盖的连续分块并逐块解码；任意位置、任意大小的 Range 都只需一次目标 Range GET（跨块时覆盖连续分块），不会额外读取分块表前缀，也不会从帧头解压全部前缀；块内小范围请求会流式丢弃前缀并只读取所需字节；
  - 小文件（默认不超过 `S3CacheEntryMB` 和单次读取上限）填入解码缓存，重复请求和条件请求不再访问 S3；小文件 miss 时若对齐块（默认 256 KiB，可配置）内还包含其他可缓存小条目，会一次 Range GET 预读整块并缓存，配合按路径排序的条目布局把启动阶段大量 `data/*.json`、`js/*.js` 的 Range 请求合并为少量块请求；孤立小文件仍按精确区间读取。大媒体每次按 Range 请求。
- 注意：S3 上目录型游戏与单对象包是不同存储形态；网页端支持把本地目录转换为本地包，也支持把 S3 目录型游戏一键合并为 S3 单对象 `.rmopk` 并切换存储——转换时按目录并发预取读取对象（并发数与单文件阈值可通过 `-pack-prefetch-workers` / `-pack-prefetch-max-mb` 调整，大文件保持流式以限制内存），生成后上传到 S3 配置前缀下的 `<key>.rmopk`，原目录对象完整保留，本地临时包在上传成功后删除。

### 3.4 直接读取 `.tar`（无需转换）

除转换到 `.rmopk` 外，也可以直接登记和运行未压缩的 `.tar`（支持 ustar / PAX / GNU tar，支持普通文件条目）：

- 存储类型为 `storage_kind=tar`，本地文件路径或 S3 单对象 `s3://bucket/key.tar` 均可；`root_path` 存文件/对象地址，`web_prefix` 存包内 Web 根（可包含包装目录，例如 `Game/www`）。
- 索引扫描使用轻量 USTAR/PAX/GNU header 扫描器并利用 tar 的 `Seek` 语义直接跳过文件数据，不读取整个归档内容、不逐条分配 `archive/tar.Header`；本地 `.tar` 复用单个已打开文件句柄并以 16KiB 窗口 `ReadAt` 扫描。远端来源在连续小文件段按 1MiB 窗口 Range 合并读取，跳过大文件 payload 后只取 4KiB 小窗口读取孤立 header，减少范围传输量；路径规范化/ETag 计算复用缓冲避免逐条目临时分配。条目数据仍按原始字节偏移通过 `ReadFile`/`Open(offset,length)` 读取，支持 HTTP Range。
- 自动识别压缩包内 1–2 层包装目录（`Game/www/...` 或 `Game/js/...`），把包装前缀并入 `web_prefix`；扫描、登记、刷新、启动检查、图标、运行时虚拟 FS、存档元数据识别都走同一路径。跳过 `save/`、`cheat-settings/`、隐藏项、`node_modules/`、`__MACOSX/`。
- 管理端可本地扫描 `.tar` 或对象存储扫描前缀中的 `.tar` 对象并登记；本地 tar 也可“上传到对象存储”为单个 `<key>.tar` 对象。详情页显示“TAR 压缩包”，本地 tar 和 S3 tar 都可直接使用“转换为压缩包”转成 `.rmopk`（转换后去掉包装前缀为标准 `.rmopk`）；S3 tar 在线转换默认先把对象顺序流式下载到本地临时文件，再本地两遍解析并生成/上传 S3 单对象 `.rmopk`（原 `.tar` 对象保留）；可在“存储后端”页面为该 S3 后端启用“转换压缩包时直接通过 Range 读取”，或设置全局默认 `-s3-archive-direct=true`（`RMO_S3_ARCHIVE_DIRECT=true`）；启用后 S3 上的 `.tar` / `.zip` / `.7z` 转换直接通过 Range 读取索引和条目，不下载整包本地临时文件（网络请求更多），无需再下载后使用离线 `rmo pack` 命令；默认本地临时模式转换前会检查 `-pack-dir` 所在磁盘剩余空间（需要约 tar 大小 + 64 MiB），空间不足时会失败并提示，可通过 `-pack-dir` 更换临时目录。
- 仅支持未压缩 `.tar`；`.tar.gz`/`.tar.zst` 无法直接随机定位，仍需先转换为 `.rmopk`（`rmo pack` 已支持作为输入格式）。
- 性能：本地基准中 `TarDirect` 与 `PackStore`/`LocalDir` 同档（小文件 ~18µs、4MiB ~1.95ms、64KB Range ~28µs），而基准内绕过通用层的简化 `Tar` 适配器更快；详见 4.1 节两条 TAR 行。S3 上 tar 直接读取与 pack 相同受单对象 Range GET 延迟影响，且没有 zstd 压缩选项。

### 3.5 直接读取 `.zip` / `.7z`（无需转换）

除转换为 `.rmopk` 外，`.zip` 与 `.7z` 也可直接扫描、登记、刷新和运行（本地文件路径或 S3 单对象 `s3://bucket/key.zip` / `key.7z`）：

- 存储类型分别为 `storage_kind=zip` / `storage_kind=7z`，同样把包装目录前缀并入 `web_prefix`，跳过 `save/`、`cheat-settings/`、隐藏项与 `node_modules/` 等。
- `.zip` 解析中央目录建立条目索引；`store` 条目直接按压缩数据偏移 Range 读取，`deflate` 条目按需流式解压（支持 `X-Range` 请求：解压并丢弃前缀后只返回所需区间）；不支持加密或非 Store/Deflate 压缩的条目。
- `.7z` 通过纯 Go `github.com/bodgit/sevenzip` 读取器解析头和条目元数据，按条目流式解压（不支持密码保护的 7z）；S3 上会缓存已解析的 7z 读取器并复用范围读取窗口。
- 本地 `.zip` / `.7z` 可像 `.tar` 一样“上传到对象存储”为单个 `<key>.zip` / `<key>.7z` 对象，并可一键“转换为压缩包”生成标准 `.rmopk`（去掉包装前缀；S3 对象会先下载到临时文件转换，原对象保留）。
- `.zip`/`.7z` 直接运行不需要额外磁盘空间，但条目压缩仍在读取时解压；需要更低读取开销或长期运行时建议转换为 `.rmopk`。

### 3.6 管理端下载游戏（可重新打包为自定义包格式）

游戏详情页（管理员信息）提供 **“下载游戏”**（`GET /api/v1/admin/games/{id}/download`）：

- `format=zip`（默认）：按运行时文件清单流式打包为 ZIP（跳过 `save/`、`cheat-settings/`、隐藏项、`node_modules/` 与 `.rmo` 等临时目录），不占用整包临时磁盘，不修改原游戏文件；适用于本地、SMB、S3、`.rmopk`/`.tar`/`.zip`/`.7z` 任意来源。
- `format=rmopk`：在请求期间按自定义选项重新打包并下载单个 `.rmopk` 文件，支持 `compress=auto|none|all`、`chunk_kb`（0 或 16–4096）、`level`（0 或 1–22）、`dict_level`（0 或 1–22）与 `max_compress_mb`（0 或 1–65536）；临时包写入 `-pack-dir` 并在响应结束后自动删除，原游戏文件保持不变。下载同样写审计日志 `game_download`。
- 来源离线或不可访问时返回 `503` 与“无法访问该存储源”，前端只提示无法访问，不产生未处理异常。

---

## 4. 性能对比

### 4.1 测试环境与方法

- 机器：12th Gen Intel Core i5-12500，Linux amd64，Go 1.26。
- 数据（`game_pack_bench_test.go`）：
  - 小型 JSON 约 33 KB（`www/data/Actors.json`，可压缩文本）
  - 大型媒体 4 MiB 不可压缩随机字节（模拟 PNG/OGG，`www/img/pics/bg.png`）
  - 其余 JS/CSS/JSON/图标/音频共 10 个文件，总计 6,496,226 字节
- 每种格式均读取已缓存的基准夹具。基准脚本的夹具与产物现在统一写到仓库下 `bench-data/`（可用 `RMO_BENCH_DIR` 覆盖；避免 `/tmp` tmpfs/内存盘影响）；基准命令：

```bash
go test -run '^$' -bench 'BenchmarkPack' -benchmem -benchtime=100ms -count=1 .
```

- 对比方案：本地目录、`.rmopk` store、`.rmopk` zstd auto、`.rmopk` zstd all、ZIP store、ZIP deflate、未压缩 TAR。
- 基准结果（`ns/op` 与吞吐，数值越小/越大越好）：

| 小 JSON 读取 ~33KB | ns/op | 吞吐 |
| --- | ---: | ---: |
| LocalDir | 17,562 | 1879 MB/s |
| PackStore | 16,373 | 2016 MB/s |
| PackZstdAuto | 39,339 | 839 MB/s |
| PackZstdAll | 43,491 | 759 MB/s |
| ZipStore | 16,590 | 1989 MB/s |
| ZipDeflate | 20,907 | 1578 MB/s |
| TarDirect（正式 tarGameFS） | 18,212 | 1812 MB/s |
| Tar（基准内简化 ReadAt 适配器） | 4,520 | 7301 MB/s |

> `TarDirect` 走正式 `gameFS` 路径（`tarGameFS` → `packGameFS`，包含路径校验、索引缓存、文件打开/关闭与通用 buffer 分配）；`Tar` 行是基准内自建的偏移 `ReadAt` 适配器（单次分配、直接持 fd/偏移表），仅用于展示“绕过通用读取层”的理论下限。两者对比可见 `TarDirect` 与 `PackStore`/`LocalDir` 处于同一水平。

| 大媒体 4MiB 顺序读取 | ns/op | 吞吐 |
| --- | ---: | ---: |
| LocalDir | 1,566,177 | 2678 MB/s |
| PackStore | 1,969,359 | 2130 MB/s |
| PackZstdAuto | 1,881,435 | 2229 MB/s |
| PackZstdAll | 3,218,595 | 1303 MB/s |
| ZipStore | 2,160,614 | 1941 MB/s |
| ZipDeflate | 2,821,875 | 1486 MB/s |
| TarDirect（正式 tarGameFS） | 1,949,058 | 2152 MB/s |
| Tar（基准内简化 ReadAt 适配器） | 848,272 | 4945 MB/s |

| 大媒体 64KB 随机 Range 读取 | ns/op | 吞吐 |
| --- | ---: | ---: |
| LocalDir | 32,517 | 2015 MB/s |
| PackStore | 27,210 | 2409 MB/s |
| PackZstdAuto | 31,820 | 2060 MB/s |
| PackZstdAll | 1,308,576 | 50.1 MB/s |
| ZipStore | 198,254 | 331 MB/s |
| ZipDeflate | 209,198 | 313 MB/s |
| TarDirect（正式 tarGameFS） | 28,230 | 2321 MB/s |
| Tar（基准内简化 ReadAt 适配器） | 9,189 | 7132 MB/s |

以上数值为本轮复测（100ms 短基准，存在运行间波动，主要看趋势）。`PackZstdAuto` 对大媒体不压缩，因此该列与 `PackZstdAll` 的差距体现了“不要强制压缩媒体”的结论。

#### 索引冷加载：流式分块 vs 一次性读入内存

基准 `BenchmarkPackIndexColdLoad` 使用 20,000 条目、索引经 zstd 压缩后 516,518 字节的包，每次从磁盘重新加载索引：

| 索引加载方式 | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| StreamingChunked（1MiB 分块 + 流式解压解析） | 4,415,582 | 7,002,460 | 60,078 |
| FullBuffer（旧方式：整段读入再解压再解析） | 5,265,720 | 10,576,372 | 60,114 |

流式路径在该样本上约有 16% 时间和 34% 分配字节优势，但更重要的是：它不再随索引大小额外分配整段压缩索引和整段解压索引内存，而是固定 1 MiB 分块缓冲 + 64 KiB 缓冲，只保留条目表；索引越大（尤其是数百万条目或 S3 上需分块 Range 拉取时）优势越明显。20,000 条目的索引热读取本身与之无关（运行期命中解析后的条目缓存）。

#### 本地解码缓存与分块 Range 基准

`pack_perf_bench_test.go` 中新增两个基准（Linux amd64，Go 当前版本，200ms）：

| 场景 | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| 小文本读取（本地包，无解码缓存） | 36,961 | 181,103 | 59 |
| 小文本读取（本地包，解码缓存命中） | 1,675 | 712 | 10 |
| 分块 zstd 条目 64 KiB Range（4 MiB 条目，自动分块） | 176,176 | 843,024 | 83 |

本地小文件解码缓存（`-s3-cache-entry-mb`/本地 1 MiB 上限）在重复读取时显著减少 zstd 解码和分配；分块条目 Range 只解码目标分块。上述数值为局部微基准，运行间会有波动。

> 说明：4.1.1、4.3、4.4 的真实规模表格为早期格式版本实测，用于展示形态间相对趋势；之后新增的本地解码缓存、S3 预读块预算隔离、并行构建/校验和统一分块 zstd 尚未重跑这些长基准。新增微基准见上方“本地解码缓存与分块 Range 基准”。生产环境本地小文件会启用 1 MiB 解码缓存。

#### 4.1.1 真实游戏规模与磁盘环境基准（约 560 MiB / 3,054 文件）

`game_pack_real_bench_test.go` 使用确定性生成的真实规模 MV 游戏目录，全部数据写入仓库下 `bench-data/`（已 gitignore，btrfs 磁盘，不是 `/tmp` tmpfs）：

- 夹具：3,054 个文件、559.5 MiB（小于 256 KiB 的小文件 2,985 个）
  - `www/movies/opening.webm` 256 MiB（不可压缩）
  - 32 张 1–4 MiB 图片、24 首 2–8 MiB BGM、12 首 1–3 MiB ME、400 张 32–160 KiB 角色图、40 个 16–128 KiB SE
  - 2,400 个 6–18 KiB 的 `www/data/MapNNN.json`、120 个 4–16 KiB 的 `www/js/plugins/*.js` 及基础引擎/数据文件
- 产物：`PackStore` 559.6 MiB、`PackZstdAuto` 530.4 MiB、`TAR` 561.7 MiB；首次构建耗时约 9.1s / 3.5s / 1.3s（仅构建一次并复用，不计入读取基准）
- 环境：12th Gen Intel Core i5-12500，7.6 GiB RAM，Linux amd64，Go 1.27.5，`/home` 为 btrfs（`compress=zstd:3,noatime`）虚拟磁盘
- 命令：

```bash
go test -run '^$' -bench '^BenchmarkPackRealGame$' -benchmem -benchtime=1s -count=1 .
# 只跑冷磁盘逐次驱逐页缓存的场景：
go test -run '^$' -bench '^BenchmarkPackRealGame$/ColdDisk' -benchmem -benchtime=1s -count=1 .
```

#### 页缓存热读取（运行期重复访问场景）

| 场景 | LocalDir | PackStore | PackZstdAuto | TarDirect |
| --- | ---: | ---: | ---: | ---: |
| 顺序读取 256 MiB 大文件 | 25.89ms / 10,367 MB/s | 26.88ms / 9,988 MB/s | 27.35ms / 9,816 MB/s | 24.20ms / 11,094 MB/s |
| 顺序读取全部 3,054 文件（559.5 MiB） | 103.52ms / 5,667 MB/s | 105.19ms / 5,577 MB/s | 125.85ms / 4,661 MB/s | 101.89ms / 5,758 MB/s |
| 随机 4 KiB Range（256 MiB 大文件内） | 6.06µs / 676 MB/s | 4.10µs / 999 MB/s | 3.91µs / 1,047 MB/s | 4.07µs / 1,007 MB/s |
| 随机 64 KiB Range | 11.99µs / 5,466 MB/s | 10.15µs / 6,455 MB/s | 9.84µs / 6,659 MB/s | 10.26µs / 6,385 MB/s |
| 随机 1 MiB Range | 123.4µs / 8,498 MB/s | 118.0µs / 8,884 MB/s | 116.8µs / 8,976 MB/s | 125.4µs / 8,362 MB/s |
| 随机完整读取小文件（约 24 KiB 平均） | 19.84µs / 1,250 MB/s | 19.81µs / 1,252 MB/s | 26.17µs / 948 MB/s | 18.03µs / 1,376 MB/s |

热缓存下三种存储读取大文件和小文件基本同档，排序差异主要来自内核页缓存/单次基准波动；`PackZstdAuto` 对文本小文件需要解压，小文件随机读取约慢 30%，但顺序读全部文件因文本压缩后字节更少约慢 20%。

#### 进程缓存冷启动（清空运行时索引缓存，页缓存热）

| 场景 | LocalDir | PackStore | PackZstdAuto | TarDirect |
| --- | ---: | ---: | ---: | ---: |
| 首次 Stat（加载索引） | 4.80µs | 449.9µs | 609.1µs | 20.06ms |
| 首次读取小文件（含冷索引） | 14.19µs | 493.9µs | 648.4µs | 20.42ms |

`.rmopk` 索引冷加载在 0.45–0.65ms；`TarDirect` 首次扫描需要按 1 MiB 窗口跳过约 560 MiB 中的大文件数据并读取各条目 header，约 20ms，明显高于 pack，但只需一次（之后索引命中 LRU）。若服务频繁重启且使用大量大媒体 tar，tar 首次访问固定开销不可忽略。

#### 冷磁盘读取（每次操作前用 `POSIX_FADV_DONTNEED` 驱逐页缓存）

Linux 上按 8 MiB 对齐范围驱逐目标文件/归档区间的页缓存（驱逐本身不计入耗时），其他平台退化为普通热缓存基准：

| 场景 | LocalDir | PackStore | PackZstdAuto | TarDirect |
| --- | ---: | ---: | ---: | ---: |
| 顺序读取 256 MiB（冷磁盘） | 1.41s / 190.3 MB/s | 1.63s / 164.3 MB/s | 2.02s / 132.8 MB/s | 1.69s / 159.1 MB/s |
| 随机 64 KiB Range（冷磁盘） | 12.09ms / 5.42 MB/s | 10.79ms / 6.07 MB/s | 10.79ms / 6.08 MB/s | 15.10ms / 4.34 MB/s |
| 随机小文件读取（冷磁盘，2s 基准） | 1.44ms / 17.27 MB/s | 6.35ms / 3.91 MB/s | 1.68ms / 14.72 MB/s | 4.26ms / 5.83 MB/s |

冷磁盘大文件顺序读取都受磁盘顺序吞吐限制（约 133–190 MB/s），随机 64 KiB Range 都受单次随机 I/O 延迟限制（约 10–15ms、4–6 MB/s）；本地目录、单文件包和 tar 在 I/O 层面没有本质差距。冷随机小文件数值受虚拟磁盘布局/大小与页缓存驱逐粒度影响较大，只作量级参考；真正需要 S3 多对象对比时见 4.3 节。

### 4.2 结论

1. **只减文件数时优先 `PackStore`（`-compress none` 或 auto 且媒体占绝大多数）**：读取性能与本地目录相当甚至略好（少一次目录项解析），Range 与本地文件同为直接读取，CPU 开销最低。
2. **文本压缩用 auto 足够**：压缩小文本会让单次读取比 store 慢约 2 倍（需要解压帧），但文件数/包体略小；实际游戏体积主要是图片/音频，auto 对媒体不压缩，因此整体包体通常接近原大小（本基准 6.5MB 中媒体占 6MB，auto 仅减少 2.6%）。
3. **不要对媒体强制压缩**：4MiB 随机媒体压缩几乎无收益（甚至略膨胀），而压缩后会增加解压/分块头表开销，Range 读取仍明显慢于 store；因此默认策略按内容识别并直接存储媒体/加密资源，且压缩候选限制大小、按采样和最终收益回退 store。
4. **自定义格式 vs ZIP/TAR**：三者随机读取大媒体都不差；自定义格式的优势是单个索引文件同时服务本地和 S3（S3 上一个对象即可，不需要列举/上传几千个对象）、条目级 CRC/ETag、可跳过桌面存档目录以及自动剥离包装目录。TAR 无压缩时性能很好且标准工具可读，但不能像 `.rmopk` 那样按条目选择 zstd，也没有单文件 S3 索引语义。
5. **整包 tar+zstd 不适用于运行期**：连续 zstd 流需要从头解压才能访问中间文件，任何随机资源请求都会变得极慢；本格式按条目压缩，正是为了避免这个问题。
6. **S3**：单对象 `.rmopk` 把对象数从几千降到 1 个；固定头部携带索引与字典元数据，第一次访问用一次前缀 Range GET 取回头部和默认大小内的字典，再按索引大小分成若干 1 MiB Range GET 流式解析（小包前缀覆盖索引时可直接复用），随后索引与热点小文件命中内存缓存，小文件还可通过对齐块预读合并请求，大媒体每次一个 Range GET。分块读取避免单个几百 MiB 的索引响应导致瞬时内存峰值，代价是大索引首次访问会多几次顺序 Range 请求。性能主要受对象存储网络延迟影响，与包内格式基本无关；媒体条目保持 store 可以避免每次 Range 都解压大条目。
7. **真实游戏规模/本地磁盘（4.1.1）**：约 560 MiB、3,054 文件的夹具上，热缓存下 `LocalDir`/`PackStore`/`TarDirect` 大文件顺序和随机 Range 读取都在同一档；冷磁盘顺序读取约 133–190 MB/s、随机 64 KiB Range 约 4–6 MB/s，瓶颈是磁盘 I/O，不是格式。首次索引加载 `PackStore`/`PackZstdAuto` 约 0.45–0.65ms，`TarDirect` 约 20ms（1 MiB 窗口扫描大量数据 header），因此大量大媒体 tar 的冷启动固定开销更高。
8. **真实游戏规模/S3（4.4）**：在本地 Silo 上，约 560 MiB / 3,054 文件上传单对象 `.rmopk`/`.tar` 比目录型少约 40 倍请求且快约 4.5 倍；冷启动 `.rmopk` 只需 2 次请求（约 2ms），`.tar` 需要 140 次 1 MiB Range 扫描 header（约 190ms），目录则受每个小文件 HEAD+GET 拖累；全部文件冷读 `PackStore` 最快（0.50s / 629 请求），`Directory` 最慢（3.89s / 6108 请求）。

---


### 4.3 真实 S3 性能对比（Garage / SeaweedFS）

基准文件：`s3_pack_bench_test.go`，通过现有 `RMO_TEST_S3_*` 环境变量指向真实 S3 服务；测试会在唯一前缀下上传同一份合成游戏（110 个文件：约 33KB JSON、4MiB 不可压缩 PNG、2MiB OGG、100 个约 450 字节的小 JSON）：
- **Directory**：S3 目录型游戏，110 个独立对象，走现有 `s3GameFS`；
- **PackZstdAuto / PackStore**：单个 `.rmopk` 对象，分别用默认 auto 压缩和 `-compress none`，走 `packGameFS`。

直接测存储层（不含浏览器/管理器 HTTP 开销），本机 HTTP 连接：

> 以下 4.3 表格为此前格式版本的实测记录（当时首次索引需 HEAD + 头部 + 尾部 + 索引请求，且小文件逐条 Range）。当前版本已把索引/字典元数据移入 64 字节固定头部并加入 256 KiB 块预读，请求数与耗时预计更低；旧数据保留用于方案对比，未在本文重测。

```bash
# Garage（示例）
RMO_TEST_S3_ENDPOINT=http://127.0.0.1:3900 RMO_TEST_S3_BUCKET=rmo-test \
RMO_TEST_S3_ACCESS_KEY=... RMO_TEST_S3_SECRET_KEY=... RMO_TEST_S3_REGION=garage \
RMO_TEST_S3_PATH_STYLE=true RMO_TEST_S3_PREFIX=pack-perf-garage \
go test -run '^$' -bench 'BenchmarkS3PackVsDirectory' -benchmem -benchtime=300ms -count=1 .
```

#### SeaweedFS（本地 :8333，benchtime=200ms）

| 场景 | Directory | PackZstdAuto | PackStore |
| --- | ---: | ---: | ---: |
| 首次小文件读（冷缓存） | 2.09ms / 2 req | 4.08ms / 5 req | 4.25ms / 5 req |
| 小文件缓存命中 | 211ns / 0 req | 126ns / 0 req | 124ns / 0 req |
| 小文件 Open（索引/元数据已热） | 0.91ms / 1 req | 0.86ms / 1 req | 0.90ms / 1 req |
| 100 个小文件并发 16 线程冷缓存 | 26.3ms / 200 req | 18.3ms / 104 req | 17.1ms / 104 req |
| 100 个小文件缓存命中 | 25.3µs / 0 req | 14.5µs / 0 req | 14.7µs / 0 req |
| 4MiB 媒体完整 Open | 3.60ms / 1 req | 5.73ms / 1 req | 5.63ms / 1 req |
| 4MiB 媒体 64KB Range | 0.99ms / 1 req | 0.89ms / 1 req | 0.91ms / 1 req |

SeaweedFS 上，包格式在“多小文件冷启动”场景把 S3 请求数从 200 降到 104（省掉每个文件的 HEAD 和索引开销合并），耗时约降低 30–35%；首次访问因需要读取索引有约 2ms 额外固定开销；大媒体完整读取略慢于目录对象（Range GET vs 整对象 GET），单次 Range 相当。

#### Garage（本地 :3900，benchtime=300ms）

| 场景 | Directory | PackZstdAuto | PackStore |
| --- | ---: | ---: | ---: |
| 首次小文件读（冷缓存） | 1.46ms / 2 req | 10.56ms / 5 req | 11.07ms / 5 req |
| 小文件缓存命中 | 225ns / 0 req | 123ns / 0 req | 128ns / 0 req |
| 小文件 Open（索引/元数据已热） | 1.04ms / 1 req | 2.69ms / 1 req | 2.81ms / 1 req |
| 100 个小文件并发 16 线程冷缓存 | 28.5ms / 200 req | 107.1ms / 104 req | 111.2ms / 104 req |
| 100 个小文件缓存命中 | 23.3µs / 0 req | 15.1µs / 0 req | 14.9µs / 0 req |
| 4MiB 媒体完整 Open | 10.82ms / 1 req | 11.33ms / 1 req | 13.04ms / 1 req |
| 4MiB 媒体 64KB Range | 3.14ms / 1 req | 3.73ms / 1 req | 2.97ms / 1 req |

Garage 单对象包在**热缓存**场景下内存命中略快，但冷缓存小文件场景明显慢于目录对象：Garage 对每个小 Range GET 的处理延迟远高于普通整对象 GET（实测约 2–3ms/次，和本仓库此前记录的 Garage 小 Range 延迟特征一致）。包格式的每个条目都落在对象中间，必须用 Range GET，因此 100 个小文件的 104 次 Range GET 比目录模式的 200 次 HEAD/GET 更慢；首次冷启动还要多读索引（5 个 Range 请求，约 10ms）。大媒体（4MiB 完整读或 64KB Range）两者接近。

#### S3 I/O 吞吐（上传 / 下载，benchtime=3x）

基准 `s3_io_bench_test.go` 使用约 40MB、111 个文件的数据集（32MiB 不可压缩媒体 + 100 个小 JSON + 原基准夹具），直接通过 `s3Service.Upload` / `s3GameFS` / `packGameFS` 测量真实 S3 I/O：

上传（并发 8 worker 的目录对象 vs 单个 pack 对象，pack 为 multipart 7 个请求）：

| 上传 | SeaweedFS | Garage |
| --- | ---: | ---: |
| Directory（111 对象，8 worker） | 395.0ms / 101.5 MB/s / 116 req | 135.2ms / 296.6 MB/s / 116 req |
| PackStore 单对象 | 211.2ms / 189.9 MB/s / 7 req | 90.4ms / 443.4 MB/s / 7 req |
| PackZstdAuto 单对象 | 152.2ms / 262.1 MB/s / 7 req | 95.0ms / 419.9 MB/s / 7 req |

下载（32MiB 完整文件读取 / 全部 111 文件冷缓存并发读取）：

| 读取 | SeaweedFS | Garage |
| --- | ---: | ---: |
| Directory 32MiB 单文件 | 15.5ms / 2166 MB/s | 82.3ms / 408 MB/s |
| PackStore 32MiB 单文件 | 15.3ms / 2200 MB/s | 108.5ms / 309 MB/s |
| PackZstdAuto 32MiB 单文件 | 18.0ms / 1869 MB/s | 90.9ms / 369 MB/s |
| Directory 全部文件冷读 | 82.2ms / 488 MB/s / 222 req | 134.5ms / 298 MB/s / 222 req |
| PackStore 全部文件冷读 | 43.5ms / 922 MB/s / 115 req | 261.8ms / 153 MB/s / 115 req |
| PackZstdAuto 全部文件冷读 | 55.5ms / 723 MB/s / 115 req | 223.6ms / 179 MB/s / 115 req |

I/O 结论：

- **写（上传）**：单对象 `.rmopk` 在两个后端都明显更快，请求数从 116 降到 7，吞吐约提升 1.5–2.5 倍；这是包格式最稳定的收益之一。
- **读（下载大文件）**：两端大文件顺序吞吐接近（SeaweedFS 2GB/s 级，Garage 300–400MB/s 级）；pack 的 Range GET 在 Garage 上略慢。
- **读（下载全部文件）**：SeaweedFS 上 pack 请求减半且总吞吐更高（43–55ms vs 82ms）；Garage 上小文件 Range GET 惩罚使 pack 冷读全部文件慢于目录对象（223–262ms vs 135ms），但热缓存后 pack 略快。
- 数值为本地回环网络、短基准（3 次迭代），用于相对比较；真实公网带宽/延迟下，单对象上传和减少请求数的收益会更明显。

#### 结论与建议

1. **SeaweedFS / 低延迟 Range 的 S3 兼容服务**：单对象 `.rmopk` 在文件数多、小文件多时更优，减少 HEAD/索引请求；建议默认 `auto` 或 `none`，大媒体保持 store。
2. **Garage（小 Range GET 延迟较高）**：单对象包会放大小文件读取延迟；本地包仍是最快选择。若必须用 S3，建议把多个小文件合并/预取（例如按 1MiB 数据块在客户端缓存，或把 S3 包缓存块大小调到覆盖相邻小文件）后再评估，或继续使用目录型 S3 存储。
3. 并发冷启动时索引加载已用 `flightGroup` 合并：100 文件并发冷读从 164 次 S3 请求降到 104 次（索引只读一次），小文件解码缓存也用 flight 合并同文件并发读取。当前版本进一步将首次索引读取降为固定头部 + 可选字典 + 索引分块，并用 256 KiB 块预读合并相邻小文件 Range 请求。
4. 所有数值为本地回环网络、热进程基准，只用于相对比较；公网/真实延迟会放大请求次数差异，Garage 的 Range 延迟特征也会随版本/配置变化。

---

### 4.4 真实游戏规模 S3 对比（Silo + Podman，约 560 MiB / 3,054 文件）

基准文件：`s3_real_bench_test.go`。复用 `game_pack_real_bench_test.go` 的确定性真实规模夹具和产物（`bench-data/real-game-v1`、`real-game-artifacts-v1`），在唯一 S3 前缀下分别上传同一游戏并读取对比：

- **Directory**：3,054 个独立对象，走 `s3GameFS`；
- **TarDirect**：单个未压缩 `.tar` 对象（561.7 MiB），走 `tarGameFS`；
- **PackStore / PackZstdAuto**：单个 `.rmopk` 对象（559.6 MiB / 530.4 MiB），分别 `-compress none` 和默认 auto；
- 夹具：559.5 MiB（586,633,774 字节）、3,054 个文件（2,985 个 ≤256 KiB 小文件，含 2,400 个 `data/MapNNN.json`、120 个 JS plugin；一个 256 MiB `movies/opening.webm`，其余为图片/音频）。

服务端：使用 Podman 拉取并运行 [PGSTY Silo](https://github.com/pgsty/silo)（MinIO 维护分支）`docker.io/pgsty/silo:RELEASE.2026-12-16T00-00-00Z`，单节点单盘、btrfs 数据目录、本机回环 `127.0.0.1:9000`、`S3_PATH_STYLE=true`。

```bash
# 拉取（本机通过 HTTP 代理拉取镜像）
https_proxy=http://127.0.0.1:7890 podman pull docker.io/pgsty/silo:RELEASE.2026-12-16T00-00-00Z
podman run -d --name silo -p 127.0.0.1:9000:9000 -p 127.0.0.1:9001:9001 \
  -e MINIO_ROOT_USER=silo-admin -e MINIO_ROOT_PASSWORD=change-me \
  -v /path/to/silo-data:/data \
  docker.io/pgsty/silo:RELEASE.2026-12-16T00-00-00Z server /data --console-address ':9001'
# 镜像内置 mcli 创建桶
podman exec silo sh -c "mcli alias set local http://127.0.0.1:9000 silo-admin change-me && mcli mb local/rmo-bench"

export RMO_TEST_S3_ENDPOINT=http://127.0.0.1:9000 RMO_TEST_S3_BUCKET=rmo-bench \
  RMO_TEST_S3_ACCESS_KEY=silo-admin RMO_TEST_S3_SECRET_KEY=change-me \
  RMO_TEST_S3_REGION=us-east-1 RMO_TEST_S3_PATH_STYLE=true RMO_TEST_S3_PREFIX=rmo-real-bench
go test -run '^$' -bench '^BenchmarkS3RealGameUpload$' -benchmem -benchtime=1x -count=1 .
go test -run '^$' -bench '^BenchmarkS3RealGameRead$' -benchmem -benchtime=1s -count=1 .
```

环境：12th Gen Intel Core i5-12500、6 vCPU、7.6 GiB RAM、Linux amd64、Go 1.27.5。读取基准在每个子场景开始前通过该后端预热一遍数据，使 Silo 服务端页缓存为热，再清空 RMO 运行时缓存后计时（下表“冷”均指 RMO 应用缓存冷；避免四份 ~560 MiB 数据因上传顺序导致的本地页缓存偏差）。上传基准不预读。以下为当前格式版本（分块表移入索引、按条目大小自动分块、256 KiB 块预读）的复测结果。

#### 上传（`-benchtime=1x`，单线程发起、目录使用 8 worker）

| 上传方式 | 耗时 | 吞吐（上传字节） | S3 请求数 |
| --- | ---: | ---: | ---: |
| Directory（3,054 对象，8 worker） | 103.60s | 5.66 MB/s | 3,087 |
| TarSingleObject | 19.60s | 30.05 MB/s | 73 |
| PackStoreSingleObject | 19.88s | 29.52 MB/s | 72 |
| PackZstdAutoSingleObject | 19.73s | 28.19 MB/s | 69 |

本机单盘 Silo 写入受每次落盘同步拖累（绝对吞吐偏低），但相对差距很明确：单对象 tar/pack 把请求数从 3,087 降到约 70，上传时间约为目录型的 1/5（三者均约 20s，受本机磁盘同步限制，差异在波动范围内）。

#### 冷启动（清空 RMO 缓存；S3 服务端数据已预热）

| 场景 | Directory | TarDirect | PackStore | PackZstdAuto |
| --- | ---: | ---: | ---: | ---: |
| 首次 Stat（加载索引） | 0.490ms / 1 req | 178.4ms / 140 req | 2.11ms / 2 req | 2.43ms / 2 req |
| 首次读取小文件（含冷索引） | 1.05ms / 2 req | 182.1ms / 141 req | 3.11ms / 3 req | 3.48ms / 3 req |

`.rmopk` 索引只需固定头部 + 索引区（2 次 Range GET，约 2.1–2.4ms）；`.tar` 需要用 1 MiB 窗口扫描整个 561.7 MiB 归档里的 header，约 140 次 Range GET、180ms，是大量大媒体 tar 的主要短板。目录型首次 Stat 只需 1 次 HEAD，但读取小文件需要 HEAD+GET。

#### 读取（`-benchtime=1s`，S3 服务端页缓存热）

| 场景 | Directory | TarDirect | PackStore | PackZstdAuto |
| --- | ---: | ---: | ---: | ---: |
| 顺序读取 256 MiB 大文件 | 100.2ms / 2,680 MB/s / 1 req | 100.4ms / 2,674 MB/s / 1 req | 98.7ms / 2,719 MB/s / 1 req | 99.5ms / 2,697 MB/s / 1 req |
| 全部 3,054 文件冷读（8 worker，559.5 MiB） | 4.34s / 135.1 MB/s / 6,108 req | 0.881s / 666.1 MB/s / 3,194 req | 0.441s / 1,332 MB/s / 629 req | 0.289s / 2,032 MB/s / 397 req |
| 256 MiB 内随机 64 KiB Range | 0.886ms / 74.0 MB/s / 1 req | 0.843ms / 77.8 MB/s / 1 req | 0.848ms / 77.3 MB/s / 1 req | 0.898ms / 73.0 MB/s / 1 req |
| 随机 128 个小文件冷读（8 worker） | 29.5ms / 113.6 MB/s / 252 req | 210.9ms / 15.9 MB/s / 266 req | 32.7ms / 102.4 MB/s / 91 req | 13.2ms / 253.7 MB/s / 24 req |

结论：

- **上传**：单对象 `.rmopk`/`.tar` 明显优于目录型（请求约 1/44，耗时约 1/5）。
- **大文件与单次 Range**：四种形态都是单次 GET/Range，本机热缓存下吞吐/延迟基本一致（顺序约 2.7 GB/s，64 KiB Range 约 0.85–0.90ms）。
- **全部文件冷启动**：`PackZstdAuto` 最快（0.289s / 397 req / 2.03 GB/s），`PackStore` 0.441s / 629 req，`TarDirect` 0.881s / 3,194 req；`Directory` 因每个文件 HEAD+GET 达 6,108 req、4.34s，最慢。当前格式把分块表放进索引并自动选择块大小后，`PackZstdAuto` 冷读全部文件相比旧格式的 1.22s 降至 0.29s。
- **随机小文件冷读（128 个）**：`PackZstdAuto` 利用 256 KiB 对齐块预读 + 压缩后相邻小条目更密集，仅 24 req / 13.2ms；`PackStore` 91 req / 32.7ms；`Directory` 252 req / 29.5ms；`TarDirect` 每次冷索引都要 140 次扫描（266 req / 210.9ms）。
- **建议**：真实规模游戏放 S3 时优先单对象 `.rmopk`；追求读取延迟/低 CPU 用 `PackStore`，追求更少请求/更小包体用 `PackZstdAuto`。`.tar` 在索引已热时顺序/随机读取都不错，但冷启动扫描 header 的固定开销随大媒体占比增大；目录型对象适合小游戏或无法打包的已有目录，文件数多时上传和冷读请求数都最高。

---

## 5. 限制与注意事项

- `.rmopk` 为只读不可变容器；更新游戏需要重新打包并替换/重新上传，切换后旧会话会随缓存清理/下一次请求读取新包。
- 不支持加密包、嵌套 `.rmopk`、加密 7z（纯 Go 7z 读取器不支持密码，转换会报错）以及 `.rar`；其他格式请先用 7-Zip 等工具转为 zip/7z/tar 再执行 `rmo pack`。
- `.tar` 仅支持未压缩归档直接读取（不能直接随机读 `.tar.gz`/`.tar.zst`）；压缩 tar 请转为 `.rmopk`。`.zip` 直接读取仅支持 Store/Deflate 且不支持加密条目；加密 7z 无法直接读取。
- `zstd` 条目 Range 读取只解压目标分块（默认单块最多 256 KiB 原始数据，大条目自动使用 512 KiB 块），分块表在索引中，S3 上也不再有额外的分块头/表前缀请求；大媒体仍建议保持 store（默认策略已保证媒体不压缩）。
- 运行期不修改原游戏目录；托管在包内的 `save/` 会被忽略，云端存档仍保存在数据库。
- 从本地目录切换到压缩包后，“导入原目录存档”不可用；需要保留桌面存档时请在转换前导入。
- 网页端支持直接在“游戏管理”上传外部 zip/7z/tar（含 tar.gz/tgz/tar.zst/tar.bz2 等）压缩包创建游戏，服务端会转换为 `.rmopk` 并登记；上传使用分片断点续传（服务端保存偏移、支持主动取消、默认 24 小时过期），客户端先计算 SHA-256 并在完成时由服务端校验整个归档，支持网络中断/页面刷新/服务重启后继续未完成的上传；大小上限由 `-max-archive-upload-mb` 配置（默认 `4096` MiB），且不支持 `.rar` 与加密 7z。网页端也支持把 S3 目录型游戏与 S3 压缩包（tar/zip/7z）在线转换为 S3 单对象 `.rmopk`（原对象保留）。
- 分片上传会话与已接收偏移持久化在数据库表 `archive_upload_sessions` 中（临时文件位于 `<data>/archive-uploads/`），服务重启后会自动恢复未过期会话，启动时会清理未关联会话的遗留目录，周期清理任务会回收超过 24 小时的目录与会话；打包/转换任务状态仍保存在进程内存中，服务重启后需重新发起（已完成的存储切换结果保存在数据库）。
