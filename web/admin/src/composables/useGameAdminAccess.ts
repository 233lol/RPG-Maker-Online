import { computed, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { api } from "../api";
import type { EventItem, User, UserGroup } from "../types";
import { t } from "../i18n";

// Pure access-selection comparison helpers used by the admin access editor.
export function normalizeIds(ids: number[]): number[] {
  return [...new Set(ids)].sort((a, b) => a - b);
}

export function sameIds(a: number[], b: number[]): boolean {
  const left = normalizeIds(a);
  const right = normalizeIds(b);
  return left.length === right.length && left.every((id, index) => id === right[index]);
}

export interface GameAdminAccessOptions {
  onAccessChanged?: () => void;
}

export function useGameAdminAccess(gameId: () => number, options: GameAdminAccessOptions = {}) {
  const events = ref<EventItem[]>([]);
  const eventLevel = ref("all");
  const eventsHasMore = ref(false);
  const eventsLoading = ref(false);

  const compatModules = ref<{ module: string; count: number; last_at: number }[]>([]);
  const compatRequires = ref<{ module: string; count: number; support: string; files?: string[] }[]>([]);
  const compatWarnings = computed(() => compatRequires.value.filter((m) => m.support !== "full"));
  const compatLoading = ref(false);
  const compatSaving = ref(false);
  const compatDisableCheat = ref(false);
  const compatDisableSaves = ref(false);
  const compatMaxSaveMB = ref(0);
  const compatSaveQuotaMB = ref(0);
  const compatHistoryKeep = ref(0);
  const compatSnapshotLimit = ref(0);
  const compatContentFiles = ref("");
  const compatAvailableFrom = ref<number | null>(null);
  const compatAvailableUntil = ref<number | null>(null);
  const compatDefaultPrefs = ref("");
  let loadedDefaultPrefs = "";
  let loadedDisableSaves = false;
  let loadedMaxSaveMB = 0;
  let loadedSaveQuotaMB = 0;
  let loadedHistoryKeep = 0;
  let loadedSnapshotLimit = 0;
  let loadedContentFiles = "";
  let loadedAvailableFrom = 0;
  let loadedAvailableUntil = 0;
  const compatHasEmbeddedCheat = ref(false);
  const compatProfile = ref<{
    level: string;
    missing_modules: string[];
    unsupported_modules: string[];
    partial_modules: string[];
    external_modules: string[];
    recommendations: string[];
  } | null>(null);

  const accessMode = ref<"public" | "restricted">("public");
  const accessUserIds = ref<number[]>([]);
  const accessGroupIds = ref<number[]>([]);
  const accessLoadedMode = ref<"public" | "restricted">("public");
  const accessLoadedIds = ref<number[]>([]);
  const accessLoadedGroupIds = ref<number[]>([]);
  const accessUsers = ref<User[]>([]);
  const accessGroups = ref<UserGroup[]>([]);
  let accessOptionsLoaded = false;
  let accessOptionsPromise: Promise<void> | null = null;
  const accessLoading = ref(false);
  const accessSaving = ref(false);
  const assignableUsers = computed(() => accessUsers.value.filter((u) => u.role !== "admin"));
  const assignableGroups = computed(() => [...accessGroups.value].sort((a, b) => a.name.localeCompare(b.name, "zh-Hans-CN")));
  const accessDirty = computed(
    () =>
      accessMode.value !== accessLoadedMode.value ||
      (accessMode.value === "restricted" &&
        (!sameIds(accessUserIds.value, accessLoadedIds.value) || !sameIds(accessGroupIds.value, accessLoadedGroupIds.value)))
  );

  async function loadAccessOptions(): Promise<void> {
    if (accessOptionsLoaded) return;
    if (accessOptionsPromise) return accessOptionsPromise;
    accessOptionsPromise = (async () => {
      const [userRes, groupRes] = await Promise.all([
        api<{ users: User[] }>("/admin/users"),
        api<{ groups: UserGroup[] }>("/admin/groups"),
      ]);
      accessUsers.value = userRes.users || [];
      accessGroups.value = groupRes.groups || [];
      accessOptionsLoaded = true;
    })().finally(() => {
      accessOptionsPromise = null;
    });
    return accessOptionsPromise;
  }
  watch(accessMode, (mode) => {
    if (mode === "restricted" && accessOptionsLoaded === false && accessOptionsPromise === null) {
      void loadAccessOptions().catch(() => {});
    }
  });

  let accessSeq = 0;
  let eventsSeq = 0;
  async function loadAccess() {
    const seq = ++accessSeq;
    accessLoading.value = true;
    try {
      const access = await api<{ access_mode: string; user_ids: number[]; group_ids: number[] }>(`/admin/games/${gameId()}/access`);
      if (seq !== accessSeq) return;
      const wasDirty = accessDirty.value;
      const mode = access.access_mode === "restricted" ? "restricted" : "public";
      if (mode === "restricted") await loadAccessOptions();
      if (seq !== accessSeq || wasDirty) return;
      const eligibleUsers = new Set(assignableUsers.value.map((u) => u.id));
      const eligibleGroups = new Set(accessGroups.value.map((g) => g.id));
      const ids = normalizeIds((access.user_ids || []).filter((id) => eligibleUsers.has(id)));
      const groupIds = normalizeIds((access.group_ids || []).filter((id) => eligibleGroups.has(id)));
      accessMode.value = mode;
      accessUserIds.value = [...ids];
      accessGroupIds.value = [...groupIds];
      accessLoadedMode.value = mode;
      accessLoadedIds.value = [...ids];
      accessLoadedGroupIds.value = [...groupIds];
    } catch (e: any) {
      if (seq === accessSeq) ElMessage.error(e?.message || t("读取访问权限失败"));
    } finally {
      if (seq === accessSeq) accessLoading.value = false;
    }
  }

  async function saveAccess() {
    accessSaving.value = true;
    try {
      if (accessMode.value === "restricted") await loadAccessOptions();
      const userIds = accessMode.value === "restricted" ? normalizeIds(accessUserIds.value) : [];
      const groupIds = accessMode.value === "restricted" ? normalizeIds(accessGroupIds.value) : [];
      const res = await api<{ access_mode: string; user_ids: number[]; group_ids: number[] }>(`/admin/games/${gameId()}/access`, {
        method: "PUT",
        body: { access_mode: accessMode.value, user_ids: userIds, group_ids: groupIds },
      });
      const mode = res.access_mode === "restricted" ? "restricted" : "public";
      const eligibleUsers = new Set(assignableUsers.value.map((u) => u.id));
      const eligibleGroups = new Set(accessGroups.value.map((g) => g.id));
      const ids = normalizeIds((res.user_ids || []).filter((id) => eligibleUsers.has(id)));
      const nextGroupIds = normalizeIds((res.group_ids || []).filter((id) => eligibleGroups.has(id)));
      accessMode.value = mode;
      accessUserIds.value = [...ids];
      accessGroupIds.value = [...nextGroupIds];
      accessLoadedMode.value = mode;
      accessLoadedIds.value = [...ids];
      accessLoadedGroupIds.value = [...nextGroupIds];
      ElMessage.success(t("访问权限已更新"));
      options.onAccessChanged?.();
    } catch (e: any) {
      ElMessage.error(e?.message || t("保存访问权限失败"));
    } finally {
      accessSaving.value = false;
    }
  }

  async function loadCompat() {
    compatLoading.value = true;
    try {
      const res = await api<{
        missing_modules: { module: string; count: number; last_at: number }[];
        static_requires?: { module: string; count: number; support: string; files?: string[] }[];
        runtime_config: {
          disable_cheat?: boolean;
          disable_saves?: boolean;
          max_save_mb?: number;
          save_quota_mb?: number;
          history_keep?: number;
          snapshot_limit?: number;
          content_check_files?: string[];
          available_from?: number;
          available_until?: number;
          default_prefs?: Record<string, unknown>;
        };
        has_embedded_cheat?: boolean;
        profile?: typeof compatProfile.value;
      }>(`/admin/games/${gameId()}/compat`);
      compatModules.value = res.missing_modules || [];
      compatRequires.value = res.static_requires || [];
      compatProfile.value = res.profile || null;
      compatDisableCheat.value = !!res.runtime_config?.disable_cheat;
      compatDisableSaves.value = !!res.runtime_config?.disable_saves;
      compatMaxSaveMB.value = Number(res.runtime_config?.max_save_mb) || 0;
      compatSaveQuotaMB.value = Number(res.runtime_config?.save_quota_mb) || 0;
      compatHistoryKeep.value = Number(res.runtime_config?.history_keep) || 0;
      loadedDisableSaves = compatDisableSaves.value;
      loadedMaxSaveMB = compatMaxSaveMB.value;
      loadedSaveQuotaMB = compatSaveQuotaMB.value;
      loadedHistoryKeep = compatHistoryKeep.value;
      compatSnapshotLimit.value = Number(res.runtime_config?.snapshot_limit) || 0;
      loadedSnapshotLimit = compatSnapshotLimit.value;
      compatContentFiles.value = (res.runtime_config?.content_check_files || []).join("\n");
      loadedContentFiles = compatContentFiles.value;
      loadedAvailableFrom = Number(res.runtime_config?.available_from) || 0;
      loadedAvailableUntil = Number(res.runtime_config?.available_until) || 0;
      compatAvailableFrom.value = loadedAvailableFrom > 0 ? loadedAvailableFrom * 1000 : null;
      compatAvailableUntil.value = loadedAvailableUntil > 0 ? loadedAvailableUntil * 1000 : null;
      const prefsObj = res.runtime_config?.default_prefs;
      compatDefaultPrefs.value = prefsObj && Object.keys(prefsObj).length ? JSON.stringify(prefsObj, null, 2) : "";
      loadedDefaultPrefs = compatDefaultPrefs.value.trim();
      compatHasEmbeddedCheat.value = !!res.has_embedded_cheat;
    } catch (e: any) {
      ElMessage.error(e?.message || t("读取兼容性诊断失败"));
    } finally {
      compatLoading.value = false;
    }
  }

  async function saveCompatConfig() {
    compatSaving.value = true;
    try {
      const body: Record<string, unknown> = { disable_cheat: compatDisableCheat.value };
      if (compatDisableSaves.value !== loadedDisableSaves) body.disable_saves = compatDisableSaves.value;
      const maxSaveMB = Math.max(0, Math.floor(Number(compatMaxSaveMB.value) || 0));
      if (maxSaveMB !== loadedMaxSaveMB) body.max_save_mb = maxSaveMB;
      const saveQuotaMB = Math.max(0, Math.floor(Number(compatSaveQuotaMB.value) || 0));
      if (saveQuotaMB !== loadedSaveQuotaMB) body.save_quota_mb = saveQuotaMB;
      const historyKeep = Math.max(0, Math.floor(Number(compatHistoryKeep.value) || 0));
      if (historyKeep !== loadedHistoryKeep) body.history_keep = historyKeep;
      const snapshotLimit = Math.max(0, Math.floor(Number(compatSnapshotLimit.value) || 0));
      if (snapshotLimit !== loadedSnapshotLimit) body.snapshot_limit = snapshotLimit;
      const contentFiles = compatContentFiles.value
        .split(/[\n,]/)
        .map((s) => s.trim())
        .filter(Boolean);
      if (contentFiles.join("\n") !== loadedContentFiles.split("\n").filter(Boolean).join("\n")) {
        body.content_check_files = contentFiles;
      }
      const fromSec = compatAvailableFrom.value ? Math.floor(Number(compatAvailableFrom.value) / 1000) : 0;
      const untilSec = compatAvailableUntil.value ? Math.floor(Number(compatAvailableUntil.value) / 1000) : 0;
      if (fromSec !== loadedAvailableFrom) body.available_from = fromSec;
      if (untilSec !== loadedAvailableUntil) body.available_until = untilSec;
      const prefsText = compatDefaultPrefs.value.trim();
      let prefsObj: Record<string, unknown> = {};
      if (prefsText) {
        try {
          const parsed = JSON.parse(prefsText);
          if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) throw new Error("not object");
          prefsObj = parsed;
        } catch {
          ElMessage.error(t("默认运行偏好必须是 JSON 对象"));
          compatSaving.value = false;
          return;
        }
      }
      if (prefsText !== loadedDefaultPrefs) body.default_prefs = prefsObj;
      await api(`/admin/games/${gameId()}/compat`, { method: "PATCH", body });
      loadedContentFiles = contentFiles.join("\n");
      loadedDefaultPrefs = prefsText;
      loadedAvailableFrom = fromSec;
      loadedAvailableUntil = untilSec;
      loadedDisableSaves = compatDisableSaves.value;
      loadedMaxSaveMB = maxSaveMB;
      compatMaxSaveMB.value = maxSaveMB;
      loadedSaveQuotaMB = saveQuotaMB;
      compatSaveQuotaMB.value = saveQuotaMB;
      loadedHistoryKeep = historyKeep;
      compatHistoryKeep.value = historyKeep;
      loadedSnapshotLimit = snapshotLimit;
      compatSnapshotLimit.value = snapshotLimit;
      ElMessage.success(t("运行配置已保存"));
    } catch (e: any) {
      ElMessage.error(e?.message || t("保存失败"));
    } finally {
      compatSaving.value = false;
    }
  }

  async function loadEvents(more = false) {
    const seq = ++eventsSeq;
    const level = eventLevel.value;
    const baseCount = events.value.length;
    eventsLoading.value = true;
    try {
      const params = new URLSearchParams({ limit: "20" });
      if (level !== "all") params.set("level", level);
      if (more && events.value.length) params.set("before_id", String(events.value[events.value.length - 1].id));
      const res = await api<{ events: EventItem[] }>(`/admin/games/${gameId()}/events?${params.toString()}`);
      if (seq !== eventsSeq) return;
      const list = res.events || [];
      if (more) events.value = [...events.value.slice(0, baseCount), ...list];
      else events.value = list;
      eventsHasMore.value = list.length >= 20;
    } catch (e: any) {
      if (seq === eventsSeq) ElMessage.error(e?.message || t("读取运行诊断失败"));
    } finally {
      if (seq === eventsSeq) eventsLoading.value = false;
    }
  }

  async function clearEvents() {
    try {
      await ElMessageBox.confirm(t("确定清空这个游戏的全部运行诊断记录吗？"), t("清空运行诊断"), {
        type: "warning",
        confirmButtonText: t("清空"),
        cancelButtonText: t("取消"),
      });
    } catch {
      return;
    }
    try {
      await api(`/admin/games/${gameId()}/events`, { method: "DELETE" });
      events.value = [];
      eventsHasMore.value = false;
      ElMessage.success(t("运行诊断已清空"));
    } catch (e: any) {
      ElMessage.error(e?.message || t("清空失败"));
    }
  }

  function setDetailEvents(list: EventItem[] | undefined) {
    events.value = list || [];
    eventsHasMore.value = (list?.length || 0) >= 20;
    eventLevel.value = "all";
  }

  function refreshAccessIfClean() {
    if (!accessDirty.value && !accessLoading.value && !accessSaving.value) void loadAccess();
  }

  return {
    events,
    eventLevel,
    eventsHasMore,
    eventsLoading,
    compatModules,
    compatRequires,
    compatWarnings,
    compatProfile,
    compatLoading,
    compatSaving,
    compatDisableCheat,
    compatDisableSaves,
    compatMaxSaveMB,
    compatSaveQuotaMB,
    compatHistoryKeep,
    compatSnapshotLimit,
    compatContentFiles,
    compatAvailableFrom,
    compatAvailableUntil,
    compatDefaultPrefs,
    compatHasEmbeddedCheat,
    accessMode,
    accessUserIds,
    accessGroupIds,
    accessLoading,
    accessSaving,
    assignableUsers,
    assignableGroups,
    accessDirty,
    loadAccess,
    saveAccess,
    loadCompat,
    saveCompatConfig,
    loadEvents,
    clearEvents,
    setDetailEvents,
    refreshAccessIfClean,
  };
}
