import { t } from "./i18n";

export type GameStatus = "" | "want" | "playing" | "completed" | "dropped";

export const GAME_STATUS_OPTIONS: GameStatus[] = ["", "want", "playing", "completed", "dropped"];

export function gameStatusLabel(status: string | undefined): string {
  switch (status) {
    case "want":
      return t("想玩");
    case "playing":
      return t("在玩");
    case "completed":
      return t("已通关");
    case "dropped":
      return t("搁置");
    default:
      return t("未标记");
  }
}

export function gameStatusTagType(status: string | undefined): "success" | "warning" | "info" | "danger" | "primary" {
  switch (status) {
    case "completed":
      return "success";
    case "playing":
      return "primary";
    case "want":
      return "info";
    case "dropped":
      return "warning";
    default:
      return "info";
  }
}

export function achievementTitle(id: string): string {
  switch (id) {
    case "first_play":
      return t("初次启程");
    case "play_1h":
      return t("小试牛刀");
    case "play_10h":
      return t("渐入佳境");
    case "play_100h":
      return t("百小时老玩家");
    case "complete_1":
      return t("首次通关");
    case "complete_5":
      return t("通关达人");
    case "favorite_5":
      return t("收藏家");
    case "review_3":
      return t("热心评论");
    case "snapshot_10":
      return t("时光收藏者");
    case "active_7d":
      return t("坚持不懈");
    case "variety_5":
      return t("多面手");
    default:
      return id;
  }
}

export function achievementDescription(id: string): string {
  switch (id) {
    case "first_play":
      return t("启动任意一款游戏");
    case "play_1h":
      return t("累计游玩 1 小时");
    case "play_10h":
      return t("累计游玩 10 小时");
    case "play_100h":
      return t("累计游玩 100 小时");
    case "complete_1":
      return t("通关 1 款游戏");
    case "complete_5":
      return t("通关 5 款游戏");
    case "favorite_5":
      return t("收藏 5 款游戏");
    case "review_3":
      return t("发表 3 条游戏评价");
    case "snapshot_10":
      return t("创建 10 个存档快照");
    case "active_7d":
      return t("在 7 个不同日期游玩过游戏");
    case "variety_5":
      return t("玩过 5 款不同游戏");
    default:
      return "";
  }
}
