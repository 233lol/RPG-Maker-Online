import { locale, t } from "./i18n";
import type { SaveMeta } from "./types";

export function splitTags(tags: string): string[] {
  return tags
    .split(/[,，\s]+/)
    .map((tag) => tag.trim())
    .filter(Boolean);
}

export function tagList(tags: string): string[] {
  return splitTags(tags).slice(0, 6);
}

export function reasonLabel(reason: string): string {
  switch (reason) {
    case "game":
      return t("游戏内保存");
    case "import":
      return t("管理器导入");
    case "import-local":
      return t("原目录导入");
    case "restore":
      return t("历史恢复");
    case "snapshot":
      return t("快照回滚");
    default:
      return reason || t("保存");
  }
}

export function kindLabel(kind?: string): string {
  switch (kind) {
    case "slot":
      return t("存档槽位");
    case "autosave":
      return t("自动存档");
    case "config":
      return t("配置");
    case "global":
      return t("全局读档信息");
    case "other":
      return t("插件数据");
    default:
      return t("文件");
  }
}

export function slotLabel(s: SaveMeta): string {
  switch (s.kind) {
    case "slot":
      return locale.value === "en"
        ? `Slot ${s.slot ?? "?"}${s.backup ? " · Backup" : ""}`
        : `槽位 ${s.slot ?? "?"}${s.backup ? " · 备份" : ""}`;
    case "autosave":
      return t("自动存档");
    case "config":
      return t("配置");
    case "global":
      return t("全局读档信息");
    case "other":
      return t("插件数据");
    default:
      return s.name;
  }
}

export function saveSummary(s: SaveMeta): string[] {
  const parts: string[] = [];
  if (s.playtime) parts.push(`${t("游玩")} ${s.playtime}`);
  if (s.location) parts.push(s.location);
  if (s.characters && s.characters.length) parts.push(s.characters.join(" / "));
  if (s.unparsed) parts.push(t("未识别存档格式"));
  return parts;
}

export function levelLabel(level: string): string {
  if (level === "error") return t("错误");
  if (level === "warn") return t("警告");
  return t("信息");
}
