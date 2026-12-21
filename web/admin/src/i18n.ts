import { ref } from "vue";

export type Locale = "zh" | "en";
const LOCALE_KEY = "rmo_locale";

function readLocale(): Locale {
  try {
    return localStorage.getItem(LOCALE_KEY) === "en" ? "en" : "zh";
  } catch {
    return "zh";
  }
}

export const locale = ref<Locale>(readLocale());

// English dictionary keyed by the Chinese source string. Missing entries fall
// back to Chinese, so new UI text works immediately and can be translated later.
const en: Record<string, string> = {
  // shell / navigation
  "游戏库": "Library",
  "游玩统计": "Playtime Stats",
  "游戏管理": "Games",
  "用户管理": "Users",
  "审计日志": "Audit Log",
  "管理员": "Admin",
  "玩家": "Player",
  "修改密码": "Change Password",
  "两步验证": "Two-factor auth",
  "两步验证（TOTP）": "Two-factor authentication (TOTP)",
  "使用 Google Authenticator、Microsoft Authenticator、1Password 等验证器应用保护账号登录。":
    "Protect your sign-in with an authenticator app such as Google Authenticator, Microsoft Authenticator or 1Password.",
  "已启用": "Enabled",
  "未启用": "Not enabled",
  "开启后，登录时需要输入验证器中的 6 位验证码。": "When enabled, signing in requires the 6-digit code from your authenticator app.",
  "开始设置": "Start setup",
  "生成密钥失败": "Failed to generate secret",
  "请妥善保存以下恢复码。它们只能显示这一次；丢失验证器时可用恢复码登录，每个恢复码只能使用一次。":
    "Save these recovery codes now. They are shown only once; use one to sign in if you lose your authenticator, and each code works once.",
  "恢复码": "Recovery codes",
  "我已保存恢复码": "I have saved the recovery codes",
  "复制": "Copy",
  "复制密钥": "Copy secret",
  "复制 otpauth 链接": "Copy otpauth link",
  "已复制": "Copied",
  "复制失败，请手动复制": "Copy failed; please copy manually",
  "在验证器应用中手动添加账号，或导入下面的密钥：": "Add the account manually in your authenticator app or import the secret below:",
  "账号": "Account",
  "密钥": "Secret",
  "验证码（6 位）": "Verification code (6 digits)",
  "验证并启用": "Verify and enable",
  "请输入验证码": "Please enter the verification code",
  "两步验证已启用": "Two-factor authentication enabled",
  "启用失败": "Failed to enable",
  "关闭两步验证": "Disable two-factor authentication",
  "关闭后登录只需要密码。需要输入当前密码确认。": "After disabling, signing in only requires your password. Enter your current password to confirm.",
  "请输入当前密码": "Please enter your current password",
  "两步验证已关闭": "Two-factor authentication disabled",
  "关闭失败": "Failed to disable",
  "登录验证": "Two-step verification",
  "请输入验证器中的 6 位验证码，或使用一个恢复码。": "Enter the 6-digit code from your authenticator app, or use a recovery code.",
  "验证码或恢复码": "Code or recovery code",
  "验证并登录": "Verify and sign in",
  "返回上一步": "Back",
  "启用两步验证": "Enable two-factor authentication",
  "重置两步验证": "Reset two-factor authentication",
  "确定重置用户“{name}”的两步验证吗？重置后该用户登录时不再需要验证码，可以重新设置。":
    "Reset two-factor authentication for user \"{name}\"? They will no longer need a code to sign in and can set it up again.",
  "已重置该用户的两步验证": "Two-factor authentication reset for this user",
  "登录设备": "Devices",
  "退出": "Log out",
  "浅色": "Light",
  "深色": "Dark",
  "切换主题": "Toggle theme",
  "切换界面语言": "Switch language",
  "云端游戏管理器": "Cloud Game Manager",
  "原始游戏目录只读挂载 · 存档保存于服务端数据库": "Original game folders are mounted read-only · saves are stored in the server database",
  "当前密码": "Current password",
  "新密码": "New password",
  "确认新密码": "Confirm new password",
  "取消": "Cancel",
  "保存新密码": "Save password",
  "关闭": "Close",
  "刷新": "Refresh",
  "重试": "Retry",
  "加载更多": "Load more",
  "正在读取…": "Loading…",
  "请填写当前密码和新密码": "Please enter your current and new password",
  "两次输入的新密码不一致": "The new passwords do not match",
  "密码已修改，其他设备与游戏会话已退出": "Password changed; other devices and game sessions were signed out",
  "修改密码失败": "Failed to change password",
  "修改密码后，其他设备上的管理器登录和所有游戏运行会话会被立即退出，当前设备保持登录。":
    "After changing your password, other devices' manager logins and all game sessions are signed out immediately; this device stays signed in.",
  "以下为当前账号未过期的管理器登录会话。撤销后该设备需要重新登录；修改密码会退出其他全部设备及所有游戏运行会话。":
    "Active manager login sessions for this account. Revoking a device requires it to sign in again; changing the password signs out all other devices and game sessions.",
  "当前设备": "This device",
  "退出该设备": "Sign out device",
  "该设备已退出登录": "Device signed out",
  "操作失败": "Operation failed",
  "暂无登录会话": "No active sessions",
  "IP：": "IP: ",
  "登录：": "Signed in: ",
  "最近活跃：": "Last active: ",
  "未知浏览器 / 客户端": "Unknown browser / client",
  "未知": "Unknown",
  "存档载荷": "Saves",
  "未知错误": "Unknown error",
  "当前设备请使用“退出”按钮退出登录": "Use the Log out button to sign out this device",

  // login / setup
  "欢迎回来": "Welcome back",
  "注册新账号": "Create account",
  "登录后即可在浏览器中运行 RPG Maker MV / MZ 游戏，并从任意设备继续你的云端存档。":
    "Sign in to play RPG Maker MV / MZ games in your browser and continue your cloud saves from any device.",
  "注册后即可游玩游戏库中的游戏，存档按账号隔离保存在服务端。":
    "After registering you can play games in the library; saves are isolated per account on the server.",
  "用户名": "Username",
  "密码": "Password",
  "登录": "Sign in",
  "注册并登录": "Register & sign in",
  "还没有账号？": "No account yet? ",
  "立即注册": "Register now",
  "已有账号？": "Already have an account? ",
  "返回登录": "Back to sign in",
  "存档自动保存到服务端数据库，换浏览器也能继续游玩。":
    "Saves are automatically stored in the server database, so you can continue in another browser.",
  "请填写用户名和密码": "Please enter username and password",
  "请输入密码": "Please enter a password",
  "初始化管理员账号": "Set up administrator",
  "这是首次启动。创建一个管理员账号，用于管理游戏库、扫描游戏和创建其他玩家账号。":
    "This is the first launch. Create an administrator account to manage the library, scan games and create player accounts.",
  "管理员用户名": "Admin username",
  "3-32 位字母、数字、下划线、横线或点": "3-32 letters, digits, underscore, hyphen or dot",
  "确认密码": "Confirm password",
  "再次输入密码": "Enter the password again",
  "创建并进入游戏库": "Create and enter library",
  "两次输入的密码不一致": "Passwords do not match",
  "游戏原文件不会被修改，存档会保存在服务端数据库中。":
    "Original game files are never modified; saves are stored in the server database.",
  "初始化失败": "Setup failed",

  // library
  "我的游戏库": "My Library",
  "共 {n} 个游戏": "{n} games",
  "个收藏": "favorites",
  "个玩过": "played",
  " · 原始目录只读挂载，原文件不会被修改": " · Original folders mounted read-only",
  "管理游戏": "Manage games",
  "搜索游戏名称、标签或简介…": "Search name, tag or description…",
  "全部": "All",
  "收藏": "Favorites",
  "玩过": "Played",
  "最近游玩": "Recently played",
  "继续游玩": "Jump back in",
  "从上次的进度接着玩": "Pick up where you left off",
  "继续游戏": "Continue",
  "收藏优先": "Favorites first",
  "存档最多": "Most saves",
  "按名称": "By name",
  "游戏库还是空的": "Your library is empty",
  "前往“游戏管理”扫描服务器上的 RPG Maker MV / MZ 游戏目录，登记后即可在浏览器中运行。":
    "Go to Games, scan a server folder containing RPG Maker MV / MZ games and register them to play in the browser.",
  "去添加游戏": "Add games",
  "管理员还没有登记游戏，请稍后再来看看。": "The administrator has not registered any games yet. Please check back later.",
  "没有找到匹配的游戏": "No matching games",
  "试试更换关键词，或切换筛选条件。": "Try another keyword or change the filters.",
  "清除筛选": "Clear filters",
  "读取游戏列表失败": "Failed to load game list",
  "读取游戏库失败": "Failed to load library",
  "已停用": "Disabled",
  "已收藏": "Favorited",
  "个存档": "saves",
  "累计": "Total",
  "开始游戏": "Play",
  "正在启动…": "Launching…",
  "存档管理": "Saves",
  "取消收藏": "Remove favorite",
  "在浏览器中直接运行，存档自动保存到云端数据库。":
    "Run directly in the browser; saves are automatically stored in the cloud database.",
  "尚未游玩": "Never played",
  "刚刚": "just now",
  "分钟前": "min ago",
  "小时前": "h ago",
  "天前": "d ago",

  // stats
  "统计游戏内活跃游玩时长（页面可见时按 30 秒心跳累计），支持按天、按游戏和全站维度查看。":
    "Tracks active in-game playtime (30-second heartbeats while the page is visible), by day, game and site-wide for admins.",
  "最近 7 天": "Last 7 days",
  "最近 14 天": "Last 14 days",
  "最近 30 天": "Last 30 days",
  "最近 90 天": "Last 90 days",
  "我的统计": "My stats",
  "全站统计": "Site-wide",
  "累计游玩时长": "Total playtime",
  "今日游玩": "Played today",
  "周期日均": "Daily average",
  "有记录的游戏数": "Games with records",
  "每日游玩时长": "Daily playtime",
  "最近 {n} 天，按服务器本地日期汇总": "Last {n} days, grouped by server local date",
  "全站游戏排行": "Top games site-wide",
  "各游戏游玩时长": "Playtime by game",
  "按累计时长从高到低排序": "Sorted by total playtime",
  "引擎": "Engine",
  "启动次数": "Launches",
  "游戏": "Game",
  "暂无游玩记录，启动任意游戏后会自动开始统计。":
    "No playtime records yet. Start any game to begin tracking.",
  "玩家游玩排行": "Top players",
  "按累计游玩时长从高到低排序": "Sorted by total playtime",
  "读取游玩统计失败": "Failed to load playtime stats",

  // audit
  "记录登录、改密、管理员操作、存档导入导出、历史恢复与快照回滚等安全相关事件，最多保留最近 5000 条。":
    "Records security-relevant events such as logins, password changes, admin actions, save import/export, restores and snapshot rollbacks (latest 5000 kept).",
  "时间": "Time",
  "操作": "Action",
  "用户": "User",
  "详情": "Detail",
  "来源 IP": "Source IP",
  "暂无审计记录": "No audit entries",
  "加载更早的记录": "Load older entries",
  "读取审计日志失败": "Failed to load audit log",
  "加载更多失败": "Failed to load more",
  "初始化管理员": "Admin setup",
  "登录失败": "Login failed",
  "退出登录": "Log out",
  "自助注册": "Self registration",
  "撤销登录设备": "Revoke device session",
  "创建用户": "Create user",
  "修改用户": "Update user",
  "删除用户": "Delete user",
  "强制下线": "Force logout",
  "登记游戏": "Register game",
  "移除游戏": "Remove game",
  "刷新游戏信息": "Refresh game info",
  "更新游戏封面": "Update game cover",
  "移除游戏封面": "Remove game cover",
  "导入原目录存档": "Import local saves",
  "下载数据库备份": "Download database backup",
  "导入存档": "Import saves",
  "导出存档": "Export saves",
  "删除存档": "Delete save",
  "恢复历史版本": "Restore revision",
  "创建快照": "Create snapshot",
  "回滚快照": "Roll back snapshot",
  "删除快照": "Delete snapshot",
  "清空运行诊断": "Clear diagnostics",
  "管理员删除存档": "Admin delete save",
  "管理员恢复存档": "Admin restore save",
  "管理员删除快照": "Admin delete snapshot",
  "管理员回滚快照": "Admin roll back snapshot",

  // admin users
  "每个玩家的存档按账号隔离保存在数据库。禁用或删除用户会立即终止其正在进行的游戏会话。":
    "Each player's saves are isolated in the database. Disabling or deleting a user immediately ends their active game sessions.",
  "新建用户": "New user",
  "角色": "Role",
  "存档 / 配额": "Saves / Quota",
  "状态": "Status",
  "已禁用": "Disabled",
  "正常": "Active",
  "存档": "Saves",
  "配额": "Quota",
  "重置密码": "Reset password",
  "启用": "Enable",
  "禁用": "Disable",
  "删除": "Delete",
  "还没有用户": "No users yet",
  "初始密码": "Initial password",
  "存档配额": "Save quota",
  "配额上限（MB，0 表示不限制）": "Quota limit (MB, 0 = unlimited)",
  "保存配额": "Save quota",
  "当前已用 {n}（{c} 个云端存档）。超出配额后，游戏内新存档、导入与历史恢复会被拒绝；已有存档与快照不受影响。":
    "Currently used {n} ({c} cloud saves). Once exceeded, new saves, imports and restores are rejected; existing saves and snapshots remain.",
  "重置密码后，该用户在所有设备上的管理器登录会话与游戏运行会话都会被立即退出，需要使用新密码重新登录。":
    "After resetting the password, all manager and game sessions of this user are signed out immediately; they must sign in with the new password.",
  "当前账号": "This account",
  "创建于": "Created",
  "读取用户失败": "Failed to load users",
  "删除失败": "Failed to delete",
  "密码不能为空": "Password cannot be empty",
  "更新失败": "Update failed",
  "创建失败": "Create failed",
  "重置失败": "Reset failed",
  "已强制该用户所有设备下线": "All devices of this user were signed out",
  "确定让用户“{name}”的所有设备退出登录吗？其正在运行的游戏会话也会被终止，需要重新启动游戏。":
    "Sign out all devices of user \"{name}\"? Their running game sessions will also be terminated and must be restarted.",
  "确定删除用户“{name}”吗？该用户的全部云端存档也会一并删除，且无法恢复。":
    "Delete user \"{name}\"? All of their cloud saves will also be deleted permanently.",
  "确定禁用用户“{name}”吗？该用户当前的游戏运行会话会被立即终止，存档会保留。":
    "Disable user \"{name}\"? Their running game sessions will be terminated immediately; saves are kept.",

  // admin games
  "扫描服务器上的 RPG Maker MV / MZ 游戏并原地只读登记；原始游戏目录不会被复制或修改。":
    "Scan server folders for RPG Maker MV / MZ games and register them in place read-only; original folders are never copied or modified.",
  "下载包含全部账号、游戏、存档、历史版本与快照的 SQLite 在线备份":
    "Download an online SQLite backup containing all accounts, games, saves, revisions and snapshots",
  "扫描并登记游戏": "Scan & register games",
  "输入服务器上的目录路径（最多向下查找两层）。也可以直接点击已配置的游戏库根目录。":
    "Enter a server folder path (searches up to two levels deep), or click a configured library root below.",
  "已配置根目录": "Configured roots",
  "扫描目录": "Scan folder",
  "扫描结果": "Scan results",
  "登记所选": "Register selected",
  "取消全选": "Clear selection",
  "全选可添加": "Select all addable",
  "移除登记": "Remove",
  "已登记": "Registered",
  "可添加": "Addable",
  "登记": "Register",
  "刷新信息": "Refresh info",
  "移除": "Remove",
  "已登记游戏": "Registered games",
  "打包游戏": "Fixture games",

  // game detail
  "返回游戏库": "Back to library",
  "原目录存档导入": "Import from original folder",
  "历史版本": "History",
  "下载": "Download",
  "历史": "History",
  "云端存档": "Cloud saves",
  "存档保存于服务端数据库，按账号隔离。导入 / 导出内容为引擎原始存档文件。":
    "Saves are stored in the server database per account. Import/export uses original engine save files.",
  "导入存档 / zip": "Import saves / zip",
  "导出全部": "Export all",
  "可导入为 zip 压缩包或选择多个存档文件": "Upload a zip archive or select multiple save files",
  "有效存档": "Active saves",
  "存档占用": "Save storage",
  "累计游玩": "Total playtime",
  "存档快照（{c} / {l}）": "Snapshots ({c} / {l})",
  "快照": "Snapshot",
  "自动": "Auto",
  "文件数": "Files",
  "大小": "Size",
  "创建时间": "Created",
  "回滚": "Roll back",
  "管理员信息": "Admin info",
  "游戏以只读方式原地挂载，下面的目录中的任何文件都不会被修改。":
    "The game is mounted read-only in place; no file in the folders below will be modified.",
  "原始目录": "Original folder",
  "Web 根目录": "Web root",
  "游戏 Key": "Game key",
  "单文件上限": "Max file size",
  "最近运行诊断": "Recent diagnostics",
  "全部级别": "All levels",
  "错误": "Error",
  "警告": "Warn",
  "信息": "Info",
  "清空": "Clear",
  "暂无运行诊断记录": "No diagnostics recorded",
  "编辑游戏信息": "Edit game info",
  "游戏封面（PNG / JPEG / GIF / WebP，最大 2 MB）": "Game cover (PNG / JPEG / GIF / WebP, up to 2 MB)",
  "上传封面": "Upload cover",
  "移除自定义封面": "Remove custom cover",
  "暂无封面": "No cover",
  "显示名称": "Display name",
  "简介": "Description",
  "标签（空格或逗号分隔）": "Tags (space or comma separated)",
  "启用状态": "Enabled",
  "允许玩家启动": "Allow players to launch",
  "停用": "Disable",
  "保存": "Save",
  "创建存档快照": "Create save snapshot",
  "快照名称（可选）": "Snapshot name (optional)",
  "备注（可选）": "Note (optional)",
  "确定删除存档 “{name}” 吗？删除后游戏内的读档列表可能需要等 global 存档刷新，历史版本仍可在恢复窗口中找到。":
    "Delete save \"{name}\"? The in-game load list may need a global save refresh; revisions remain restorable from history.",
  "读取存档失败": "Failed to load saves",
  "读取快照失败": "Failed to load snapshots",
  "保存失败": "Save failed",
  "暂无历史版本": "No revisions",
  "来源": "Source",
  "版本": "Version",
  "更新时间": "Updated",
  "已删除": "Deleted",
  "恢复此版本": "Restore",
  "覆盖存档会保留历史版本": "Overwriting keeps revision history",
  "游戏内读档列表由 global 存档维护。单独删除或恢复某个槽位后，若游戏内列表没有立即变化，属于引擎的元数据缓存现象；整批导入 / 导出一致性更好。":
    "The in-game load list is maintained by the global save. After deleting or restoring a single slot, the in-game list may not update immediately; batch import/export is more consistent.",
  "提示：": "Note: ",

  // admin user saves
  "用户存档 · {name}": "User saves · {name}",
  "管理员可查看并管理该用户的云端存档、历史版本与快照；所有管理操作都会记入审计日志。":
    "Admins can inspect and manage this user's cloud saves, revisions and snapshots; all admin actions are audited.",
  "返回用户管理": "Back to Users",
  "选择游戏": "Select game",
  "有效云端存档": "Active cloud saves",
  "该用户在这个游戏下还没有云端存档。": "This user has no cloud saves for this game.",
  "该用户在这个游戏下还没有快照。": "This user has no snapshots for this game.",
  "服务器上还没有登记游戏。": "No games are registered on the server yet.",
  "配额：": "Quota: ",
  "不限": "Unlimited",
  "读取用户存档失败": "Failed to load user saves",
  "读取存档列表失败": "Failed to load save list",
  "历史版本 · {name}": "History · {name}",
  "确定将 “{name}” 恢复为 v{v} 吗？会生成一个新版本，当前内容仍保留在历史中。":
    "Restore \"{name}\" to v{v}? A new version will be created; the current content stays in history.",
  "确定将该用户的快照“{name}”回滚到当前存档吗？快照之后新增的存档会被移除（历史版本仍保留）。":
    "Roll back this user's saves to snapshot \"{name}\"? Saves added after the snapshot are removed (revisions are kept).",
  "确定删除快照“{name}”吗？": "Delete snapshot \"{name}\"?",
  "确定删除用户“{name}”的存档 “{file}” 吗？历史版本仍会保留，删除操作会记入审计日志。":
    "Delete save \"{file}\" of user \"{name}\"? Revisions are kept and the action is audited.",
  "确定移除自定义封面并恢复为游戏原目录图标吗？": "Remove the custom cover and fall back to the game folder icon?",
  "存档槽": "Slot",
  "自动存档": "Autosave",
  "配置": "Config",
  "读档索引": "Load index",
  "存档 / 插件": "Save / Plugin",
  "读取登录设备失败": "Failed to load devices",
  "确定让该设备退出登录吗？撤销后需要重新输入账号密码。": "Sign out this device? It will need to sign in with username and password again.",
  "检测到的游戏如下。已登记的游戏会自动跳过；取消勾选即可不添加。": "Detected games are listed below. Registered games are skipped automatically; uncheck any you do not want to add.",
  "游戏内保存": "In-game save",
  "管理器导入": "Manager import",
  "原目录导入": "Local folder import",
  "历史恢复": "Revision restore",
  "快照回滚": "Snapshot rollback",
  "{n} 个云端存档": "{n} cloud saves",
  "玩家可以查看游戏库、运行游戏并管理自己的存档；管理员还可以扫描 / 登记游戏、编辑游戏信息和管理用户。":
    "Players can browse the library, play games and manage their own saves; admins can also scan/register games, edit game info and manage users.",
  "0 分钟": "0 min",
  "全局读档信息": "Global load info",
  "插件数据": "Plugin data",
  "游玩": "Played",
  "原目录丢失": "Folder missing",
  "可运行": "Ready",
  "这个游戏还没有简介。管理员可以在游戏详情中补充介绍和标签。":
    "No description yet. An administrator can add a description and tags in game details.",
  "编辑信息": "Edit info",
  "云端存档文件": "Cloud save files",
  "云端占用空间": "Cloud storage used",
  "存档保存在服务端数据库，按账号隔离。导入 / 导出内容为引擎原始存档文件。":
    "Saves are stored in the server database per account. Import/export uses original engine save files.",
  "还没有云端存档": "No cloud saves yet",
  "点击“开始游戏”进入游戏并保存一次，存档就会自动同步到这里。也可以导入桌面版的原始存档文件。":
    "Click Play, enter the game and save once; the save will sync here automatically. You can also import desktop save files.",
  "存档快照": "Save snapshots",
  "把当前全部云端存档冻结为一个时间点，可随时整包下载或回滚。快照独立保存，每个游戏最多 {n} 个；带“自动”标记的是系统定时创建的快照。":
    "Freeze all current cloud saves as a point-in-time snapshot that can be downloaded or rolled back. Snapshots are kept independently, up to {n} per game; snapshots marked Auto are created periodically by the server.",
  "{n} 个文件": "{n} files",
  "还没有存档快照": "No snapshots yet",
  "在重要剧情节点或尝试危险操作前创建一个快照，之后可以一键把整套云端存档恢复到当时的状态。":
    "Create a snapshot before important story milestones or risky changes, then restore all cloud saves to that point with one click.",
  "恢复历史版本会把该版本内容写回当前存档，并生成一个新的版本号；原当前内容不会被丢弃。":
    "Restoring a revision writes its content back as a new version; the current content is kept in history.",
  "将冻结当前的 {n} 个云端存档文件（共 {s}）。快照不会随历史版本清理而丢失。":
    "This will freeze {n} active cloud save files ({s} total). Snapshots are not removed by revision cleanup.",
  "当前使用上传的自定义封面": "Currently using an uploaded custom cover",
  "当前使用游戏原目录图标（如有）": "Currently using the game folder icon (if any)",
  "内容": "Contents",
  "例如：第三章通关前（留空则按当前时间命名）": "e.g. Before chapter 3 boss (leave empty to use current time)",
  "记录这个时间点的进度或目的": "Record the progress or purpose of this point in time",
  "展示在游戏库卡片和详情页上的介绍": "Shown on library cards and the game detail page",
  "例如：RPG 奇幻 剧情": "e.g. RPG Fantasy Story",
  "原始目录只读挂载，原文件不会被修改": "Original folders mounted read-only; original files are never modified",
  "{n} 个存档": "{n} saves",
  "覆盖或恢复会保留历史版本（每文件最近 {n} 个）。": "Overwriting or restoring keeps revisions (latest {n} per file).",

  // admin overview
  "管理概览": "Admin Overview",
  "集中查看玩家、游戏、云端存档、评价与运行会话的整体状态，并快速进入常用管理页面。":
    "Review players, games, cloud saves, reviews and live sessions at a glance, with quick links to common admin pages.",
  "用户总数": "Total Users",
  "管理员 {a} · 已禁用 {d}": "{a} admins · {d} disabled",
  "启用中 {n} 个": "{n} enabled",
  "历史版本 {n}": "{n} revisions",
  "平均 {n} 星": "Avg. {n} stars",
  "独立于历史版本保留": "Kept independently from revisions",
  "活跃管理会话": "Active Manager Sessions",
  "正在运行的游戏会话 {n}": "{n} running game sessions",
  "全站累计游玩时长": "Site-wide Playtime",
  "按 30 秒心跳累计": "Accumulated from 30-second heartbeats",
  "数据库占用": "Database Size",
  "去重内容 {c} 份 · {b}": "{c} deduplicated blobs · {b}",
  "运行诊断中有 {n} 条错误记录，前往游戏详情查看。": "There are {n} error events in runtime diagnostics; open a game's detail page to inspect them.",
  "当前有 {n} 条生效中的玩家公告。": "{n} player announcements are currently active.",
  "游戏游玩排行": "Game Playtime Ranking",
  "按全站累计游玩时长排序，最多显示前 5 个游戏。": "Ranked by site-wide playtime, showing up to 5 games.",
  "还没有游戏游玩记录。": "No gameplay records yet.",
  "最近管理操作": "Recent Admin Actions",
  "来自审计日志的最新 8 条记录。": "Latest 8 entries from the audit log.",
  "全部日志": "All Logs",
  "读取管理概览失败": "Failed to load admin overview",

  // library filters & reviews
  "标签": "Tags",
  "评分最高": "Top Rated",
  "游玩时长": "Playtime",
  "清除标签": "Clear tag",
  "玩家评价": "Player Reviews",
  "评分与评价对所有玩家可见；每位玩家每个游戏只能提交一条评价，可随时修改或删除。":
    "Ratings and reviews are visible to all players; each player can post one review per game and edit or delete it anytime.",
  "暂无评分": "No ratings yet",
  "{n} 条评价": "{n} reviews",
  "我的评价": "My review",
  "写下你的评价": "Write a review",
  "上次更新：": "Last updated: ",
  "分享你的游玩感受（可选）…": "Share your thoughts about the game (optional)…",
  "更新评价": "Update review",
  "提交评价": "Submit review",
  "删除我的评价": "Delete my review",
  "删除评价": "Delete review",
  "该玩家只留下了评分。": "This player only left a rating.",
  "还没有玩家评价": "No reviews yet",
  "成为第一个评价这个游戏的玩家吧。": "Be the first to review this game.",
  "请先选择 1-5 星评分": "Please select a 1-5 star rating first",
  "评价已更新": "Review updated",
  "评价已提交": "Review submitted",
  "保存评价失败": "Failed to save review",
  "确定删除你对这个游戏的评价吗？": "Delete your review for this game?",
  "评价已删除": "Review deleted",
  "删除评价失败": "Failed to delete review",
  "确定删除玩家“{name}”对游戏的评价吗？": "Delete {name}'s review for this game?",
  "删除玩家评价": "Delete player review",

  // announcements
  "公告管理": "Announcements",
  "发布维护通知、更新说明或活动公告。启用中的公告会显示在管理器页面顶部，玩家可以逐条关闭；更新公告后会重新提醒。":
    "Publish maintenance notices, update notes or events. Active announcements appear at the top of manager pages and players can dismiss them individually; updating an announcement shows it again.",
  "发布公告": "Publish Announcement",
  "公告": "Announcement",
  "级别": "Level",
  "编辑": "Edit",
  "还没有公告": "No announcements yet",
  "点击“发布公告”创建第一条通知，例如服务器维护时间或新游戏上线。":
    "Click \"Publish Announcement\" to create the first notice, e.g. server maintenance or a new game release.",
  "编辑公告": "Edit Announcement",
  "公告标题": "Title",
  "例如：新游戏上线 / 维护通知": "e.g. New game release / Maintenance notice",
  "公告内容": "Content",
  "支持换行，内容会完整展示在顶部横幅中。": "Line breaks are supported; the full content is shown in the top banner.",
  "停用后玩家界面不再显示，但仍保留在管理列表中。": "Disabled announcements are hidden from players but remain in the admin list.",
  "保存修改": "Save Changes",
  "通知": "Notice",
  "更新": "Update",
  "提醒": "Reminder",
  "重要": "Important",
  "请填写公告标题": "Please enter an announcement title",
  "请填写公告内容": "Please enter announcement content",
  "公告已更新": "Announcement updated",
  "公告已发布": "Announcement published",
  "保存公告失败": "Failed to save announcement",
  "公告已启用": "Announcement enabled",
  "公告已停用": "Announcement disabled",
  "确定删除公告“{name}”吗？已关闭该公告的玩家将不再看到它。": "Delete announcement \"{name}\"? Players who dismissed it will no longer see it.",
  "删除公告": "Delete Announcement",
  "公告已删除": "Announcement deleted",
  "删除公告失败": "Failed to delete announcement",
  "读取公告失败": "Failed to load announcements",
  "更新公告": "Update Announcement",
  "存储占用": "Storage Usage",
  "我的存储占用": "My Storage Usage",
  "读取存储占用失败": "Failed to load storage usage",
  "配额按当前有效云端存档计算：{n} / {q}": "Quota is based on active cloud saves: {n} / {q}",
  "插件存储": "Plugin storage",
  "逻辑占用合计": "Total logical usage",
  "历史版本、快照与插件存储按逻辑大小统计；相同内容块在数据库中只保存一份。":
    "Revisions, snapshots and plugin storage are counted as logical bytes; identical content blocks are stored only once in the database.",
  "全生命周期 {n}": "Full lifecycle {n}",
  "从备份恢复": "Restore from Backup",
  "上传 SQLite 备份文件并恢复数据库": "Upload a SQLite backup file and restore the database",
  "恢复备份失败": "Failed to restore backup",
  "无法连接服务器": "Unable to connect to the server",
  "无法连接服务器，请检查网络或服务是否运行": "Unable to connect to the server. Check your network or whether the service is running.",
  "请求失败 ({status})": "Request failed ({status})",
  "对比快照": "Compare snapshots",
  "对比": "Diff",
  "较早快照": "Older snapshot",
  "较新快照": "Newer snapshot",
  "选择两个快照，查看期间新增、移除或修改的存档文件及进度变化。":
    "Choose two snapshots to see save files added, removed or changed between them.",
  "开始对比": "Compare",
  "存档对比": "Save diff",
  "显示未变化的文件": "Show unchanged files",
  "文件": "File",
  "变化": "Changes",
  "两个版本的内容完全一致": "The two versions are identical",
  "没有差异": "No differences",
  "新增": "Added",
  "已修改": "Changed",
  "未变化": "Unchanged",
  "对比失败": "Comparison failed",
  "请选择两个快照": "Please choose two snapshots",
  "请选择两个不同的快照": "Please choose two different snapshots",
  "至少需要两个快照才能对比": "At least two snapshots are needed to compare",
  "没有更早的版本可以对比": "No older revision to compare with",
  "存档槽位": "Save slot",
  "游玩时间": "Playtime",
  "地点": "Location",
  "队伍": "Party",
};

export function t(zh: string, vars?: Record<string, string | number>): string {
  let s = locale.value === "en" ? en[zh] || zh : zh;
  if (vars) {
    for (const k of Object.keys(vars)) {
      s = s.split("{" + k + "}").join(String(vars[k]));
    }
  }
  return s;
}

export function setLocale(next: Locale) {
  locale.value = next;
  try {
    localStorage.setItem(LOCALE_KEY, next);
    document.documentElement.lang = next === "en" ? "en" : "zh-CN";
  } catch {
    /* ignore */
  }
}

export function toggleLocale() {
  setLocale(locale.value === "zh" ? "en" : "zh");
}

export function initLocale() {
  try {
    document.documentElement.lang = locale.value === "en" ? "en" : "zh-CN";
  } catch {
    /* ignore */
  }
}

declare module "vue" {
  interface ComponentCustomProperties {
    $t: typeof t;
  }
}
