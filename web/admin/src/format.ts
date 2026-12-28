import { locale, t } from "./i18n";

function localeTag(): string {
  if (locale.value === "en") return "en-US";
  if (locale.value === "ja") return "ja-JP";
  if (locale.value === "zh-TW") return "zh-TW";
  return "zh-CN";
}

export function formatBytes(n: number): string {
  if (!n) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(2)} MB`;
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

export function formatDuration(sec: number): string {
  if (!sec) return t("{sec} 秒", { sec: 0 });
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (h > 0) return m > 0 ? t("{h} 小时 {m} 分", { h, m }) : t("{h} 小时", { h });
  if (m > 0) return t("{m} 分钟", { m });
  return t("{sec} 秒", { sec });
}

export function formatDateTime(ts: number | null | undefined, options: { fallback?: string; seconds?: boolean } = {}): string {
  if (!ts) return options.fallback ?? "—";
  const date = new Date(ts * 1000).toLocaleString(localeTag(), {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    ...(options.seconds ? { second: "2-digit" } : {}),
    hour12: false,
  });
  return date;
}

export function formatDate(ts: number | null | undefined, fallback = "—"): string {
  if (!ts) return fallback;
  return new Date(ts * 1000).toLocaleDateString(localeTag(), {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  });
}

export function formatTimeAgo(ts: number | null | undefined): string {
  if (!ts) return t("尚未游玩");
  const date = new Date(ts * 1000);
  const diff = Date.now() - date.getTime();
  if (diff < 60_000) return t("刚刚");
  if (diff < 3_600_000) {
    return t("{n} 分钟前", { n: Math.floor(diff / 60_000) });
  }
  if (diff < 86_400_000) {
    return t("{n} 小时前", { n: Math.floor(diff / 3_600_000) });
  }
  if (diff < 7 * 86_400_000) {
    return t("{n} 天前", { n: Math.floor(diff / 86_400_000) });
  }
  return formatDate(ts);
}
