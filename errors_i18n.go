package main

import (
	"fmt"
	"regexp"
	"strings"
)

// errorTranslations maps server-side error messages to English. The
// machine-readable code is derived from a stable hash of the Chinese source
// message so clients can branch on it without depending on display text.
var errorTranslations = map[string]string{
	`保存插件存储失败`:             `Failed to save plugin storage`,
	`保存封面失败`:               `Failed to save cover`,
	`保存密钥失败`:               `Failed to save secret`,
	`保存评价失败`:               `Failed to save review`,
	`保存失败`:                 `Save failed`,
	`保存失败：`:                `Save failed: `,
	`备份文件不是有效的 SQLite 数据库`: `Backup file is not a valid SQLite database`,
	`备份文件过大`:               `Backup file is too large`,
	`备份文件完整性校验失败`:          `Backup integrity check failed`,
	`备份文件为空`:               `Backup file is empty`,
	`备份文件中没有任何用户账号`:        `Backup file contains no user accounts`,
	`标签太长`:                 `Tags are too long`,
	`不能禁用自己或移除自己的管理员权限`:    `You cannot disable yourself or remove your own admin role`,
	`不能删除自己`:               `You cannot delete your own account`,
	`操作失败`:                 `Operation failed`,
	`插件存储超出容量限制（最多 500 条 / 4 MB，单条 256 KB）`: `Plugin storage limit exceeded (max 500 entries / 4 MB total / 256 KB per entry)`,
	`超出账号存储配额，无法保存该存档，请联系管理员调整配额`:           `Storage quota exceeded; cannot save this file, please ask an administrator to increase the quota`,
	`超出账号存储配额，无法导入：`:                        `Storage quota exceeded; cannot import: `,
	`超出账号存储配额，无法恢复该版本`:                      `Storage quota exceeded; cannot restore this revision`,
	`超出账号存储配额，无法回滚该快照`:                      `Storage quota exceeded; cannot restore this snapshot`,
	`创建备份临时目录失败`:                            `Failed to create backup temp directory`,
	`创建登录验证失败`:                              `Failed to create login challenge`,
	`创建公告失败`:                                `Failed to create announcement`,
	`创建恢复临时目录失败`:                            `Failed to create restore temp directory`,
	`创建恢复文件失败`:                              `Failed to create restore file`,
	`创建快照失败`:                                `Failed to create snapshot`,
	`创建启动票据失败`:                              `Failed to create launch ticket`,
	`创建账号失败`:                                `Failed to create account`,
	`存储配额不能为负数`:                             `Storage quota cannot be negative`,
	`存档版本已变化，请刷新后重试`:                        `The save version has changed; refresh and retry`,
	`存档不存在`:                                 `Save file not found`,
	`存档文件超过大小限制`:                            `Save file exceeds the size limit`,
	`存档文件过大：`:                               `Save file is too large: `,
	`当前没有可快照的云端存档`:                          `There are no active cloud saves to snapshot`,
	`当前密码不正确`:                               `Current password is incorrect`,
	`当前设备请使用“退出”按钮退出登录`:                     `Use the Logout button to sign out the current device`,
	`登录尝试过于频繁，请稍后再试`:                        `Too many login attempts; please try again later`,
	`登录会话不存在或已失效`:                           `Session does not exist or has expired`,
	`登录验证已过期，请重新登录`:                         `Login challenge expired; please sign in again`,
	`读取备份文件失败`:                              `Failed to read backup file`,
	`读取插件存储失败`:                              `Failed to load plugin storage`,
	`读取访问权限失败`:                              `Failed to load access settings`,
	`包含不存在的用户`:                              `One or more selected users do not exist`,
	`无效的访问权限模式`:                             `Invalid access mode`,
	`指定的用户数量过多`:                             `Too many selected users`,
	`保存访问权限失败`:                              `Failed to save access settings`,
	`读取分组失败`:                                `Failed to load groups`,
	`分组名称需为 1-64 个字符`:                       `Group name must be 1-64 characters`,
	`分组备注过长`:                                `Group note is too long`,
	`分组名称已存在`:                               `A group with this name already exists`,
	`创建分组失败`:                                `Failed to create group`,
	`无效的分组 ID`:                              `Invalid group ID`,
	`分组不存在`:                                 `Group not found`,
	`保存分组成员失败`:                              `Failed to save group members`,
	`更新分组失败`:                                `Failed to update group`,
	`删除分组失败`:                                `Failed to delete group`,
	`指定的分组数量过多`:                             `Too many selected groups`,
	`包含不存在的分组`:                              `One or more selected groups do not exist`,
	`读取存储占用失败`:                              `Failed to load storage usage`,
	`读取存档失败`:                                `Failed to load saves`,
	`读取登录设备失败`:                              `Failed to load sessions`,
	`读取封面图片失败`:                              `Failed to read cover image`,
	`读取公告失败`:                                `Failed to load announcements`,
	`读取管理概览失败`:                              `Failed to load admin overview`,
	`读取快照失败`:                                `Failed to load snapshots`,
	`读取历史版本失败`:                              `Failed to load revision history`,
	`读取两步验证设置失败`:                            `Failed to load 2FA settings`,
	`读取两步验证状态失败`:                            `Failed to load 2FA status`,
	`读取评价失败`:                                `Failed to load reviews`,
	`读取全站游玩统计失败`:                            `Failed to load global playtime stats`,
	`读取日志失败`:                                `Failed to load logs`,
	`读取上传内容失败`:                              `Failed to read uploaded content`,
	`读取审计日志失败`:                              `Failed to load audit log`,
	`读取数据库备份失败`:                             `Failed to read database backup`,
	`读取用户失败`:                                `Failed to load users`,
	`读取游玩统计失败`:                              `Failed to load playtime stats`,
	`读取游戏列表失败`:                              `Failed to load games`,
	`非法存档文件名`:                               `Invalid save file name`,
	`非法存档文件名：`:                              `Invalid save file name: `,
	`非法的插件存储键`:                              `Invalid plugin storage key`,
	`封面内容为空`:                                `Cover image is empty`,
	`封面图片不能超过 2 MB`:                         `Cover image cannot exceed 2 MB`,
	`该账号未启用两步验证`:                            `Two-factor authentication is not enabled for this account`,
	`更新公告失败`:                                `Failed to update announcement`,
	`更新恢复码失败`:                               `Failed to update recovery codes`,
	`更新配额失败`:                                `Failed to update quota`,
	`更新失败`:                                  `Update failed`,
	`公告不存在`:                                 `Announcement not found`,
	`关闭两步验证失败`:                              `Failed to disable two-factor authentication`,
	`恢复备份失败`:                                `Failed to restore backup`,
	`恢复失败`:                                  `Restore failed`,
	`回滚快照失败`:                                `Failed to restore snapshot`,
	`记录游玩时间失败`:                              `Failed to record playtime`,
	`简介太长`:                                  `Description is too long`,
	`接口不存在`:                                 `API endpoint not found`,
	`仅支持 PNG / JPEG / GIF / WebP 图片`:        `Only PNG / JPEG / GIF / WebP images are supported`,
	`跨站请求被拒绝`:                               `Cross-site request rejected`,
	`快照备注不能超过 500 个字符`:                      `Snapshot note cannot exceed 500 characters`,
	`快照不存在`:                                 `Snapshot not found`,
	`快照名称不能超过 120 个字符`:                      `Snapshot name cannot exceed 120 characters`,
	`快照数量已达上限（`:                             `Snapshot limit reached (`,
	`历史版本不存在`:                               `Revision not found`,
	`两步验证码不正确`:                              `Invalid two-factor authentication code`,
	`两步验证已启用`:                               `Two-factor authentication is already enabled`,
	`两步验证已启用，如需更换请先关闭`:                      `Two-factor authentication is enabled; disable it before changing`,
	`没有收到存档文件`:                              `No save files were uploaded`,
	`密码不能为空`:                                `Password cannot be empty`,
	`密码处理失败`:                                `Failed to process password`,
	`密码过长（最多 1024 位）`:                       `Password is too long (maximum 1024 characters)`,
	`目标用户超出账号存储配额，无法恢复该版本`:                  `Target user storage quota exceeded; cannot restore this revision`,
	`目标用户超出账号存储配额，无法回滚该快照`:                  `Target user storage quota exceeded; cannot restore this snapshot`,
	`评价不存在`:                                 `Review not found`,
	`启用两步验证失败`:                              `Failed to enable two-factor authentication`,
	`清空日志失败`:                                `Failed to clear logs`,
	`请从管理器点击开始游戏`:                           `Please click Start Game in the manager`,
	`请求格式错误`:                                `Invalid request format`,
	`请使用 multipart/form-data 上传存档`:          `Upload saves using multipart/form-data`,
	`请输入当前密码`:                               `Please enter your current password`,
	`请输入服务器上的目录路径`:                          `Please enter a directory path on the server`,
	`请输入两步验证码`:                              `Please enter a two-factor authentication code`,
	`请输入验证码`:                                `Please enter the verification code`,
	`请填写当前密码和新密码`:                           `Please enter your current and new passwords`,
	`请通过顶部栏“两步验证”关闭自己的两步验证`:                 `Disable your own two-factor authentication from the top bar`,
	`请先生成两步验证密钥`:                            `Generate a two-factor authentication secret first`,
	`请选择 1-500 个游戏`:                         `Select 1-500 games`,
	`请选择封面图片`:                               `Select a cover image`,
	`请在顶部栏退出当前账号`:                           `Use the top bar to sign out the current account`,
	`缺少或无效的 X-RMO-Base-Version`:             `Missing or invalid X-RMO-Base-Version`,
	`删除公告失败`:                                `Failed to delete announcement`,
	`删除快照失败`:                                `Failed to delete snapshot`,
	`删除评价失败`:                                `Failed to delete review`,
	`删除失败`:                                  `Delete failed`,
	`上传内容过大或格式错误`:                           `Uploaded content is too large or malformed`,
	`尚未启用两步验证`:                              `Two-factor authentication is not enabled yet`,
	`生成恢复码失败`:                               `Failed to generate recovery codes`,
	`生成密钥失败`:                                `Failed to generate secret`,
	`生成数据库备份失败`:                             `Failed to generate database backup`,
	`数据库错误`:                                 `Database error`,
	`退出登录失败`:                                `Failed to sign out`,
	`退出该设备失败`:                               `Failed to sign out that device`,
	`未登录`:                                   `Not signed in`,
	`未登录或登录已过期`:                             `Not signed in or session expired`,
	`未开放注册`:                                 `Registration is disabled`,
	`邀请码无效`:                                 `Invalid invite code`,
	`注册过于频繁，请稍后再试`:                          `Too many registration attempts; please try again later`,
	`无法读取备份文件`:                              `Failed to read backup file`,
	`无效版本号`:                                 `Invalid version number`,
	`无效的存档 ID`:                              `Invalid save ID`,
	`无效的公告 ID`:                              `Invalid announcement ID`,
	`无效的会话 ID`:                              `Invalid session ID`,
	`无效的快照 ID`:                              `Invalid snapshot ID`,
	`无效的用户 ID`:                              `Invalid user ID`,
	`无效的游戏 ID`:                              `Invalid game ID`,
	`写入恢复文件失败`:                              `Failed to write restore file`,
	`修改密码失败`:                                `Failed to change password`,
	`需要管理员权限`:                               `Administrator permission required`,
	`验证码不正确`:                                `Incorrect verification code`,
	`移除封面失败`:                                `Failed to remove cover`,
	`已完成初始化`:                                `Setup is already complete`,
	`用户不存在`:                                 `User not found`,
	`用户名不符合要求`:                              `Username does not meet requirements`,
	`用户名或密码错误`:                              `Incorrect username or password`,
	`用户名需为 3-32 位字母、数字、下划线、横线或点`: `Username must be 3-32 characters: letters, digits, underscore, hyphen or dot`,
	`用户名已存在`:                        `Username already exists`,
	`游戏不存在`:                         `Game not found`,
	`游戏不存在或已停用`:                     `Game not found or disabled`,
	`游戏名称需为 1-120 个字符`:              `Game name must be 1-120 characters`,
	`游戏原目录不存在：`:                     `Game source directory does not exist: `,
	`运行会话已失效，请从管理器重新启动游戏`:           `Runtime session expired; start the game again from the manager`,
	`账号已被禁用`:                        `Account is disabled`,
	`重置两步验证失败`:                      `Failed to reset two-factor authentication`,
	`bad id`:                        `Invalid ID`,
	`bad json`:                      `Invalid JSON`,
	`bad origin`:                    `Invalid origin`,
	`icon missing`:                  `Icon missing`,
	`method not allowed`:            `Method not allowed`,
	`no icon`:                       `No icon`,
	`not found`:                     `Not found`,
	`公告标题需为 1-120 个字符`:              `Announcement title must be 1-120 characters`,
	`公告内容需为 1-2000 个字符`:             `Announcement content must be 1-2000 characters`,
	`公告级别无效`:                        `Invalid announcement level`,
	`评分需为 1-5 星`:                    `Rating must be 1-5 stars`,
	`评价内容不能超过 500 个字符`:              `Review comment cannot exceed 500 characters`,
	`原游戏目录下没有找到 save 文件夹`:           `No save folder found in the game directory`,
	`无法读取原目录的 save 文件夹`:             `Failed to read the game's save folder`,
	`目录不存在`:                         `Directory does not exist`,
	`不是目录`:                          `Not a directory`,
	`未在该目录检测到 RPG Maker MV / MZ 游戏`: `No RPG Maker MV / MZ game detected in this directory`,
	`原目录中已找不到可识别的游戏文件`:              `No recognizable game files found in the original directory`,
	`读取游戏目录失败`:                      `Failed to read game directory`,
	`校验失败`:                          `Verification failed`,
}

type errorPrefix struct{ zh, en string }

var errorPrefixes = []errorPrefix{
	{`保存失败：`, `Save failed: `},
	{`超出账号存储配额，无法导入：`, `Storage quota exceeded; cannot import: `},
	{`存档文件过大：`, `Save file is too large: `},
	{`非法存档文件名：`, `Invalid save file name: `},
	{`快照数量已达上限（`, `Snapshot limit reached (`},
	{`插件存储超出容量限制（`, `Plugin storage limit exceeded (`},
	{`游戏原目录不存在：`, `Game source directory does not exist: `},
}

type errorPattern struct {
	re     *regexp.Regexp
	zh, en string
}

var errorPatterns = []errorPattern{
	{regexp.MustCompile(`^密码至少需要 (\d+) 位$`), `密码至少需要 {n} 位`, `Password must be at least $1 characters`},
}

func errorCodeFor(key string) string {
	return "E_" + strings.ToUpper(sha256bytes([]byte(key))[:8])
}

func localizeError(msg string) (code, english string) {
	if en, ok := errorTranslations[msg]; ok {
		return errorCodeFor(msg), en
	}
	for _, p := range errorPatterns {
		if m := p.re.FindStringSubmatch(msg); m != nil {
			en := p.en
			for i := 1; i < len(m); i++ {
				en = strings.ReplaceAll(en, fmt.Sprintf("$%d", i), m[i])
			}
			return errorCodeFor(p.zh), en
		}
	}
	for _, p := range errorPrefixes {
		if strings.HasPrefix(msg, p.zh) {
			return errorCodeFor(p.zh), p.en + strings.TrimPrefix(msg, p.zh)
		}
	}
	return errorCodeFor(msg), ""
}
