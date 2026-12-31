// Package apidoc is the single source of truth for the documented HTTP API.
// It renders docs/openapi.json and docs/api.md; tests in internal/app validate
// every operation against the live router so the spec cannot drift from code.
package apidoc

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type Operation struct {
	Method  string
	Path    string
	Summary string
	Tag     string
	// Security is "public", "session" (manager cookie or personal access
	// token) or "runtime" (per-game runtime cookie).
	Security string
	// Admin marks operations that additionally require an administrator role.
	Admin bool
}

const (
	TagAccount     = "系统与账号"
	TagGames       = "游戏库与详情"
	TagSaves       = "存档与快照"
	TagCollections = "游戏清单"
	TagAdmin       = "管理端：用户与站点"
	TagAdminGames  = "管理端：游戏、扫描与任务"
	TagAdminStore  = "管理端：存储、备份与运维"
	TagRuntime     = "运行时 API"
)

const (
	SecPublic  = "public"
	SecSession = "session"
	SecRuntime = "runtime"
)

var tagOrder = []string{
	TagAccount,
	TagGames,
	TagSaves,
	TagCollections,
	TagAdmin,
	TagAdminGames,
	TagAdminStore,
	TagRuntime,
}

// Operations is the documented API surface. Keep it grouped by tag and run
// `go run ./scripts/gen-openapi` after editing.
var Operations = buildOperations()

func op(method, path, summary, tag, sec string) Operation {
	return Operation{Method: method, Path: path, Summary: summary, Tag: tag, Security: sec}
}

func admin(method, path, summary, tag string) Operation {
	return Operation{Method: method, Path: path, Summary: summary, Tag: tag, Security: SecSession, Admin: true}
}

func ops(pairs [][3]string, tag, sec string) []Operation {
	out := make([]Operation, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, op(p[0], p[1], p[2], tag, sec))
	}
	return out
}

// triple maps (method, path, summary) rows.
func buildOperations() []Operation {
	var all []Operation
	add := func(items ...[]Operation) {
		for _, item := range items {
			all = append(all, item...)
		}
	}
	add(
		ops([][3]string{
			{"GET", "/api/v1/status", "初始化/登录页状态：`needs_setup`、当前用户、是否开放注册、是否需邀请码、密码最小长度、`version`、`commit`、`build_time`"},
			{"POST", "/api/v1/setup", "首次初始化管理员（仅当尚无用户时可用）"},
			{"POST", "/api/v1/login", "密码登录；启用 TOTP 时返回 `{totp_required: true, challenge}` 而不设置会话 Cookie"},
			{"POST", "/api/v1/login/totp", "提交 TOTP 验证码或一次性恢复码完成登录"},
			{"POST", "/api/v1/register", "开放注册（受配置、邀请码与频率限制控制）"},
		}, TagAccount, SecPublic),
		ops([][3]string{
			{"POST", "/api/v1/logout", "退出当前管理器会话"},
			{"GET", "/api/v1/me", "当前用户信息"},
			{"GET", "/api/v1/me/profile", "读取当前用户资料"},
			{"PATCH", "/api/v1/me/profile", "更新当前用户资料（简介、显示名称）"},
			{"POST", "/api/v1/me/password", "修改密码，并吊销其他管理器会话与全部游戏运行会话"},
			{"GET", "/api/v1/me/storage", "当前用户存储用量明细"},
			{"POST", "/api/v1/me/avatar", "上传当前用户头像（PNG/JPEG/GIF/WebP，≤1 MB）"},
			{"DELETE", "/api/v1/me/avatar", "移除当前用户头像"},
			{"GET", "/api/v1/me/sessions", "列出当前登录设备"},
			{"DELETE", "/api/v1/me/sessions/{id}", "注销指定登录设备（`{id}` 为会话公开 ID）"},
			{"GET", "/api/v1/me/tokens", "列出个人访问令牌"},
			{"POST", "/api/v1/me/tokens", "创建个人访问令牌（创建时返回一次完整令牌；`name`、`scopes`、`expires_in_days`）"},
			{"DELETE", "/api/v1/me/tokens/{id}", "撤销自己的访问令牌"},
			{"POST", "/api/v1/me/totp/setup", "生成 TOTP 密钥与恢复码（尚未启用）"},
			{"POST", "/api/v1/me/totp/enable", "校验验证码后启用 TOTP"},
			{"POST", "/api/v1/me/totp/disable", "校验当前密码后关闭 TOTP"},
			{"GET", "/api/v1/stats/playtime", "当前用户按天游玩统计（`days` 参数，含个人成就 `achievements`）"},
			{"GET", "/api/v1/me/achievements", "当前用户个人成就评估结果（`id`、`progress`、`target`、`unit`、`unlocked`、`unlocked_at`）"},
			{"GET", "/api/v1/announcements", "当前有效的站点公告（最多 5 条）"},
			{"GET", "/api/v1/users/{id}/profile", "查看用户资料：简介、游玩统计、成就、游玩过的游戏与评价"},
			{"GET", "/api/v1/users/{id}/avatar", "读取用户头像"},
		}, TagAccount, SecSession),
		ops([][3]string{
			{"GET", "/api/v1/games", "当前用户可见的游戏列表（含收藏、游玩时长、存档数、评分聚合等）"},
			{"GET", "/api/v1/games/{id}", "游戏详情（普通用户不会返回 `root_path` / `web_root`）"},
			{"PATCH", "/api/v1/games/{id}", "管理员编辑游戏信息（名称、简介、标签、本地化标签、启用状态等）"},
			{"POST", "/api/v1/games/{id}/favorite", "切换收藏状态，返回 `{favorite}`"},
			{"PUT", "/api/v1/games/{id}/progress", "设置个人游玩/通关状态：`{status}` 可为 `want` / `playing` / `completed` / `dropped` 或空字符串清除"},
			{"POST", "/api/v1/games/{id}/progress", "同 PUT，设置个人游玩/通关状态"},
			{"GET", "/api/v1/games/{id}/gallery/{imageId}", "读取游戏截图原图（需游戏访问权限）"},
			{"GET", "/api/v1/games/{id}/icon", "游戏图标：优先自定义封面，其次游戏目录图标；支持 ETag / 304"},
			{"POST", "/api/v1/games/{id}/review", "创建/更新当前用户对游戏的评分评价"},
			{"PUT", "/api/v1/games/{id}/review", "创建/更新当前用户对游戏的评分评价"},
			{"DELETE", "/api/v1/games/{id}/review", "删除当前用户对游戏的评分评价"},
			{"GET", "/api/v1/games/{id}/reviews", "评价列表与统计"},
			{"DELETE", "/api/v1/games/{id}/reviews/{userId}", "管理员删除指定用户的评价"},
			{"GET", "/api/v1/games/{id}/dlsite", "读取游戏保存的 DLsite 来源页面"},
			{"GET", "/api/v1/games/{id}/dlsite/image", "代理读取 DLsite 图片（`url` 查询参数）"},
			{"POST", "/launch/{id}", "生成一次性启动票据并跳转（或重定向）到游戏源"},
		}, TagGames, SecSession),
		ops([][3]string{
			{"GET", "/api/v1/games/{id}/storage", "读取当前用户在该游戏的插件存储条目与限制"},
			{"GET", "/api/v1/games/{id}/storage/export", "导出插件存储 JSON"},
			{"POST", "/api/v1/games/{id}/storage/import", "从导出 JSON 导入插件存储"},
			{"GET", "/api/v1/games/{id}/storage/history", "查看插件存储历史（`key`、`limit` 参数）"},
			{"POST", "/api/v1/games/{id}/storage/history/{historyId}/restore", "恢复指定插件存储历史版本"},
		}, TagGames, SecSession),
		ops([][3]string{
			{"GET", "/api/v1/collections", "列出当前用户的游戏清单"},
			{"POST", "/api/v1/collections", "创建游戏清单"},
			{"GET", "/api/v1/collections/public", "列出公开游戏清单"},
			{"GET", "/api/v1/collections/{id}", "查看游戏清单"},
			{"PATCH", "/api/v1/collections/{id}", "修改游戏清单名称、简介或公开状态"},
			{"PUT", "/api/v1/collections/{id}", "修改游戏清单名称、简介或公开状态"},
			{"DELETE", "/api/v1/collections/{id}", "删除游戏清单"},
			{"PUT", "/api/v1/collections/{id}/games/{gid}", "将游戏加入游戏清单"},
			{"POST", "/api/v1/collections/{id}/games/{gid}", "将游戏加入游戏清单"},
			{"DELETE", "/api/v1/collections/{id}/games/{gid}", "将游戏移出游戏清单"},
		}, TagCollections, SecSession),
		ops([][3]string{
			{"GET", "/api/v1/games/{id}/saves", "列出当前用户存档"},
			{"POST", "/api/v1/games/{id}/saves", "上传 zip 导入存档（受单文件与 128 MiB 总大小上限约束）"},
			{"PUT", "/api/v1/games/{id}/saves/file", "按 `name`、`base_version` 查询参数写入单个存档"},
			{"POST", "/api/v1/games/{id}/saves/file", "按 `name`、`base_version` 查询参数写入单个存档"},
			{"GET", "/api/v1/games/{id}/saves/export", "按 `ids` 导出指定存档为 zip"},
			{"POST", "/api/v1/games/{id}/saves/batch-delete", "批量删除存档"},
			{"DELETE", "/api/v1/games/{id}/saves/{sid}", "软删除单个存档（保留历史版本）"},
			{"GET", "/api/v1/games/{id}/saves/{sid}/inspect", "解码查看存档内容（JsonEx 返回结构化 `document`，否则只读文本/十六进制预览）"},
			{"POST", "/api/v1/games/{id}/saves/{sid}/edit", "轻量编辑 JsonEx 存档标量字段（`{path, value, version}`，版本不匹配返回 409）"},
			{"PATCH", "/api/v1/games/{id}/saves/{sid}/edit", "同 POST，轻量编辑 JsonEx 存档标量字段"},
			{"GET", "/api/v1/games/{id}/saves/{sid}/download", "下载当前存档内容"},
			{"GET", "/api/v1/games/{id}/saves/{sid}/revisions", "历史版本列表"},
			{"GET", "/api/v1/games/{id}/saves/{sid}/revisions/{version}/download", "下载指定历史版本"},
			{"POST", "/api/v1/games/{id}/saves/{sid}/restore", "恢复指定历史版本（`{version}`），生成新版本号"},
			{"GET", "/api/v1/games/{id}/saves/{sid}/diff", "对比两个历史版本（`from`、`to` 参数）"},
			{"GET", "/api/v1/games/{id}/snapshots", "列出快照"},
			{"POST", "/api/v1/games/{id}/snapshots", "创建整包快照（`{name?, note?}`）"},
			{"POST", "/api/v1/games/{id}/snapshots/import", "上传快照 zip 导入（multipart：`file`、可选 `name`/`note`）"},
			{"POST", "/api/v1/games/{id}/snapshots/batch-delete", "批量删除快照（锁定快照需 `force`）"},
			{"GET", "/api/v1/games/{id}/snapshots/diff", "对比两个快照（`from`、`to` 参数）"},
			{"PATCH", "/api/v1/games/{id}/snapshots/{sid}", "修改快照名称/备注/锁定"},
			{"DELETE", "/api/v1/games/{id}/snapshots/{sid}", "删除快照（锁定快照需 `force=1`）"},
			{"POST", "/api/v1/games/{id}/snapshots/{sid}/restore", "回滚到快照"},
			{"GET", "/api/v1/games/{id}/snapshots/{sid}/files", "列出快照内存档文件"},
			{"GET", "/api/v1/games/{id}/snapshots/{sid}/file", "下载快照内单个存档文件（`name` 查询参数）"},
			{"POST", "/api/v1/games/{id}/snapshots/{sid}/restore-file", "单独恢复快照内某个存档文件"},
			{"GET", "/api/v1/games/{id}/snapshots/{sid}/download", "下载整包快照 zip"},
		}, TagSaves, SecSession),
		// Admin: users & site
		adminOps(TagAdmin, [][3]string{
			{"GET", "/api/v1/admin/users", "用户列表"},
			{"POST", "/api/v1/admin/users", "新建用户"},
			{"POST", "/api/v1/admin/users/batch", "批量修改禁用状态/角色/配额"},
			{"POST", "/api/v1/admin/users/import", "CSV 文本批量导入用户（全量校验，失败不写入）"},
			{"PATCH", "/api/v1/admin/users/{id}", "修改角色、禁用、重置密码、重置 TOTP、配额"},
			{"DELETE", "/api/v1/admin/users/{id}", "删除用户"},
			{"POST", "/api/v1/admin/users/{id}/logout", "强制该用户所有设备下线"},
			{"GET", "/api/v1/admin/users/{id}/games", "指定用户的游戏存档概览"},
			{"GET", "/api/v1/admin/users/{id}/games/{gid}/saves", "管理员查看指定用户在某游戏的存档与快照"},
			{"POST", "/api/v1/admin/users/{id}/games/{gid}/saves/batch-delete", "管理员批量删除指定用户的存档"},
			{"GET", "/api/v1/admin/users/{id}/games/{gid}/saves/export", "管理员导出指定用户的存档 zip（`ids` 参数）"},
			{"DELETE", "/api/v1/admin/users/{id}/games/{gid}/saves/{sid}", "管理员删除指定用户的存档"},
			{"GET", "/api/v1/admin/users/{id}/games/{gid}/saves/{sid}/download", "管理员下载指定用户的存档内容"},
			{"GET", "/api/v1/admin/users/{id}/games/{gid}/saves/{sid}/revisions", "管理员查看指定用户存档的历史版本"},
			{"GET", "/api/v1/admin/users/{id}/games/{gid}/saves/{sid}/revisions/{version}/download", "管理员下载指定用户存档的历史版本"},
			{"POST", "/api/v1/admin/users/{id}/games/{gid}/saves/{sid}/restore", "管理员恢复指定用户存档的历史版本"},
			{"GET", "/api/v1/admin/users/{id}/games/{gid}/snapshots", "管理员列出指定用户的快照"},
			{"POST", "/api/v1/admin/users/{id}/games/{gid}/snapshots/batch-delete", "管理员批量删除指定用户的快照"},
			{"DELETE", "/api/v1/admin/users/{id}/games/{gid}/snapshots/{sid}", "管理员删除指定用户的快照"},
			{"POST", "/api/v1/admin/users/{id}/games/{gid}/snapshots/{sid}/restore", "管理员回滚指定用户的快照"},
			{"GET", "/api/v1/admin/users/{id}/games/{gid}/snapshots/{sid}/download", "管理员下载指定用户的整包快照 zip"},
			{"GET", "/api/v1/admin/groups", "用户分组列表"},
			{"POST", "/api/v1/admin/groups", "创建用户分组"},
			{"GET", "/api/v1/admin/groups/{id}", "读取用户分组"},
			{"PATCH", "/api/v1/admin/groups/{id}", "修改用户分组"},
			{"DELETE", "/api/v1/admin/groups/{id}", "删除用户分组"},
			{"PUT", "/api/v1/admin/groups/{id}/members", "替换分组成员"},
			{"GET", "/api/v1/admin/announcements", "站点公告列表（含停用）"},
			{"POST", "/api/v1/admin/announcements", "创建站点公告（级别 `info|success|warning|error`）"},
			{"PATCH", "/api/v1/admin/announcements/{id}", "修改站点公告"},
			{"DELETE", "/api/v1/admin/announcements/{id}", "删除站点公告"},
			{"GET", "/api/v1/admin/overview", "管理概览：计数、热门游戏、最近审计、备份状态"},
			{"GET", "/api/v1/admin/info", "服务/版本/存储配置信息"},
			{"GET", "/api/v1/admin/audit", "审计日志（`limit`、`before_id` 分页，最新 5000 条内）"},
			{"GET", "/api/v1/admin/events/stream", "合并审计日志与游戏运行诊断的事件流（来源/游戏/用户/关键词筛选与游标分页）"},
			{"GET", "/api/v1/admin/tasks", "管理后台任务中心列表（`kind`、`status`、`limit`）"},
			{"POST", "/api/v1/admin/tasks/{id}", "取消后台任务（`{kind}:{taskId}`）"},
			{"DELETE", "/api/v1/admin/tasks/{id}", "清理后台任务记录（`{kind}:{taskId}`）"},
			{"GET", "/api/v1/admin/stats/playtime", "全站按天游玩统计"},
		}),
		// Admin: games, scans, jobs
		adminOps(TagAdminGames, [][3]string{
			{"GET", "/api/v1/admin/games/query", "服务端分页/筛选/排序的游戏表格（`q`、`access`、`engine`、`storage`、`status`、`health`、`tag`、`sort`、`order`、`page`、`page_size`）"},
			{"POST", "/api/v1/admin/games", "登记本地/SMB/S3 游戏目录"},
			{"POST", "/api/v1/admin/games/batch", "批量更新存档上限、禁用开关、内容检查等"},
			{"DELETE", "/api/v1/admin/games/{id}", "默认软删除到回收站；`delete_files=1` 或 `purge=1` 时彻底删除"},
			{"GET", "/api/v1/admin/games/trash", "回收站列表"},
			{"POST", "/api/v1/admin/games/trash/batch", "回收站批量恢复/彻底删除"},
			{"POST", "/api/v1/admin/games/{id}/restore", "从回收站恢复游戏"},
			{"DELETE", "/api/v1/admin/games/{id}/purge", "彻底删除回收站中的游戏"},
			{"POST", "/api/v1/admin/games/{id}/refresh", "重新读取游戏元数据"},
			{"POST", "/api/v1/admin/games/{id}/cover", "上传自定义封面（multipart 字段 `cover` 或原始图片体，≤2 MB，PNG/JPEG/GIF/WebP）"},
			{"DELETE", "/api/v1/admin/games/{id}/cover", "移除自定义封面"},
			{"GET", "/api/v1/admin/games/{id}/access", "读取游戏访问权限（公开、受限、分组）"},
			{"PUT", "/api/v1/admin/games/{id}/access", "设置游戏访问权限"},
			{"GET", "/api/v1/admin/games/{id}/gallery", "游戏截图画廊列表"},
			{"POST", "/api/v1/admin/games/{id}/gallery", "上传截图（multipart `image`，可选 `caption`；也支持原始图片请求体）"},
			{"PATCH", "/api/v1/admin/games/{id}/gallery/{imageId}", "修改截图说明"},
			{"DELETE", "/api/v1/admin/games/{id}/gallery/{imageId}", "删除截图"},
			{"GET", "/api/v1/admin/games/{id}/compat", "读取运行配置与兼容性诊断聚合 `missing_modules`、`static_requires`"},
			{"PATCH", "/api/v1/admin/games/{id}/compat", "保存单游戏运行配置（禁用存档、作弊开关、快照上限等）"},
			{"GET", "/api/v1/admin/games/{id}/check-storage", "检查游戏存储可用性"},
			{"GET", "/api/v1/admin/games/{id}/health", "读取单游戏最近一次健康检查结果"},
			{"POST", "/api/v1/admin/games/{id}/health", "对单个游戏执行存储健康检查"},
			{"GET", "/api/v1/admin/games/{id}/stats", "查看该游戏统计"},
			{"GET", "/api/v1/admin/games/{id}/events", "运行诊断日志（`level`、`before_id`、`limit`）"},
			{"DELETE", "/api/v1/admin/games/{id}/events", "清空该游戏运行诊断日志"},
			{"GET", "/api/v1/admin/games/{id}/download", "下载游戏内容（zip 或 `.rmopk`；`format` 查询参数，`.rmopk` 支持 `compress`、`chunk_kb`、`level`、`dict_level`、`max_compress_mb`）"},
			{"GET", "/api/v1/admin/games/{id}/sources", "列出游戏的存储来源"},
			{"POST", "/api/v1/admin/games/{id}/sources", "添加游戏存储来源"},
			{"DELETE", "/api/v1/admin/games/{id}/sources/{sourceId}", "删除游戏存储来源"},
			{"POST", "/api/v1/admin/games/{id}/sources/{sourceId}/select", "切换游戏当前使用的存储来源"},
			{"GET", "/api/v1/admin/games/{id}/content", "查看内容版本、内容备份与当前游戏版本"},
			{"POST", "/api/v1/admin/games/{id}/content/check", "检查并记录游戏内容版本（基线/更新）"},
			{"POST", "/api/v1/admin/games/{id}/content/apply", "将最新内容版本应用为当前版本"},
			{"POST", "/api/v1/admin/games/{id}/content/rollback", "按内容备份 ID 回滚内容"},
			{"PATCH", "/api/v1/admin/games/{id}/content/versions/{versionId}", "修改内容版本备注/锁定"},
			{"DELETE", "/api/v1/admin/games/{id}/content/versions/{versionId}", "删除未锁定的内容版本"},
			{"DELETE", "/api/v1/admin/games/{id}/content/backups/{backupId}", "删除内容备份"},
			{"POST", "/api/v1/admin/games/{id}/replace-content", "替换游戏内容包"},
			{"POST", "/api/v1/admin/games/{id}/import-local-saves", "把原游戏目录 `save/` 中的桌面存档导入管理员云端存档"},
			{"POST", "/api/v1/admin/games/{id}/upload-s3", "上传游戏内容到 S3 并切换（任务启动）"},
			{"GET", "/api/v1/admin/games/{id}/upload-s3", "查询 S3 上传任务状态"},
			{"DELETE", "/api/v1/admin/games/{id}/upload-s3", "取消运行中的 S3 上传任务"},
			{"GET", "/api/v1/admin/games/{id}/pack", "查询 `.rmopk` 转换任务进度"},
			{"POST", "/api/v1/admin/games/{id}/pack", "启动 `.rmopk` 转换（`compress`、`chunk_kb`、`level`、`dict_level`、`max_compress_mb`、`source_id`）"},
			{"DELETE", "/api/v1/admin/games/{id}/pack", "取消运行中的打包任务"},
			{"GET", "/api/v1/admin/pack/jobs", "最近打包任务记录"},
			{"GET", "/api/v1/admin/games/{id}/primary-cache", "查看指定游戏的主缓存状态"},
			{"POST", "/api/v1/admin/games/{id}/primary-cache", "手动固定完整游戏到本地主缓存"},
			{"DELETE", "/api/v1/admin/games/{id}/primary-cache", "移除指定游戏的本地主缓存"},
			{"GET", "/api/v1/admin/games/catalog/export", "导出游戏目录信息"},
			{"POST", "/api/v1/admin/games/catalog/import", "导入游戏目录信息"},
			{"POST", "/api/v1/admin/games/upload", "直接上传游戏压缩包创建游戏（multipart）"},
			{"POST", "/api/v1/admin/games/upload/init", "启动分片上传会话"},
			{"GET", "/api/v1/admin/games/upload/sessions/{id}", "查询分片上传会话进度"},
			{"PUT", "/api/v1/admin/games/upload/sessions/{id}", "写入分块数据"},
			{"POST", "/api/v1/admin/games/upload/sessions/{id}/complete", "完成分片上传并开始转换"},
			{"DELETE", "/api/v1/admin/games/upload/sessions/{id}", "取消并删除分片上传会话"},
			{"GET", "/api/v1/admin/games/upload/{jobId}", "查询压缩包上传/转换任务状态"},
			{"DELETE", "/api/v1/admin/games/upload/{jobId}", "取消压缩包上传/转换任务"},
			{"POST", "/api/v1/admin/games/health/check", "对全部游戏执行存储健康检查（同步）"},
			{"POST", "/api/v1/admin/games/health/check/jobs", "启动全量健康检查后台任务"},
			{"GET", "/api/v1/admin/games/health/check/jobs/{jobId}", "查询全量健康检查任务"},
			{"POST", "/api/v1/admin/scan", "扫描目录 / 共享 / 对象存储（同步返回候选）"},
			{"GET", "/api/v1/admin/scan/rules", "读取扫描排除规则"},
			{"PUT", "/api/v1/admin/scan/rules", "保存扫描排除规则"},
			{"POST", "/api/v1/admin/scan/ignores", "添加扫描忽略路径"},
			{"DELETE", "/api/v1/admin/scan/ignores", "移除扫描忽略路径"},
			{"GET", "/api/v1/admin/scan/jobs", "列出扫描后台任务"},
			{"POST", "/api/v1/admin/scan/jobs", "启动扫描后台任务"},
			{"GET", "/api/v1/admin/scan/jobs/{jobId}", "查询扫描任务"},
			{"DELETE", "/api/v1/admin/scan/jobs/{jobId}", "取消扫描任务"},
			{"POST", "/api/v1/admin/metadata/fetch", "抓取游戏元数据（bgm.tv、DLsite、Steam、VNDB、Getchu、FANZA 等）"},
			{"POST", "/api/v1/admin/games/metadata/refresh", "启动批量元数据刷新任务"},
			{"GET", "/api/v1/admin/games/metadata/refresh/{jobId}", "查询元数据刷新任务"},
		}),
		// Admin: storage & ops
		adminOps(TagAdminStore, [][3]string{
			{"GET", "/api/v1/admin/storage-backends", "列出存储后端"},
			{"POST", "/api/v1/admin/storage-backends", "创建存储后端（S3/SMB/本地/远程节点）"},
			{"PUT", "/api/v1/admin/storage-backends/primary", "设置主存储后端"},
			{"POST", "/api/v1/admin/storage-backends/primary", "设置主存储后端"},
			{"PUT", "/api/v1/admin/storage-backends/default", "设置默认/主存储后端"},
			{"POST", "/api/v1/admin/storage-backends/default", "设置默认/主存储后端"},
			{"PATCH", "/api/v1/admin/storage-backends/{id}", "修改存储后端"},
			{"PUT", "/api/v1/admin/storage-backends/{id}", "修改存储后端"},
			{"DELETE", "/api/v1/admin/storage-backends/{id}", "删除存储后端"},
			{"POST", "/api/v1/admin/storage-backends/{id}/check", "测试存储后端连接"},
			{"GET", "/api/v1/admin/storage-browse", "浏览本地/主存储目录（`source`、`backend_id`、`path`）"},
			{"GET", "/api/v1/admin/primary-storage", "列出主存储内容"},
			{"DELETE", "/api/v1/admin/primary-storage", "删除主存储文件（`path` 参数）"},
			{"POST", "/api/v1/admin/primary-storage/move", "移动/重命名主存储文件"},
			{"GET", "/api/v1/admin/primary-cache", "查看主存储缓存状态"},
			{"DELETE", "/api/v1/admin/primary-cache", "清理主存储缓存（`include_pinned` 可选）"},
			{"PUT", "/api/v1/admin/primary-cache/settings", "设置主存储自动缓存（`auto_cache`、`max_mb`）"},
			{"POST", "/api/v1/admin/primary-cache/settings", "设置主存储自动缓存"},
			{"GET", "/api/v1/admin/dlsite-settings", "读取 DLsite 图片加载模式设置"},
			{"PUT", "/api/v1/admin/dlsite-settings", "保存 DLsite 图片加载模式设置"},
			{"POST", "/api/v1/admin/dlsite-settings", "保存 DLsite 图片加载模式设置"},
			{"GET", "/api/v1/admin/s3/stats", "S3 请求、字节与缓存统计"},
			{"GET", "/api/v1/admin/usage", "存储用量报告：`totals`、按游戏/用户占用、`suggestions` 清理建议"},
			{"POST", "/api/v1/admin/usage/cleanup", "执行清理动作：`{action}` 支持 `orphan_blobs`、`expired_uploads`"},
			{"GET", "/api/v1/admin/backup", "下载在线备份（配置了备份加密密钥时自动加密）"},
			{"POST", "/api/v1/admin/backup/verify", "对最新自动备份执行隔离恢复演练校验"},
			{"POST", "/api/v1/admin/restore", "上传备份恢复数据库（multipart，支持加密 `RMOBACKUP1` 与旧版明文备份）"},
		}),
		// Runtime
		ops([][3]string{
			{"POST", "/_rmo/api/heartbeat", "上报游玩心跳（`{hidden_seconds?}`），按 ≤180 秒步长累计游玩时间"},
			{"POST", "/_rmo/api/events", "上报运行诊断事件（`{level, message}` 或 `{events: [...]}`，单次最多 50 条）"},
			{"GET", "/_rmo/api/files", "列出当前用户 + 游戏的存档文件及元数据摘要"},
			{"GET", "/_rmo/api/files/{name}", "读取单个存档文件（响应头 `X-RMO-Version`）"},
			{"PUT", "/_rmo/api/files/{name}", "写入单个存档文件（必须携带 `X-RMO-Base-Version`，冲突返回 409 `SAVE_CONFLICT`）"},
			{"POST", "/_rmo/api/files/{name}", "同 PUT，写入单个存档文件"},
			{"DELETE", "/_rmo/api/files/{name}", "删除单个存档文件（必须携带 `X-RMO-Base-Version`）"},
			{"GET", "/_rmo/api/assets", "列出游戏资源目录或探测元数据（`dir` / `path` 查询参数；隐藏路径、`save`、`_rmo` 不可见）"},
			{"GET", "/_rmo/api/storage", "读取插件存储"},
			{"POST", "/_rmo/api/storage", "应用插件存储变更（`{changes: [...]}`，受条目/总大小/单条大小上限约束）"},
			{"GET", "/_rmo/api/prefs", "读取每用户+游戏的运行时偏好"},
			{"POST", "/_rmo/api/prefs", "保存每用户+游戏的运行时偏好"},
			{"GET", "/_rmo/api/prefs/global", "读取每用户的全局运行时偏好"},
			{"POST", "/_rmo/api/prefs/global", "保存每用户的全局运行时偏好"},
			{"POST", "/_rmo/api/uploads", "创建分片存档上传会话（`name`、`base_version`、`total_size`、`reason`、`encoding`）"},
			{"PUT", "/_rmo/api/uploads/{id}", "追加存档上传分块（`X-RMO-Chunk-Offset`）"},
			{"POST", "/_rmo/api/uploads/{id}", "追加存档上传分块（`X-RMO-Chunk-Offset`）"},
		}, TagRuntime, SecRuntime),
	)
	// Stable order: tag order, then path, then method order as declared.
	order := map[string]int{}
	for i, tag := range tagOrder {
		order[tag] = i
	}
	sort.SliceStable(all, func(i, j int) bool {
		ti, tj := order[all[i].Tag], order[all[j].Tag]
		if ti != tj {
			return ti < tj
		}
		return all[i].Path < all[j].Path
	})
	return all
}

func adminOps(tag string, rows [][3]string) []Operation {
	out := make([]Operation, 0, len(rows))
	for _, r := range rows {
		out = append(out, admin(r[0], r[1], r[2], tag))
	}
	return out
}

// BuildOpenAPI returns the deterministic OpenAPI 3.0 JSON document.
func BuildOpenAPI() ([]byte, error) {
	paths := map[string]any{}
	for _, o := range Operations {
		item, ok := paths[o.Path].(map[string]any)
		if !ok {
			item = map[string]any{}
			paths[o.Path] = item
		}
		var security any
		switch o.Security {
		case SecPublic:
			security = []any{}
		case SecRuntime:
			security = []any{map[string]any{"runtimeCookie": []any{}}}
		default:
			security = []any{
				map[string]any{"cookieAuth": []any{}},
				map[string]any{"bearerAuth": []any{}},
			}
		}
		desc := o.Summary
		if o.Admin {
			desc += "（需要管理员）"
		}
		responses := map[string]any{
			"200": map[string]any{"description": "成功"},
			"400": map[string]any{"$ref": "#/components/responses/BadRequest"},
			"default": map[string]any{
				"$ref": "#/components/responses/Error",
			},
		}
		if o.Security != SecPublic {
			responses["401"] = map[string]any{"$ref": "#/components/responses/Unauthorized"}
			responses["403"] = map[string]any{"$ref": "#/components/responses/Forbidden"}
		}
		if o.Method == "POST" || o.Method == "PUT" || o.Method == "PATCH" || o.Method == "DELETE" {
			responses["409"] = map[string]any{"$ref": "#/components/responses/Conflict"}
			responses["413"] = map[string]any{"$ref": "#/components/responses/TooLarge"}
		}
		if o.Path == "/api/v1/login" || o.Path == "/api/v1/login/totp" || o.Path == "/api/v1/register" {
			responses["429"] = map[string]any{"$ref": "#/components/responses/TooManyRequests"}
		}
		opObj := map[string]any{
			"tags":        []string{o.Tag},
			"summary":     o.Summary,
			"operationId": operationID(o),
			"security":    security,
			"responses":   responses,
		}
		if params := pathParameters(o.Path); len(params) > 0 {
			opObj["parameters"] = params
		}
		if o.Admin {
			opObj["description"] = desc
		}
		item[strings.ToLower(o.Method)] = opObj
	}
	tags := make([]map[string]string, 0, len(tagOrder))
	for _, tag := range tagOrder {
		tags = append(tags, map[string]string{"name": tag})
	}
	doc := map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":       "RPG Maker Online API",
			"version":     "1.0.0",
			"description": "RPG Maker Online 管理器、管理端与游戏运行时 HTTP API。本文档由 internal/apidoc 生成并由 CI 与路由做一致性校验。",
		},
		"servers": []map[string]string{{"url": "/"}},
		"tags":    tags,
		"paths":   paths,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"cookieAuth": map[string]any{
					"type":        "apiKey",
					"in":          "cookie",
					"name":        "rmo_session",
					"description": "管理器会话 Cookie（HttpOnly）",
				},
				"bearerAuth": map[string]any{
					"type":        "http",
					"scheme":      "bearer",
					"description": "个人访问令牌 rmo_pat_…（按 read/write/admin 权限范围校验）",
				},
				"runtimeCookie": map[string]any{
					"type":        "apiKey",
					"in":          "cookie",
					"name":        "_rmo_rt",
					"description": "游戏运行时会话 Cookie（按游戏源隔离）",
				},
			},
			"schemas": map[string]any{
				"Error": map[string]any{
					"type":     "object",
					"required": []string{"error"},
					"properties": map[string]any{
						"error": map[string]any{"type": "string", "description": "人类可读错误消息（支持 Accept-Language 本地化）"},
						"code":  map[string]any{"type": "string", "description": "便于客户端分支判断的错误码"},
					},
				},
			},
			"responses": map[string]any{
				"Error":           errorResponse("错误响应（400/401/403/404/405/409/413/429 等）"),
				"BadRequest":      errorResponse("请求参数或请求体格式错误"),
				"Unauthorized":    errorResponse("未登录或会话失效"),
				"Forbidden":       errorResponse("无权限、需要管理员或跨站请求被拒绝"),
				"Conflict":        errorResponse("资源冲突（例如存档版本冲突、重名、锁定）"),
				"TooLarge":        errorResponse("超出大小限制或账号存储配额"),
				"TooManyRequests": errorResponse("登录/注册频率限制，响应带 Retry-After"),
			},
		},
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func errorResponse(description string) map[string]any {
	return map[string]any{
		"description": description,
		"content": map[string]any{
			"application/json": map[string]any{
				"schema": map[string]any{"$ref": "#/components/schemas/Error"},
			},
		},
	}
}

func pathParameters(path string) []any {
	var params []any
	seen := map[string]bool{}
	for _, part := range strings.Split(path, "/") {
		if !strings.HasPrefix(part, "{") || !strings.HasSuffix(part, "}") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(part, "{"), "}")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		params = append(params, map[string]any{
			"name":     name,
			"in":       "path",
			"required": true,
			"schema":   map[string]any{"type": "string"},
		})
	}
	return params
}

func operationID(o Operation) string {
	clean := strings.Trim(o.Path, "/")
	clean = strings.NewReplacer("{", "", "}", "", "/", "_", "-", "_", ".", "_").Replace(clean)
	parts := strings.Split(clean, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.ToLower(o.Method) + strings.Join(parts, "")
}

// BuildMarkdown renders docs/api.md from the same catalog.
func BuildMarkdown() string {
	var b strings.Builder
	b.WriteString("# HTTP API 参考\n\n")
	b.WriteString("面向脚本与管理端二次开发的接口速查。机器可读定义见 [`openapi.json`](openapi.json)（OpenAPI 3.0，可直接用 Swagger UI 加载）；本文与 OpenAPI 定义均由 `internal/apidoc` 生成，CI 会把每个操作与实际路由做一致性校验，请勿手工编辑，修改后运行 `go run ./scripts/gen-openapi`。\n\n")
	b.WriteString("## 通用约定\n\n")
	b.WriteString("- **Base URL**：管理器接口挂载在 `/api/v1` 下；游戏运行时接口挂载在游戏源（`<key>.<game-base-domain>` 或 `/play/<key>/`）的 `/_rmo/api/` 下。\n")
	b.WriteString("- **请求体**：除文件上传/下载外均为 JSON（`Content-Type: application/json`），请求体上限 1 MiB（`readJSON` 使用 `io.LimitReader`）；存档和快照导入有各自更大的上限。\n")
	b.WriteString("- **响应**：JSON 响应为 `application/json; charset=utf-8`；所有 `/api/v1/*` 响应带 `Cache-Control: no-store`。\n")
	b.WriteString("- **登录态**：管理器接口通过 `rmo_session` Cookie（`HttpOnly`、`SameSite=Lax`、`Path=/`）认证；也可在请求头携带 `Authorization: Bearer rmo_pat_…` 个人访问令牌（按 `read` / `write` / `admin` 权限范围校验，详见 `/api/v1/me/tokens`；令牌不能调用令牌管理、登录设备、修改密码、TOTP 与退出接口）。游戏运行时通过 `_rmo_rt` Cookie（仅对对应游戏子域、或路径模式下的该游戏前缀生效）认证。\n")
	b.WriteString("- **权限**：`/api/v1/me/*`、`/api/v1/games/*` 需要登录用户并受游戏访问权限约束；标有“（需要管理员）”的接口需要管理员角色（`role=admin`）。具体接口可能还有额外限制（例如禁用用户的运行会话会被立即终止）。\n")
	b.WriteString("- **写操作与 CSRF**：浏览器发起的写请求会校验 `Origin` 与 `Host` 一致；没有 `Origin` 头的非浏览器客户端（curl、脚本）不受影响。同一规则也适用于运行时 API 的写操作（`heartbeat`、`events` 等）。\n")
	b.WriteString("- **错误格式**：`{\"error\": \"人类可读消息\", \"code\": \"错误码\"}`。设置了 `code` 的错误便于客户端分支判断；设置了 `Accept-Language: en*` 时，内置错误消息会返回英文翻译（见 `internal/errmsg/errors_i18n.go`）。\n")
	b.WriteString("- **常见状态码**：`400` 参数/请求格式错误，`401` 未登录或会话失效，`403` 无权限 / 跨站请求 / 账号禁用，`404` 资源不存在，`405` 方法不支持，`409` 冲突（例如 `SAVE_CONFLICT` 版本冲突、快照数量上限），`413` 超出配额/大小限制，`429` 登录失败次数过多（响应带 `Retry-After` 秒数）。\n")
	b.WriteString("- **登录限流**：`POST /api/v1/login` 与 `POST /api/v1/login/totp` 失败会按来源 IP 和账号两个维度累计，达到 `-login-max-fails` 后临时锁定。被锁定时返回 `429`。\n")
	b.WriteString("- **文档校验**：`internal/app` 中的测试会向每个已记录操作发起请求，确认路由与方法真实存在；`internal/apidoc` 测试会检查本文件与 `openapi.json` 是否与目录同步。\n\n")
	for _, tag := range tagOrder {
		b.WriteString("## " + tag + "\n\n")
		b.WriteString("| 方法 | 路径 | 说明 |\n|---|---|---|\n")
		for _, o := range Operations {
			if o.Tag != tag {
				continue
			}
			summary := o.Summary
			if o.Admin {
				summary += "（需要管理员）"
			}
			summary = strings.ReplaceAll(summary, "|", "\\|")
			fmt.Fprintf(&b, "| %s | `%s` | %s |\n", o.Method, o.Path, summary)
		}
		b.WriteString("\n")
	}
	b.WriteString("运行时存档写入支持 `Content-Encoding: gzip` 或 `X-RMO-Encoding: gzip`，可选 `X-RMO-Reason` 记录来源（默认 `game`）；超过单文件上限返回 `413`，超过用户配额同样返回 `413`。完整同步协议（启动快照、版本号、tombstone、冲突处理）见 [`runtime.md`](runtime.md)。\n")
	return b.String()
}
