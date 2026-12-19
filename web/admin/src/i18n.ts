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
  "把当前全部云端存档冻结为一个时间点，可随时整包下载或回滚。快照独立保存，每个游戏最多 {n} 个。":
    "Freeze all current cloud saves as a point-in-time snapshot that can be downloaded or rolled back. Snapshots are kept independently, up to {n} per game.",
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
