// Runtime UI message dictionary. Messages are keyed by their English source
// text so adding a language only requires adding a catalog (or calling
// registerMessageCatalog at startup). Placeholders use {name} interpolation.
import { ja } from "./i18n_ja";
import { zh_tw as zhTW } from "./i18n_zh_tw";

export const en = {
  " bytes (binary content)": " bytes (binary content)",
  " bytes / cloud ": " bytes / cloud ",
  " was modified in the cloud by another page or device": " was modified in the cloud by another page or device",
  ". You can overwrite the cloud with this page's local version (older revisions stay in history), or download the cloud version/local copy before reloading.":
    ". You can overwrite the cloud with this page's local version (older revisions stay in history), or download the cloud version/local copy before reloading.",
  "{count} more save conflicts will appear after this one. ": "{count} more save conflicts will appear after this one. ",
  "<deleted>": "<deleted>",
  "A Confirm": "A Confirm",
  "Action buttons": "Action buttons",
  "Also save as default for all games": "Also save as default for all games",
  "Always on": "Always on",
  "Apply pasted settings": "Apply pasted settings",
  Auto: "Auto",
  "Auto-merged cloud and local changes: ": "Auto-merged cloud and local changes: ",
  "Available: {from} – {to}": "Available: {from} – {to}",
  "Available from: {time}": "Available from: {time}",
  "Available until: {time}": "Available until: {time}",
  "Back to manager": "Back to manager",
  "B Cancel": "B Cancel",
  "Back/Y button": "Back/Y button",
  "Built-in cheat menu is unavailable; it may be disabled for this game.":
    "Built-in cheat menu is unavailable; it may be disabled for this game.",
  Cancel: "Cancel",
  Cheat: "Cheat",
  "Clear all plugin storage (localStorage/IndexedDB cloud data) for this account and game? This cannot be undone.":
    "Clear all plugin storage (localStorage/IndexedDB cloud data) for this account and game? This cannot be undone.",
  "Clear plugin storage": "Clear plugin storage",
  "Click anywhere to enable sound": "Click anywhere to enable sound",
  "Click Export saved settings to generate text, or paste a preset and click Apply (only fields present in the preset are overwritten)":
    "Click Export saved settings to generate text, or paste a preset and click Apply (only fields present in the preset are overwritten)",
  "Click to resolve": "Click to resolve",
  Close: "Close",
  Cloud: "Cloud",
  "Cloud currently has v": "Cloud currently has v",
  "Cloud save status": "Cloud save status",
  "Cloud saves updated: ": "Cloud saves updated: ",
  "Cloud synced": "Cloud synced",
  "Cloud version not found": "Cloud version not found",
  Compare: "Compare",
  "Compare failed, click to retry": "Compare failed, click to retry",
  "Comparing…": "Comparing…",
  Confirm: "Confirm",
  Conflict: "Conflict",
  "Copied to clipboard": "Copied to clipboard",
  "Custom extra keys (code:label, comma separated)": "Custom extra keys (code:label, comma separated)",
  "D-pad": "D-pad",
  "D-pad down": "D-pad down",
  "D-pad left": "D-pad left",
  "D-pad right": "D-pad right",
  "D-pad right (left-handed)": "D-pad right (left-handed)",
  "D-pad up": "D-pad up",
  "Defaults and cleanup": "Defaults and cleanup",
  Disabled: "Disabled",
  "Discard local changes and reload": "Discard local changes and reload",
  "Discard unsynced changes from this page and reload?": "Discard unsynced changes from this page and reload?",
  Done: "Done",
  "Done editing layout": "Done editing layout",
  Down: "Down",
  "Download cloud version": "Download cloud version",
  "Download local copy": "Download local copy",
  "Drag the D-pad/action groups to reposition, then tap Done": "Drag the D-pad/action groups to reposition, then tap Done",
  "Enter fullscreen": "Enter fullscreen",
  entries: "entries",
  "Exit fullscreen": "Exit fullscreen",
  "Export saved settings": "Export saved settings",
  "Failed to clear plugin storage": "Failed to clear plugin storage",
  Fast: "Fast",
  "Fetch failed, click to retry": "Fetch failed, click to retry",
  "Fetching cloud version…": "Fetching cloud version…",
  "Filled text box — copy manually": "Filled text box — copy manually",
  "First differing byte offset: ": "First differing byte offset: ",
  "Fullscreen unsupported": "Fullscreen unsupported",
  Gamepad: "Gamepad",
  "Gamepad A": "Gamepad A",
  "Gamepad B": "Gamepad B",
  "Gamepad connected": "Gamepad connected",
  "Gamepad disconnected": "Gamepad disconnected",
  "Gamepad Down": "Gamepad Down",
  "Gamepad Left": "Gamepad Left",
  "Gamepad Right": "Gamepad Right",
  "Gamepad Start": "Gamepad Start",
  "Gamepad stick deadzone": "Gamepad stick deadzone",
  "Gamepad Up": "Gamepad Up",
  "Gamepad vibration": "Gamepad vibration",
  "Gamepad X": "Gamepad X",
  Gamepads: "Gamepads",
  General: "General",
  Hidden: "Hidden",
  "Hide settings gear (immersive)": "Hide settings gear (immersive)",
  "Hide sync status pill": "Hide sync status pill",
  High: "High",
  Hold: "Hold",
  "Import / export settings": "Import / export settings",
  "Invalid preset": "Invalid preset",
  "Landscape mode works best": "Landscape mode works best",
  Large: "Large",
  "Large (less drift)": "Large (less drift)",
  "Last synced": "Last synced",
  Left: "Left",
  "Left shoulder LB": "Left shoulder LB",
  "Left stick L3": "Left stick L3",
  "Left trigger LT": "Left trigger LT",
  "Load global defaults": "Load global defaults",
  "Loading runtime status…": "Loading runtime status…",
  Local: "Local",
  "Local ": "Local ",
  "Lock failed (fullscreen required)": "Lock failed (fullscreen required)",
  "Lock landscape": "Lock landscape",
  Low: "Low",
  Medium: "Medium",
  Menu: "Menu",
  "Move touch controls": "Move touch controls",
  "Native gamepad (Gamepad API)": "Native gamepad (Gamepad API)",
  "Native gamepad mapping (overrides touch keys)": "Native gamepad mapping (overrides touch keys)",
  "Network error": "Network error",
  "No changes yet": "No changes yet",
  "No global defaults saved": "No global defaults saved",
  None: "None",
  Normal: "Normal",
  "Open cheat menu": "Open cheat menu",
  "Orientation lock unsupported": "Orientation lock unsupported",
  "Overwrite cloud with local": "Overwrite cloud with local",
  "Overwrite cloud with local version": "Overwrite cloud with local version",
  "Overwrite the cloud save with the local version from this page?": "Overwrite the cloud save with the local version from this page?",
  Pad: "Pad",
  "Pad layout": "Pad layout",
  "Pause sync": "Pause sync",
  Paused: "Paused",
  Pending: "Pending",
  "Plugin storage": "Plugin storage",
  "Plugin storage cleared": "Plugin storage cleared",
  "Plugin storage conflict": "Plugin storage conflict",
  'Plugin storage key "{label}" changed in the cloud.\n\nLocal: {local}\nCloud: {cloud}':
    'Plugin storage key "{label}" changed in the cloud.\n\nLocal: {local}\nCloud: {cloud}',
  "prefs.layout.dpadLeft": "D-pad left",
  "Request timed out": "Request timed out",
  "Reset defaults": "Reset defaults",
  "Reset layout": "Reset layout",
  "Reset all settings for this game to their defaults?": "Reset all settings for this game to their defaults?",
  "Replace this game's settings with the saved global defaults?": "Replace this game's settings with the saved global defaults?",
  "Saved global defaults": "Saved global defaults",
  "Failed to save global defaults": "Failed to save global defaults",
  "Resume sync": "Resume sync",
  "Return to manager": "Return to manager",
  Right: "Right",
  "Right shoulder RB": "Right shoulder RB",
  "Right stick R3": "Right stick R3",
  "Right trigger RT": "Right trigger RT",
  "Runtime session expired; restart the game from the manager": "Runtime session expired; restart the game from the manager",
  "Runtime settings": "Runtime settings",
  Save: "Save",
  "Save ": "Save ",
  "Save conflict": "Save conflict",
  "Save conflict · Click to resolve": "Save conflict · Click to resolve",
  "Save sync": "Save sync",
  "Save sync conflict": "Save sync conflict",
  "Session expired": "Session expired",
  "Session expired · Return to manager": "Session expired · Return to manager",
  "Settings are saved per account and game in the cloud and restored on other devices. Key mappings only affect the runtime pads and never modify game files.":
    "Settings are saved per account and game in the cloud and restored on other devices. Key mappings only affect the runtime pads and never modify game files.",
  "Settings categories": "Settings categories",
  "Show F5/F8 debug keys": "Show F5/F8 debug keys",
  "Show or hide touch controls": "Show or hide touch controls",
  Small: "Small",
  "Small (more sensitive)": "Small (more sensitive)",
  "Sync & config": "Sync & config",
  "Sync and display": "Sync and display",
  "Sync error": "Sync error",
  "Sync failed · Click to retry": "Sync failed · Click to retry",
  "Sync failed: ": "Sync failed: ",
  "Sync now": "Sync now",
  "Sync paused": "Sync paused",
  "Sync paused · Click to resume": "Sync paused · Click to resume",
  "Sync requested": "Sync requested",
  Synced: "Synced",
  Syncing: "Syncing",
  "Syncing saves": "Syncing saves",
  "Syncing saves…": "Syncing saves…",
  "Text content is identical (byte/encoding differs)": "Text content is identical (byte/encoding differs)",
  "This save file was changed on another page, device or in the manager. Cloud sync is paused to avoid overwriting newer progress:":
    "This save file was changed on another page, device or in the manager. Cloud sync is paused to avoid overwriting newer progress:",
  "This game is outside its availability window": "This game is outside its availability window",
  "This save has been deleted in the cloud. You can recreate it with the local version, or discard local changes and reload.":
    "This save has been deleted in the cloud. You can recreate it with the local version, or discard local changes and reload.",
  "Tip: when multiple tabs play the same game, usually only the last page that saved can sync directly. Download the cloud version before overwriting if you want a backup.":
    "Tip: when multiple tabs play the same game, usually only the last page that saved can sync directly. Download the cloud version before overwriting if you want a backup.",
  "Touch button sizes": "Touch button sizes",
  "Touch control opacity": "Touch control opacity",
  "Touch control size": "Touch control size",
  "Touch controls": "Touch controls",
  "Touch game controls": "Touch game controls",
  "Touch key mapping": "Touch key mapping",
  "Touch keys": "Touch keys",
  "Unlock orientation": "Unlock orientation",
  Up: "Up",
  "Use cloud version": "Use cloud version",
  XL: "XL",
  XS: "XS",
} as const;

export type MessageKey = keyof typeof en;

export const zh: Record<MessageKey, string> = {
  " bytes (binary content)": " 字节（二进制内容）",
  " bytes / cloud ": " 字节 / 云端 ",
  " was modified in the cloud by another page or device": " 在云端已被其他页面或设备修改",
  ". You can overwrite the cloud with this page's local version (older revisions stay in history), or download the cloud version/local copy before reloading.":
    "。可以直接用当前页面的本地版本覆盖云端（旧版本仍会保留在历史记录里），也可以先下载云端版本或本地副本再重新加载。",
  "{count} more save conflicts will appear after this one. ": "还有 {count} 个存档冲突将在处理后依次显示。",
  "<deleted>": "<删除>",
  "A Confirm": "A 确认",
  "Action buttons": "动作键",
  "Also save as default for all games": "保存时同时设为所有游戏默认",
  "Always on": "始终显示",
  "Apply pasted settings": "应用粘贴的配置",
  Auto: "自动",
  "Auto-merged cloud and local changes: ": "已自动合并云端与本地修改：",
  "Available: {from} – {to}": "开放时间：{from} – {to}",
  "Available from: {time}": "开放时间：{time} 起",
  "Available until: {time}": "开放时间：截至 {time}",
  "Back to manager": "返回管理器",
  "B Cancel": "B 取消",
  "Back/Y button": "返回键 Back/Y",
  "Built-in cheat menu is unavailable; it may be disabled for this game.": "未检测到内置作弊菜单，可能已被管理员禁用。",
  Cancel: "取消",
  Cheat: "作弊",
  "Clear all plugin storage (localStorage/IndexedDB cloud data) for this account and game? This cannot be undone.":
    "确定清除该游戏在当前账号下的全部插件存储（localStorage/IndexedDB 云端数据）吗？此操作不可撤销。",
  "Clear plugin storage": "清除插件存储",
  "Click anywhere to enable sound": "点击画面任意位置以启用声音",
  "Click Export saved settings to generate text, or paste a preset and click Apply (only fields present in the preset are overwritten)":
    "点击“导出已保存配置”生成文本，或粘贴配置后点击“应用粘贴的配置”（仅覆盖配置中出现的字段）",
  "Click to resolve": "点击处理",
  Close: "关闭",
  Cloud: "云端",
  "Cloud currently has v": "云端当前为 v",
  "Cloud save status": "云端存档状态",
  "Cloud saves updated: ": "检测到云端存档更新：",
  "Cloud synced": "云端已同步",
  "Cloud version not found": "云端版本不存在",
  Compare: "对比差异",
  "Compare failed, click to retry": "对比失败，点击重试",
  "Comparing…": "正在对比…",
  Confirm: "确认",
  Conflict: "存档冲突",
  "Copied to clipboard": "已复制到剪贴板",
  "Custom extra keys (code:label, comma separated)": "自定义额外按键（键码:标签，逗号分隔）",
  "D-pad": "方向键",
  "D-pad down": "方向：下",
  "D-pad left": "方向：左",
  "D-pad right": "方向：右",
  "D-pad right (left-handed)": "方向键在右（左手布局）",
  "D-pad up": "方向：上",
  "Defaults and cleanup": "默认与清理",
  Disabled: "已禁用",
  "Discard local changes and reload": "放弃本地并重新加载",
  "Discard unsynced changes from this page and reload?": "确定放弃当前页面尚未同步的更改并重新加载吗？",
  Done: "完成",
  "Done editing layout": "完成布局调整",
  Down: "下",
  "Download cloud version": "下载云端版本",
  "Download local copy": "下载本地副本",
  "Drag the D-pad/action groups to reposition, then tap Done": "拖动方向键/动作键区域调整位置，完成后点击顶部“完成”",
  "Enter fullscreen": "进入全屏",
  entries: "项",
  "Exit fullscreen": "退出全屏",
  "Export saved settings": "导出已保存配置",
  "Failed to clear plugin storage": "清除插件存储失败",
  Fast: "加速",
  "Fetch failed, click to retry": "获取失败，点击重试",
  "Fetching cloud version…": "正在获取云端版本…",
  "Filled text box — copy manually": "已填入文本框，请手动复制",
  "First differing byte offset: ": "首个差异字节偏移：",
  "Fullscreen unsupported": "当前浏览器不支持全屏",
  Gamepad: "手柄",
  "Gamepad A": "手柄 A",
  "Gamepad B": "手柄 B",
  "Gamepad connected": "已连接游戏手柄",
  "Gamepad disconnected": "游戏手柄已断开",
  "Gamepad Down": "手柄下",
  "Gamepad Left": "手柄左",
  "Gamepad Right": "手柄右",
  "Gamepad Start": "手柄 Start",
  "Gamepad stick deadzone": "手柄摇杆死区",
  "Gamepad Up": "手柄上",
  "Gamepad vibration": "手柄震动反馈",
  "Gamepad X": "手柄 X",
  Gamepads: "手柄",
  General: "常规",
  Hidden: "隐藏",
  "Hide settings gear (immersive)": "隐藏设置按钮（沉浸模式）",
  "Hide sync status pill": "隐藏同步状态条",
  High: "高",
  Hold: "按住",
  "Import / export settings": "配置导入/导出",
  "Invalid preset": "配置格式无效",
  "Landscape mode works best": "横屏游玩体验更佳",
  Large: "大",
  "Large (less drift)": "大（防漂移）",
  "Last synced": "上次同步",
  Left: "左",
  "Left shoulder LB": "左肩键 LB",
  "Left stick L3": "左摇杆按下 L3",
  "Left trigger LT": "左扳机 LT",
  "Load global defaults": "载入全局默认",
  "Loading runtime status…": "正在读取运行状态…",
  Local: "本地",
  "Local ": "本地 ",
  "Lock failed (fullscreen required)": "方向锁定失败（需全屏）",
  "Lock landscape": "锁定横屏",
  Low: "低",
  Medium: "中",
  Menu: "菜单",
  "Move touch controls": "调整触屏布局",
  "Native gamepad (Gamepad API)": "原生手柄（Gamepad API）",
  "Native gamepad mapping (overrides touch keys)": "原生手柄映射（可覆盖触屏键位）",
  "Network error": "网络错误",
  "No changes yet": "暂无变化",
  "No global defaults saved": "尚未设置全局默认",
  None: "未连接",
  Normal: "中",
  "Open cheat menu": "打开作弊菜单",
  "Orientation lock unsupported": "当前浏览器不支持方向锁定",
  "Overwrite cloud with local": "用本地版本覆盖云端",
  "Overwrite cloud with local version": "用本地版本覆盖云端",
  "Overwrite the cloud save with the local version from this page?": "确定用当前页面的本地版本覆盖云端存档吗？",
  Pad: "手柄",
  "Pad layout": "手柄布局",
  "Pause sync": "暂停同步",
  Paused: "已暂停",
  Pending: "待上传",
  "Plugin storage": "插件存储",
  "Plugin storage cleared": "已清除插件存储数据",
  "Plugin storage conflict": "插件存储冲突",
  'Plugin storage key "{label}" changed in the cloud.\n\nLocal: {local}\nCloud: {cloud}':
    '插件存储键 "{label}" 在云端已被修改。\n\n本地：{local}\n云端：{cloud}',
  "prefs.layout.dpadLeft": "方向键在左",
  "Request timed out": "请求超时",
  "Reset defaults": "恢复默认设置",
  "Reset layout": "重置布局",
  "Reset all settings for this game to their defaults?": "确定把本游戏的全部设置恢复为默认值吗？",
  "Replace this game's settings with the saved global defaults?": "确定用已保存的全局默认设置替换当前游戏的设置吗？",
  "Saved global defaults": "已保存为全局默认设置",
  "Failed to save global defaults": "保存全局默认设置失败",
  "Resume sync": "继续同步",
  "Return to manager": "返回管理器",
  Right: "右",
  "Right shoulder RB": "右肩键 RB",
  "Right stick R3": "右摇杆按下 R3",
  "Right trigger RT": "右扳机 RT",
  "Runtime session expired; restart the game from the manager": "运行会话已过期，请回到管理器重新启动游戏",
  "Runtime settings": "运行设置",
  Save: "保存",
  "Save ": "存档 ",
  "Save conflict": "存档冲突",
  "Save conflict · Click to resolve": "存档冲突 · 点击处理",
  "Save sync": "存档同步",
  "Save sync conflict": "存档同步冲突",
  "Session expired": "会话已过期",
  "Session expired · Return to manager": "会话已过期 · 返回管理器",
  "Settings are saved per account and game in the cloud and restored on other devices. Key mappings only affect the runtime pads and never modify game files.":
    "设置会按账号与游戏保存到云端，换设备后自动恢复。按键映射仅影响运行时虚拟手柄与原生手柄，不修改游戏文件。",
  "Settings categories": "设置分类",
  "Show F5/F8 debug keys": "显示 F5/F8 调试键",
  "Show or hide touch controls": "显示或隐藏触屏按键",
  Small: "小",
  "Small (more sensitive)": "小（更灵敏）",
  "Sync & config": "同步与配置",
  "Sync and display": "同步与画面",
  "Sync error": "同步失败",
  "Sync failed · Click to retry": "同步失败 · 点击重试",
  "Sync failed: ": "同步失败：",
  "Sync now": "立即同步",
  "Sync paused": "同步已暂停",
  "Sync paused · Click to resume": "同步已暂停 · 点击继续",
  "Sync requested": "已触发同步",
  Synced: "已同步",
  Syncing: "同步中",
  "Syncing saves": "正在同步存档",
  "Syncing saves…": "正在同步存档…",
  "Text content is identical (byte/encoding differs)": "文本内容相同（字节或编码存在差异）",
  "This save file was changed on another page, device or in the manager. Cloud sync is paused to avoid overwriting newer progress:":
    "这个存档文件已在其他页面、设备或管理端被修改，为避免覆盖较新的进度，云端同步已暂停：",
  "This game is outside its availability window": "该游戏当前不在开放时间内",
  "This save has been deleted in the cloud. You can recreate it with the local version, or discard local changes and reload.":
    "云端当前已删除该存档。你可以用本地版本重新创建它，或放弃本地更改并重新加载。",
  "Tip: when multiple tabs play the same game, usually only the last page that saved can sync directly. Download the cloud version before overwriting if you want a backup.":
    "提示：多个标签页同时游玩同一游戏时，通常只有最后保存的页面能直接同步成功。覆盖前可先下载云端版本备份。",
  "Touch button sizes": "触屏单键大小",
  "Touch control opacity": "触屏按键透明度",
  "Touch control size": "触屏按键大小",
  "Touch controls": "触屏手柄",
  "Touch game controls": "触屏游戏控制",
  "Touch key mapping": "触屏按键映射",
  "Touch keys": "触屏按键",
  "Unlock orientation": "解除方向锁定",
  Up: "上",
  "Use cloud version": "采用云端版本",
  XL: "特大",
  XS: "特小",
};

const catalogs: Record<string, Record<string, string>> = { en, zh, ja, "zh-tw": zhTW };
let overrideLocale: string | null = null;

function normalizeLocale(locale: string): string {
  return locale.trim().toLowerCase().replace(/_/g, "-");
}

function isTraditionalChinese(locale: string): boolean {
  return locale.includes("tw") || locale.includes("hk") || locale.includes("mo") || locale.includes("hant");
}

function catalogFor(locale: string): Record<string, string> | undefined {
  const lower = normalizeLocale(locale);
  if (catalogs[lower]) return catalogs[lower];
  const base = lower.split("-")[0];
  if (base === "zh") return isTraditionalChinese(lower) ? catalogs["zh-tw"] : catalogs.zh;
  return catalogs[base];
}

export function detectRuntimeLocale(): string {
  try {
    const langs =
      typeof navigator !== "undefined"
        ? navigator.languages && navigator.languages.length
          ? navigator.languages
          : [navigator.language || ""]
        : [];
    for (const lang of langs) {
      const lower = normalizeLocale(String(lang || ""));
      if (lower.startsWith("zh")) return isTraditionalChinese(lower) ? "zh-TW" : "zh";
      if (lower.startsWith("ja")) return "ja";
      if (lower.startsWith("en")) return "en";
    }
  } catch {
    // Ignore unavailable navigator in non-browser environments.
  }
  return "zh";
}

export function currentRuntimeLocale(): string {
  return overrideLocale ?? detectRuntimeLocale();
}

export function setRuntimeLocale(locale: string | null): void {
  overrideLocale = locale;
}

// registerMessageCatalog registers/merges translations for an additional
// locale (for example "ko") without touching call sites.
export function registerMessageCatalog(locale: string, messages: Record<string, string>): void {
  const key = normalizeLocale(locale);
  catalogs[key] = { ...(catalogs[key] ?? {}), ...messages };
}

export function t(key: MessageKey, vars?: Record<string, string | number>): string {
  const locale = normalizeLocale(currentRuntimeLocale());
  const catalog = catalogFor(locale) ?? {};
  let msg = catalog[key] ?? en[key] ?? key;
  if (vars) {
    msg = msg.replace(/\{(\w+)\}/g, (match, name) => (Object.prototype.hasOwnProperty.call(vars, name) ? String(vars[name]) : match));
  }
  return msg;
}
