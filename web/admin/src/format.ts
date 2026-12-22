import { locale, t } from "./i18n";

function localeTag(): string {
  return locale.value === "en" ? "en-US" : "zh-CN";
}

export function formatBytes(n: number): string {
  if (!n) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(2)} MB`;
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

export function formatDuration(sec: number): string {
  if (!sec) return t("0 分钟");
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (locale.value === "en") {
    if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`;
    if (m > 0) return `${m}m`;
    return `${sec}s`;
  }
  if (h > 0) return m > 0 ? `${h} 小时 ${m} 分` : `${h} 小时`;
  if (m > 0) return `${m} 分钟`;
  return `${sec} 秒`;
}

export function formatDateTime(
  ts: number | null | undefined,
  options: { fallback?: string; seconds?: boolean } = {},
): string {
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
    const minutes = Math.floor(diff / 60_000);
    return locale.value === "en" ? `${minutes}m ago` : `${minutes} 分钟前`;
  }
  if (diff < 86_400_000) {
    const hours = Math.floor(diff / 3_600_000);
    return locale.value === "en" ? `${hours}h ago` : `${hours} 小时前`;
  }
  if (diff < 7 * 86_400_000) {
    const days = Math.floor(diff / 86_400_000);
    return locale.value === "en" ? `${days}d ago` : `${days} 天前`;
  }
  return formatDate(ts);
}
