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
| `game_pack_test.go` / `game_pack_bench_test.go` | 正确性测试与性能基准 |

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

读取时先通过存储后端读取文件最后 48 字节；S3 上只需要一次 Range GET（对象大小的提前获取通过缓存的 HEAD）。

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

- `count <= 1000000`，索引解压后不超过 256 MiB；解析前先按索引长度校验声明条目数（每条至少 41 字节）再分配内存，避免小体积畸形索引触发大分配，解压时同样使用有上限的流式读取，避免压缩炸弹。
- 路径读取后再次按安全规则校验；重复路径、越界偏移、`offset + compSize > indexOffset`、未知 method、`store` 条目 `compSize != size` 均视为损坏。
- 解析完成后按路径排序并建立查表；`List` 通过对有序路径做前缀二分查找得到直接子目录和文件，不额外存储目录树。
- 每个条目的内容 CRC32 用于生成 ETag（`W/"p-<crc>-<size>"`）；热读路径不会每个请求重新校验全文 CRC。

### 1.3 条目数据

- `store`（0）：直接存放原始字节，`compSize == size`。本地包直接 `ReadAt`/`io.SectionReader`，HTTP Range 直接按偏移读取，零解压、零额外内存。
- `zstd`（1）：使用 zstd 帧压缩该条目的完整内容。随机读取时解压该条目并从帧头丢弃到目标偏移（`Open(offset, length)`）；条目大小默认策略下有上限。
- 索引本身默认尝试 zstd 压缩（仅当比原始索引更小时采用，并在 flags 标记）。

### 1.4 缓存与失效

- 本地包索引缓存键包含：绝对路径 + 文件大小 + mtime 纳秒；替换同路径的 `.rmopk` 会立即重新读取索引。
- S3 包索引/小文件解码缓存默认使用现有 `S3CacheTTLMinutes`（默认 5 分钟）；`刷新信息`、存储切换、上传成功会清理运行时缓存。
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
  - 首次访问读取尾部（Range）和索引（Range），之后命中内存 LRU；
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
| LocalDir | 18,198 | 1813 MB/s |
| PackStore | 16,133 | 2045 MB/s |
| PackZstdAuto | 33,851 | 975 MB/s |
| PackZstdAll | 35,597 | 927 MB/s |
| ZipStore | 15,244 | 2165 MB/s |
| ZipDeflate | 16,722 | 1973 MB/s |
| Tar | 3,992 | 8266 MB/s |

> TAR 行使用基准内自定义的偏移 `ReadAt` 适配器（单次分配），与通用存储层打开文件/包装读取的路径略有差异；主要看同一层级内的相对趋势。

| 大媒体 4MiB 顺序读取 | ns/op | 吞吐 |
| --- | ---: | ---: |
| LocalDir | 1,600,492 | 2621 MB/s |
| PackStore | 1,432,686 | 2928 MB/s |
| PackZstdAuto | 1,643,279 | 2552 MB/s |
| PackZstdAll | 2,752,747 | 1524 MB/s |
| ZipStore | 1,936,440 | 2166 MB/s |
| ZipDeflate | 1,813,027 | 2313 MB/s |
| Tar | 715,276 | 5864 MB/s |

| 大媒体 64KB 随机 Range 读取 | ns/op | 吞吐 |
| --- | ---: | ---: |
| LocalDir | 24,560 | 2668 MB/s |
| PackStore | 21,341 | 3071 MB/s |
| PackZstdAuto | 21,413 | 3061 MB/s |
| PackZstdAll | 1,031,919 | 63.5 MB/s |
| ZipStore | 165,327 | 396 MB/s |
| ZipDeflate | 173,081 | 379 MB/s |
| Tar | 6,999 | 9364 MB/s |

### 4.2 结论

1. **只减文件数时优先 `PackStore`（`-compress none` 或 auto 且媒体占绝大多数）**：读取性能与本地目录相当甚至略好（少一次目录项解析），Range 与本地文件同为直接读取，CPU 开销最低。
2. **文本压缩用 auto 足够**：压缩小文本会让单次读取比 store 慢约 2 倍（需要解压帧），但文件数/包体略小；实际游戏体积主要是图片/音频，auto 对媒体不压缩，因此整体包体通常接近原大小（本基准 6.5MB 中媒体占 6MB，auto 仅减少 2.6%）。
3. **不要对媒体强制 `all` 压缩**：4MiB 随机媒体压缩几乎无收益（甚至略膨胀），但会令 Range 读取从约 21µs 变成约 1ms（每次要从条目头解压丢弃），吞吐从 3GB/s 降到 63MB/s。因此默认策略只压缩文本，且限制大小。
4. **自定义格式 vs ZIP/TAR**：三者随机读取大媒体都不差；自定义格式的优势是单个索引文件同时服务本地和 S3（S3 上一个对象即可，不需要列举/上传几千个对象）、条目级 CRC/ETag、可跳过桌面存档目录以及自动剥离包装目录。TAR 无压缩时性能很好且标准工具可读，但不能像 `.rmopk` 那样按条目选择 zstd，也没有单文件 S3 索引语义。
5. **整包 tar+zstd 不适用于运行期**：连续 zstd 流需要从头解压才能访问中间文件，任何随机资源请求都会变得极慢；本格式按条目压缩，正是为了避免这个问题。
6. **S3**：单对象 `.rmopk` 把对象数从几千降到 1 个；第一次访问需要 3 次 Range GET（HEAD/尾部/索引），随后索引与热点小文件命中内存缓存，大媒体每次一个 Range GET。性能主要受对象存储网络延迟影响，与包内格式基本无关；媒体条目保持 store 可以避免每次 Range 都解压大条目。

---

## 5. 限制与注意事项

- `.rmopk` 为只读不可变容器；更新游戏需要重新打包并替换/重新上传，切换后旧会话会随缓存清理/下一次请求读取新包。
- 不支持加密包、嵌套 `.rmopk`、加密 7z（纯 Go 7z 读取器不支持密码，转换会报错）以及 `.rar`；其他格式请先用 7-Zip 等工具转为 zip/7z/tar 再执行 `rmo pack`。
- `zstd` 条目 Range 读取需要从条目帧头解压并跳过前缀；大文件建议保持 store（默认策略已保证媒体不压缩）。
- 运行期不修改原游戏目录；托管在包内的 `save/` 会被忽略，云端存档仍保存在数据库。
- 从本地目录切换到压缩包后，“导入原目录存档”不可用；需要保留桌面存档时请在转换前导入。
- 网页端暂不支持把已上传的 S3 目录型游戏直接合并为 S3 单对象包，也不支持直接从网页上传一个外部 zip/7z 文件创建游戏；这类场景可用 `rmo pack` 生成 `.rmopk` 后放入游戏库目录扫描登记。
- 网页端转换任务/上传任务状态保存在进程内存中，服务重启后需要重新发起；已完成的切换结果保存在数据库。
