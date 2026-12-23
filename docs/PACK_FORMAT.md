# RMO 自定义游戏压缩包格式（`.rmopk`）

本文档说明自定义 `.rmopk` 包格式的二进制布局、打包规则、转换方式、网页管理端操作、S3 单对象存储方式以及不同方案的性能对比。

目标只有一个：**把成百上千个游戏文件合并为单个文件**，同时保持运行期按文件随机读取（包括 HTTP Range），不要求把整个包解压到磁盘或内存。PNG、OGG、M4A 等媒体本身已压缩，因此默认不会对它们做压缩。

相关实现文件：

| 文件 | 作用 |
| --- | --- |
| `game_pack_format.go` | 包格式常量、索引/尾部编解码、`packWriter` |
| `game_pack.go` | `packSource`（本地/S3 Range）、`packGameFS`、索引与解码缓存 |
| `pack_build.go` | 目录/zip/7z/tar/tar.gz/tar.zst/tar.bz2 转 `.rmopk`，跳过规则与包装目录剥离 |
| `pack_convert.go` | 管理端“转换为压缩包”后台任务 |
| `pack_cli.go` | `rmo pack` 离线命令 |
| `game_pack_test.go` / `game_pack_bench_test.go` | 正确性测试与本地性能基准 |
| `s3_pack_bench_test.go` | 真实 S3（Garage / SeaweedFS）目录 vs 单对象包性能基准 |

---

## 1. 二进制布局

所有整数均为小端序（little-endian）。路径为 `/` 分隔的 UTF-8 相对路径，禁止绝对路径、`..`、反斜杠和 NUL。

```
偏移 0                     8 字节魔数 "RMOPACK1"
偏移 8 .. indexOffset      条目数据区（每个条目 store 或 zstd 压缩）
indexOffset .. footer      索引区（可选用 zstd 压缩）
最后 48 字节               尾部（footer）
```

### 1.1 尾部（48 字节）

| 偏移 | 类型 | 字段 | 说明 |
| --- | --- | --- | --- |
| 0 | `[8]byte` | magic | 固定 `"RMOPKEND"` |
| 8 | `uint32` | version | 当前为 `1` |
| 12 | `uint32` | flags | bit0：索引区使用 zstd 压缩 |
| 16 | `uint64` | indexOffset | 索引区起始偏移 |
| 24 | `uint64` | indexSize | 索引区实际存储字节数 |
| 32 | `uint64` | indexRawSize | 解压后的索引字节数 |
| 40 | `uint32` | indexCRC32 | 索引区存储字节的 IEEE CRC32 |
| 44 | `uint32` | reserved | 保留为 0 |

读取时先通过存储后端读取文件最后 48 字节（S3 上为一次 Range GET，对象大小通过缓存的 HEAD 获取），随后按索引区大小分块读取索引。

### 1.2 索引区

索引未压缩时的布局：

```
uint32 count
重复 count 次：
    uint16 nameLen
    [nameLen]byte name
    uint8  method        // 0 = store，1 = zstd
    uint8  reserved      // 0
    uint64 offset        // 数据区中的起始偏移（从文件头开始计）
    uint64 compSize      // 数据区中实际占用字节数
    uint64 size          // 解压后字节数
    uint32 crc32         // 解压后内容的 IEEE CRC32
    int64  modTime       // Unix 秒
```

约束与校验：

- `count <= 1000000`，索引解压后不超过 256 MiB；解析前先按索引长度校验声明条目数（每条至少 41 字节）再分配内存，避免小体积畸形索引触发大分配。
- **分块/流式解析**：索引区通过 `packChunkReader` 按固定 1 MiB 分块 Range 读取（本地包为 `SectionReader`，S3 为多次 1 MiB Range GET），经 64 KiB 缓冲流式解压（如启用）并逐条解析；全过程中不保存完整的压缩索引字节或解压索引字节，只保留解析后的条目表（路径字符串 + 定长条目结构）。CRC32 在流式读取存储字节时同步计算，解析结束后校验长度和 CRC。查表与列目录直接对有序条目做二分查找，不再维护额外的 `map`/名称数组副本。
- 路径读取后再次按安全规则校验；重复路径、越界偏移、`offset + compSize > indexOffset`、未知 method、`store` 条目 `compSize != size` 均视为损坏。
- 解析完成后按路径排序并建立查表；`List` 通过对有序路径做前缀二分查找得到直接子目录和文件，不额外存储目录树。
- 每个条目的内容 CRC32 用于生成 ETag（`W/"p-<crc>-<size>"`）；热读路径不会每个请求重新校验全文 CRC。

### 1.3 条目数据

- `store`（0）：直接存放原始字节，`compSize == size`。本地包直接 `ReadAt`/`io.SectionReader`，HTTP Range 直接按偏移读取，零解压、零额外内存。
- `zstd`（1）：使用 zstd 帧压缩该条目的完整内容。随机读取时解压该条目并从帧头丢弃到目标偏移（`Open(offset, length)`）；条目大小默认策略下有上限。
- 索引本身默认尝试 zstd 压缩（仅当比原始索引更小时采用，并在 flags 标记）。

### 1.4 缓存与失效

- 本地包索引缓存键包含：绝对路径 + 文件大小 + mtime 纳秒；替换同路径的 `.rmopk` 会立即重新读取索引。
- 索引缓存保存的是解析后的条目表（按 `rawSize` 计入 LRU 预算，总预算 256 MiB），不是整个原始索引字节。S3 包索引/小文件解码缓存默认使用现有 `S3CacheTTLMinutes`（默认 5 分钟）；`刷新信息`、存储切换、上传成功会清理运行时缓存。
- S3 小文件（不超过 S3 单条缓存上限且未被单次读取上限截断）会把解压后的内容放入 LRU 缓存；大媒体不缓存，按 Range 读取。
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

- `auto`（默认）：只对文本类扩展名且 `0 < size <= 16 MiB` 的条目做 zstd，例如 `.json`、`.js`、`.mjs`、`.html`、`.css`、`.xml`、`.svg`、`.txt`、`.csv`、`.map`、`.yml`、`.ini`、`.plist`、`.tmx` 等。PNG/JPG/OGG/M4A/字体等直接 store。
- `none`：所有条目 store。只减少文件数量、零解压开销时使用。
- `all`：所有 `<= 64 MiB` 的条目都尝试 zstd。
- 压缩后的索引通常较小，会自动选择是否压缩索引。

### 2.4 校验与原子写入

- 先写入同目录隐藏临时文件 `.rmopk-*.tmp`，写完索引和尾部后 `fsync`。
- 写完后用 `packGameFS` + `detectGameFS` 验证包内确实存在可识别的 MV/MZ 游戏（`index.html` + 核心脚本）；
- 验证通过后再原子重命名为目标 `.rmopk`；任一步失败删除临时文件，不覆盖已有输出（除非显式 `-force`）。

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

# 只减文件数、不压缩；或强制全部压缩
rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk -compress none
rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk -compress all

# 覆盖已有输出
rmo pack -src /srv/games/MyGame -out /srv/games/MyGame.rmopk -force
```

不指定 `-out` 时：目录输出为 `<dir>.rmopk`；压缩包去掉已知扩展名后加 `.rmopk`。命令结束时输出文件数、原始字节、包体字节、压缩比例、引擎与包内 Web 根目录。

### 3.2 管理端网页转换已有游戏

在 **游戏管理 / 游戏详情 → 管理员信息** 中，本地目录游戏会出现 **“转换为压缩包”**：

1. 服务端异步遍历游戏原目录（跳过规则同上），打包到 `-pack-dir`（默认 `<数据目录>/packs/<游戏 key>.rmopk`）。
2. 界面每秒轮询 `GET /api/v1/admin/games/{id}/pack` 显示已处理文件数/字节和进度；`POST /api/v1/admin/games/{id}/pack` 启动任务。
3. 成功后在一个数据库事务里把游戏切换为 `storage_kind=pack`，写入 `root_path`（包路径）、`web_prefix`（包内 web 根）和展示用 `web_root`（`<包>!/<web 前缀>`）；记录审计 `game_pack`。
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
  - 首次访问读取头部/尾部（Range），再以 1 MiB 分块 Range 流式读取并解析索引，之后命中内存 LRU；
  - `store` 条目直接用 Range 读取目标区间；
  - `zstd` 条目按需拉取整段压缩数据并解压到目标区间；
  - 小文件（默认不超过 `S3CacheEntryMB` 和单次读取上限）填入解码缓存，重复请求和条件请求不再访问 S3；大媒体每次按 Range 请求。
- 注意：S3 上目录型游戏与单对象包是不同存储形态；网页端暂时只支持把**本地目录**转换为本地包，再上传 S3（S3 目录型游戏暂不直接合并为单对象包）。

---

## 4. 性能对比

### 4.1 测试环境与方法

- 机器：12th Gen Intel Core i5-12500，Linux amd64，Go 1.26。
- 数据（`game_pack_bench_test.go`）：
  - 小型 JSON 约 33 KB（`www/data/Actors.json`，可压缩文本）
  - 大型媒体 4 MiB 不可压缩随机字节（模拟 PNG/OGG，`www/img/pics/bg.png`）
  - 其余 JS/CSS/JSON/图标/音频共 10 个文件，总计 6,496,226 字节
- 每种格式均从热缓存的临时目录读取；基准命令：

```bash
go test -run '^$' -bench 'BenchmarkPack' -benchmem -benchtime=100ms -count=1 .
```

- 对比方案：本地目录、`.rmopk` store、`.rmopk` zstd auto、`.rmopk` zstd all、ZIP store、ZIP deflate、未压缩 TAR。
- 基准结果（`ns/op` 与吞吐，数值越小/越大越好）：

| 小 JSON 读取 ~33KB | ns/op | 吞吐 |
| --- | ---: | ---: |
| LocalDir | 16,980 | 1943 MB/s |
| PackStore | 15,634 | 2111 MB/s |
| PackZstdAuto | 33,594 | 982 MB/s |
| PackZstdAll | 33,411 | 988 MB/s |
| ZipStore | 14,024 | 2353 MB/s |
| ZipDeflate | 16,258 | 2030 MB/s |
| Tar | 3,962 | 8329 MB/s |

> TAR 行使用基准内自定义的偏移 `ReadAt` 适配器（单次分配），与通用存储层打开文件/包装读取的路径略有差异；主要看同一层级内的相对趋势。

| 大媒体 4MiB 顺序读取 | ns/op | 吞吐 |
| --- | ---: | ---: |
| LocalDir | 1,964,126 | 2135 MB/s |
| PackStore | 1,646,284 | 2548 MB/s |
| PackZstdAuto | 1,816,443 | 2309 MB/s |
| PackZstdAll | 2,806,375 | 1495 MB/s |
| ZipStore | 1,742,947 | 2406 MB/s |
| ZipDeflate | 2,021,124 | 2075 MB/s |
| Tar | 753,765 | 5564 MB/s |

| 大媒体 64KB 随机 Range 读取 | ns/op | 吞吐 |
| --- | ---: | ---: |
| LocalDir | 24,479 | 2677 MB/s |
| PackStore | 21,303 | 3076 MB/s |
| PackZstdAuto | 22,615 | 2898 MB/s |
| PackZstdAll | 1,018,673 | 64.3 MB/s |
| ZipStore | 177,310 | 370 MB/s |
| ZipDeflate | 238,552 | 275 MB/s |
| Tar | 6,565 | 9982 MB/s |

以上数值为本轮复测（100ms 短基准，存在运行间波动，主要看趋势）。`PackZstdAuto` 对大媒体不压缩，因此该列与 `PackZstdAll` 的差距体现了“不要强制压缩媒体”的结论。

#### 索引冷加载：流式分块 vs 一次性读入内存

基准 `BenchmarkPackIndexColdLoad` 使用 20,000 条目、索引经 zstd 压缩后 516,518 字节的包，每次从磁盘重新加载索引：

| 索引加载方式 | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| StreamingChunked（1MiB 分块 + 流式解压解析） | 4,415,582 | 7,002,460 | 60,078 |
| FullBuffer（旧方式：整段读入再解压再解析） | 5,265,720 | 10,576,372 | 60,114 |

流式路径在该样本上约有 16% 时间和 34% 分配字节优势，但更重要的是：它不再随索引大小额外分配整段压缩索引和整段解压索引内存，而是固定 1 MiB 分块缓冲 + 64 KiB 缓冲，只保留条目表；索引越大（尤其是数百万条目或 S3 上需分块 Range 拉取时）优势越明显。20,000 条目的索引热读取本身与之无关（运行期命中解析后的条目缓存）。

### 4.2 结论

1. **只减文件数时优先 `PackStore`（`-compress none` 或 auto 且媒体占绝大多数）**：读取性能与本地目录相当甚至略好（少一次目录项解析），Range 与本地文件同为直接读取，CPU 开销最低。
2. **文本压缩用 auto 足够**：压缩小文本会让单次读取比 store 慢约 2 倍（需要解压帧），但文件数/包体略小；实际游戏体积主要是图片/音频，auto 对媒体不压缩，因此整体包体通常接近原大小（本基准 6.5MB 中媒体占 6MB，auto 仅减少 2.6%）。
3. **不要对媒体强制 `all` 压缩**：4MiB 随机媒体压缩几乎无收益（甚至略膨胀），但会令 Range 读取从约 21µs 变成约 1ms（每次要从条目头解压丢弃），吞吐从 3GB/s 降到 63MB/s。因此默认策略只压缩文本，且限制大小。
4. **自定义格式 vs ZIP/TAR**：三者随机读取大媒体都不差；自定义格式的优势是单个索引文件同时服务本地和 S3（S3 上一个对象即可，不需要列举/上传几千个对象）、条目级 CRC/ETag、可跳过桌面存档目录以及自动剥离包装目录。TAR 无压缩时性能很好且标准工具可读，但不能像 `.rmopk` 那样按条目选择 zstd，也没有单文件 S3 索引语义。
5. **整包 tar+zstd 不适用于运行期**：连续 zstd 流需要从头解压才能访问中间文件，任何随机资源请求都会变得极慢；本格式按条目压缩，正是为了避免这个问题。
6. **S3**：单对象 `.rmopk` 把对象数从几千降到 1 个；第一次访问需要 HEAD 与头部/尾部的少量 Range GET，再按索引大小分成若干 1 MiB Range GET 流式解析，随后索引与热点小文件命中内存缓存，大媒体每次一个 Range GET。分块读取避免单个几百 MiB 的索引响应导致瞬时内存峰值，代价是大索引首次访问会多几次顺序 Range 请求。性能主要受对象存储网络延迟影响，与包内格式基本无关；媒体条目保持 store 可以避免每次 Range 都解压大条目。

---


### 4.3 真实 S3 性能对比（Garage / SeaweedFS）

基准文件：`s3_pack_bench_test.go`，通过现有 `RMO_TEST_S3_*` 环境变量指向真实 S3 服务；测试会在唯一前缀下上传同一份合成游戏（110 个文件：约 33KB JSON、4MiB 不可压缩 PNG、2MiB OGG、100 个约 450 字节的小 JSON）：
- **Directory**：S3 目录型游戏，110 个独立对象，走现有 `s3GameFS`；
- **PackZstdAuto / PackStore**：单个 `.rmopk` 对象，分别用默认 auto 压缩和 `-compress none`，走 `packGameFS`。

直接测存储层（不含浏览器/管理器 HTTP 开销），本机 HTTP 连接：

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

#### 结论与建议

1. **SeaweedFS / 低延迟 Range 的 S3 兼容服务**：单对象 `.rmopk` 在文件数多、小文件多时更优，减少 HEAD/索引请求；建议默认 `auto` 或 `none`，大媒体保持 store。
2. **Garage（小 Range GET 延迟较高）**：单对象包会放大小文件读取延迟；本地包仍是最快选择。若必须用 S3，建议把多个小文件合并/预取（例如按 1MiB 数据块在客户端缓存，或把 S3 包缓存块大小调到覆盖相邻小文件）后再评估，或继续使用目录型 S3 存储。
3. 并发冷启动时索引加载已用 `flightGroup` 合并：100 文件并发冷读从 164 次 S3 请求降到 104 次（索引只读一次），小文件解码缓存也用 flight 合并同文件并发读取。
4. 所有数值为本地回环网络、热进程基准，只用于相对比较；公网/真实延迟会放大请求次数差异，Garage 的 Range 延迟特征也会随版本/配置变化。

---

## 5. 限制与注意事项

- `.rmopk` 为只读不可变容器；更新游戏需要重新打包并替换/重新上传，切换后旧会话会随缓存清理/下一次请求读取新包。
- 不支持加密包、嵌套 `.rmopk`、加密 7z（纯 Go 7z 读取器不支持密码，转换会报错）以及 `.rar`；其他格式请先用 7-Zip 等工具转为 zip/7z/tar 再执行 `rmo pack`。
- `zstd` 条目 Range 读取需要从条目帧头解压并跳过前缀；大文件建议保持 store（默认策略已保证媒体不压缩）。
- 运行期不修改原游戏目录；托管在包内的 `save/` 会被忽略，云端存档仍保存在数据库。
- 从本地目录切换到压缩包后，“导入原目录存档”不可用；需要保留桌面存档时请在转换前导入。
- 网页端暂不支持把已上传的 S3 目录型游戏直接合并为 S3 单对象包，也不支持直接从网页上传一个外部 zip/7z 文件创建游戏；这类场景可用 `rmo pack` 生成 `.rmopk` 后放入游戏库目录扫描登记。
- 网页端转换任务/上传任务状态保存在进程内存中，服务重启后需要重新发起；已完成的切换结果保存在数据库。
