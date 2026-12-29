<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from "vue";
import { useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { Refresh, Delete, Monitor, Warning, Search, ArrowDown } from "@element-plus/icons-vue";
import { api } from "../../api";
import { loadStorageBackends } from "../../admin_cache";
import { backoffPollDelay, waitForVisiblePollDelay } from "../../admin_poll";
import type { AdminGameQueryResponse, GameSummary, TrashGame } from "../../types";
import { t } from "../../i18n";
import { formatBytes, formatDateTime } from "../../format";

const emit = defineEmits<{ (e: "removed"): void }>();
const router = useRouter();
const games = ref<GameSummary[]>([]);
const loadingGames = ref(true);
const gamesError = ref("");
const accessFilter = ref<"all" | "public" | "restricted">("all");
const query = ref("");
const engineFilter = ref("all");
const storageFilter = ref("all");
const statusFilter = ref("all");
const healthFilter = ref("all");
const tagFilter = ref("");
const sortKey = ref("name");
const sortOrder = ref<"asc" | "desc">("asc");
const page = ref(1);
const pageSize = ref(20);
const total = ref(0);
const totalAll = ref(0);
const totalPages = ref(1);
const counts = ref({ all: 0, public: 0, restricted: 0 });
const tagOptions = ref<string[]>([]);
const filterResetKey = ref(0);
const hasActiveFilter = computed(
  () =>
    query.value.trim() !== "" ||
    engineFilter.value !== "all" ||
    storageFilter.value !== "all" ||
    statusFilter.value !== "all" ||
    healthFilter.value !== "all" ||
    tagFilter.value !== ""
);
const showingFiltered = computed(() => hasActiveFilter.value || accessFilter.value !== "all");
const publicCount = computed(() => counts.value.public);
const restrictedCount = computed(() => counts.value.restricted);
let searchTimer: ReturnType<typeof setTimeout> | null = null;
let loadSeq = 0;
const busyId = ref<number | null>(null);
const healthBusyId = ref<number | null>(null);
const healthChecking = ref(false);
const metadataRefreshing = ref(false);
const failedIcons = ref<Record<number, boolean>>({});
const selectedGameIds = ref<number[]>([]);
const batchVisible = ref(false);
const batchSaving = ref(false);
const batchForm = reactive({
  enabledMode: "keep" as "keep" | "enable" | "disable",
  accessMode: "keep" as "keep" | "public" | "restricted",
  tagsAdd: "",
  tagsRemove: "",
  clearTags: false,
  refresh: false,
  healthCheck: false,
  fetchMetadata: false,
  coverAction: "" as "" | "clear" | "fill" | "crop",
  coverAspect: "3:4",
  availableFrom: null as number | null,
  availableUntil: null as number | null,
  saveQuotaMB: 0,
  historyKeep: 0,
  maxSaveMB: 0,
  disableSavesMode: "keep" as "keep" | "true" | "false",
  disableCheatMode: "keep" as "keep" | "true" | "false",
  contentCheckFiles: "",
  clearContentCheckFiles: false,
});
const primaryBackendId = ref(0);
const removeDialogVisible = ref(false);
const removeTarget = ref<GameSummary | null>(null);
const deletePrimaryFiles = ref(false);
const removing = ref(false);
const trashVisible = ref(false);
const trashLoading = ref(false);
const trashGames = ref<TrashGame[]>([]);
const selectedTrashIds = ref<number[]>([]);
const trashTableKey = ref(0);
const trashBatchBusy = ref(false);
const trashBusyId = ref<number | null>(null);
const removeOnPrimary = computed(
  () => !!removeTarget.value && primaryBackendId.value > 0 && (removeTarget.value.storage_backend_id || 0) === primaryBackendId.value
);

async function loadPrimaryBackend() {
  try {
    const res = await loadStorageBackends();
    primaryBackendId.value = res.primary_backend_id ?? res.default_backend_id ?? 0;
  } catch {
    /* ignore: older servers may not expose primary backend info */
  }
}

function onGameSelectionChange(rows: GameSummary[]) {
  selectedGameIds.value = rows.map((r) => r.id);
}

function openBatchDialog(rows: GameSummary[]) {
  if (!rows.length) {
    ElMessage.warning(t("请先勾选要操作的游戏"));
    return;
  }
  batchForm.enabledMode = "keep";
  batchForm.accessMode = "keep";
  batchForm.tagsAdd = "";
  batchForm.tagsRemove = "";
  batchForm.clearTags = false;
  batchForm.refresh = false;
  batchForm.healthCheck = false;
  batchForm.fetchMetadata = false;
  batchForm.coverAction = "";
  batchForm.coverAspect = "3:4";
  batchForm.availableFrom = null;
  batchForm.availableUntil = null;
  batchForm.saveQuotaMB = 0;
  batchForm.historyKeep = 0;
  batchForm.maxSaveMB = 0;
  batchForm.disableSavesMode = "keep";
  batchForm.disableCheatMode = "keep";
  batchForm.contentCheckFiles = "";
  batchForm.clearContentCheckFiles = false;
  batchVisible.value = true;
}

async function submitBatch() {
  if (
    batchForm.enabledMode === "keep" &&
    batchForm.accessMode === "keep" &&
    !batchForm.tagsAdd.trim() &&
    !batchForm.tagsRemove.trim() &&
    !batchForm.clearTags &&
    !batchForm.refresh &&
    !batchForm.healthCheck &&
    !batchForm.fetchMetadata &&
    !batchForm.coverAction &&
    !batchForm.availableFrom &&
    !batchForm.availableUntil &&
    !batchForm.saveQuotaMB &&
    !batchForm.historyKeep &&
    !batchForm.maxSaveMB &&
    batchForm.disableSavesMode === "keep" &&
    batchForm.disableCheatMode === "keep" &&
    !batchForm.contentCheckFiles.trim() &&
    !batchForm.clearContentCheckFiles
  ) {
    ElMessage.warning(t("没有需要修改的内容"));
    return;
  }
  batchSaving.value = true;
  try {
    const body: Record<string, unknown> = {
      ids: selectedGameIds.value,
      enabled: batchForm.enabledMode === "keep" ? null : batchForm.enabledMode === "enable",
      tags_add: batchForm.tagsAdd.trim(),
      tags_remove: batchForm.tagsRemove.trim(),
      clear_tags: batchForm.clearTags,
    };
    if (batchForm.accessMode !== "keep") body.access_mode = batchForm.accessMode;
    if (batchForm.refresh) body.refresh = true;
    if (batchForm.healthCheck) body.health_check = true;
    if (batchForm.fetchMetadata) body.fetch_metadata = true;
    if (batchForm.coverAction) {
      body.cover_action = batchForm.coverAction;
      if (batchForm.coverAction === "crop") body.cover_aspect = batchForm.coverAspect;
    }
    if (batchForm.availableFrom) body.available_from = Math.floor(Number(batchForm.availableFrom) / 1000);
    if (batchForm.availableUntil) body.available_until = Math.floor(Number(batchForm.availableUntil) / 1000);
    if (batchForm.saveQuotaMB) body.save_quota_mb = batchForm.saveQuotaMB;
    if (batchForm.historyKeep) body.history_keep = batchForm.historyKeep;
    if (batchForm.maxSaveMB) body.max_save_mb = batchForm.maxSaveMB;
    if (batchForm.disableSavesMode !== "keep") body.disable_saves = batchForm.disableSavesMode === "true";
    if (batchForm.disableCheatMode !== "keep") body.disable_cheat = batchForm.disableCheatMode === "true";
    if (batchForm.contentCheckFiles.trim()) {
      body.content_check_files = batchForm.contentCheckFiles
        .split(/[,，\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
    } else if (batchForm.clearContentCheckFiles) {
      body.content_check_files = [];
    }
    const res = await api<{ updated: number; results?: { id: number; name?: string; ok: boolean; error?: string }[] }>(
      "/admin/games/batch",
      { method: "POST", body }
    );
    const failures = (res.results || []).filter((item) => !item.ok);
    if (failures.length) {
      ElMessage.warning(
        t("已处理 {n} 个游戏，{failed} 个失败：{error}", {
          n: res.updated,
          failed: failures.length,
          error: failures[0].error || "",
        })
      );
    } else {
      ElMessage.success(t("已更新 {n} 个游戏", { n: res.updated }));
    }
    batchVisible.value = false;
    selectedGameIds.value = [];
    await loadGames(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量更新失败"));
  } finally {
    batchSaving.value = false;
  }
}

async function refreshAllMetadata() {
  const ids = selectedGameIds.value.slice();
  const scope = ids.length ? t("选中的 {n} 个游戏", { n: ids.length }) : t("所有已设置来源链接的游戏");
  try {
    await ElMessageBox.confirm(
      t("将按来源链接刷新{scope}的元数据，任务将在后台运行，可在任务中心查看进度。", { scope }),
      t("批量刷新元数据"),
      { confirmButtonText: t("开始刷新"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  metadataRefreshing.value = true;
  try {
    const body = ids.length ? { ids } : {};
    await api("/admin/games/metadata/refresh", { method: "POST", body });
    ElMessage.success(t("已在后台开始刷新元数据，可在任务中心查看进度"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("启动元数据刷新任务失败"));
  } finally {
    metadataRefreshing.value = false;
  }
}

function refreshAfterFilter() {
  selectedGameIds.value = [];
}

function applyFilter() {
  if (searchTimer) {
    clearTimeout(searchTimer);
    searchTimer = null;
  }
  page.value = 1;
  refreshAfterFilter();
  void loadGames(true);
}

function onSearchInput() {
  if (searchTimer) clearTimeout(searchTimer);
  searchTimer = setTimeout(() => {
    searchTimer = null;
    page.value = 1;
    refreshAfterFilter();
    void loadGames(true);
  }, 250);
}

function onSearchEnter() {
  if (searchTimer) {
    clearTimeout(searchTimer);
    searchTimer = null;
  }
  applyFilter();
}

function resetFilters() {
  query.value = "";
  engineFilter.value = "all";
  storageFilter.value = "all";
  statusFilter.value = "all";
  healthFilter.value = "all";
  tagFilter.value = "";
  accessFilter.value = "all";
  filterResetKey.value++;
  applyFilter();
}

function onPageChange(p: number) {
  if (p === page.value) return;
  page.value = p;
  selectedGameIds.value = [];
  void loadGames(true);
}

function onPageSizeChange(size: number) {
  pageSize.value = size;
  page.value = 1;
  selectedGameIds.value = [];
  void loadGames(true);
}

async function loadGames(silent = false) {
  const seq = ++loadSeq;
  if (!silent) loadingGames.value = true;
  gamesError.value = "";
  try {
    const params = new URLSearchParams();
    const q = query.value.trim();
    if (q) params.set("q", q);
    if (accessFilter.value !== "all") params.set("access", accessFilter.value);
    if (engineFilter.value !== "all") params.set("engine", engineFilter.value);
    if (storageFilter.value !== "all") params.set("storage", storageFilter.value);
    if (statusFilter.value !== "all") params.set("status", statusFilter.value);
    if (healthFilter.value !== "all") params.set("health", healthFilter.value);
    if (tagFilter.value) params.set("tag", tagFilter.value);
    params.set("sort", sortKey.value);
    params.set("order", sortOrder.value);
    params.set("page", String(page.value));
    params.set("page_size", String(pageSize.value));
    const res = await api<AdminGameQueryResponse>(`/admin/games/query?${params.toString()}`);
    if (seq !== loadSeq) return;
    total.value = res.total;
    totalAll.value = res.total_all;
    totalPages.value = Math.max(1, Math.ceil(res.total / Math.max(1, res.page_size)));
    counts.value = res.counts || { all: 0, public: 0, restricted: 0 };
    tagOptions.value = res.tags || [];
    if (res.games.length === 0 && res.total > 0 && page.value > totalPages.value) {
      page.value = totalPages.value;
      await loadGames(true);
      return;
    }
    games.value = res.games;
    selectedGameIds.value = [];
  } catch (e: any) {
    if (seq !== loadSeq) return;
    gamesError.value = e?.message || t("读取游戏列表失败");
    if (!silent) games.value = [];
  } finally {
    if (seq === loadSeq) loadingGames.value = false;
  }
}

async function toggleEnabled(g: GameSummary, enabled: boolean) {
  busyId.value = g.id;
  try {
    await api(`/games/${g.id}`, { method: "PATCH", body: { enabled } });
    g.enabled = enabled;
    ElMessage.success(enabled ? t("已启用") : t("已停用"));
    if (statusFilter.value !== "all") await loadGames(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    busyId.value = null;
  }
}

async function toggleAccess(g: GameSummary) {
  const currentlyRestricted = g.access_mode === "restricted";
  const nextMode = currentlyRestricted ? "public" : "restricted";
  try {
    await ElMessageBox.confirm(
      currentlyRestricted
        ? t("设为所有玩家后，该游戏当前单独配置的玩家与分组访问授权会被清空，所有玩家均可访问。")
        : t("设为指定玩家后，普通玩家将无法在游戏库看到或启动该游戏，直到在游戏详情中为指定玩家或用户分组授权；管理员始终可以访问。"),
      currentlyRestricted ? t("设为所有玩家") : t("设为指定玩家"),
      {
        type: "warning",
        confirmButtonText: t("继续"),
        cancelButtonText: t("取消"),
      }
    );
  } catch {
    return;
  }
  busyId.value = g.id;
  try {
    const res = await api<{ access_mode: string }>(`/admin/games/${g.id}/access`, {
      method: "PUT",
      body: { access_mode: nextMode, user_ids: [], group_ids: [] },
    });
    g.access_mode = res.access_mode === "restricted" ? "restricted" : "public";
    ElMessage.success(g.access_mode === "restricted" ? t("已将访问权限设为指定玩家") : t("已将访问权限设为所有玩家"));
    if (showingFiltered.value) await loadGames(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    busyId.value = null;
  }
}

async function checkHealth(g: GameSummary) {
  healthBusyId.value = g.id;
  try {
    const res = await api<{ health: GameSummary["health"] }>(`/admin/games/${g.id}/health`, { method: "POST" });
    g.health = res.health || null;
    if (res.health?.status === "ok") {
      ElMessage.success(t("健康检查通过"));
    } else {
      ElMessage.warning(t("健康检查发现异常：{message}", { message: res.health?.message || "" }));
    }
  } catch (e: any) {
    ElMessage.error(e?.message || t("健康检查失败"));
  } finally {
    healthBusyId.value = null;
  }
}

async function checkAllHealth() {
  if (healthChecking.value) return;
  healthChecking.value = true;
  try {
    interface HealthJob {
      id: string;
      status: string;
      checked: number;
      failed: number;
    }
    const started = await api<{ job: HealthJob }>("/admin/games/health/check/jobs", { method: "POST" });
    let job = started.job;
    let pollAttempt = 0;
    while (job.status === "running") {
      await waitForVisiblePollDelay(backoffPollDelay(pollAttempt, 400, 2500));
      const polled = await api<{ job: HealthJob }>(`/admin/games/health/check/jobs/${encodeURIComponent(job.id)}`);
      job = polled.job;
      pollAttempt++;
    }
    if (job.failed > 0) {
      ElMessage.warning(t("已检查 {checked} 个游戏，其中 {failed} 个异常", { checked: job.checked, failed: job.failed }));
    } else {
      ElMessage.success(t("已检查 {checked} 个游戏，全部正常", { checked: job.checked }));
    }
    await loadGames(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("健康检查失败"));
  } finally {
    healthChecking.value = false;
  }
}

async function refreshGame(g: GameSummary) {
  busyId.value = g.id;
  try {
    await api(`/admin/games/${g.id}/refresh`, { method: "POST" });
    ElMessage.success(t("已重新读取游戏元数据"));
    await loadGames(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("刷新失败"));
  } finally {
    busyId.value = null;
  }
}

function removeGame(g: GameSummary) {
  removeTarget.value = g;
  deletePrimaryFiles.value = false;
  removeDialogVisible.value = true;
}

async function confirmRemoveGame() {
  const g = removeTarget.value;
  if (!g || removing.value) return;
  removing.value = true;
  try {
    const hardDelete = deletePrimaryFiles.value && removeOnPrimary.value;
    const suffix = hardDelete ? "?delete_files=1" : "";
    await api(`/admin/games/${g.id}${suffix}`, { method: "DELETE" });
    ElMessage.success(hardDelete ? t("已移除游戏并删除主存储文件") : t("已移入回收站"));
    removeDialogVisible.value = false;
    removeTarget.value = null;
    await loadGames(true);
    emit("removed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("移除失败"));
  } finally {
    removing.value = false;
  }
}

async function loadTrash() {
  trashLoading.value = true;
  try {
    const res = await api<{ games: TrashGame[] }>("/admin/games/trash");
    trashGames.value = res.games || [];
    selectedTrashIds.value = [];
    trashTableKey.value++;
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取回收站失败"));
  } finally {
    trashLoading.value = false;
  }
}

function openTrash() {
  trashVisible.value = true;
  void loadTrash();
}

async function restoreTrashed(g: TrashGame) {
  trashBusyId.value = g.id;
  try {
    await api(`/admin/games/${g.id}/restore`, { method: "POST" });
    ElMessage.success(t("已恢复游戏登记"));
    await Promise.all([loadTrash(), loadGames(true)]);
  } catch (e: any) {
    ElMessage.error(e?.message || t("恢复失败"));
  } finally {
    trashBusyId.value = null;
  }
}

async function purgeTrashed(g: TrashGame) {
  try {
    await ElMessageBox.confirm(
      t("彻底删除“{name}”后，游戏登记、存档、快照等数据库记录将无法恢复（原存储文件不受影响）。", { name: g.name }),
      t("彻底删除游戏"),
      { type: "warning", confirmButtonText: t("彻底删除"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  trashBusyId.value = g.id;
  try {
    await api(`/admin/games/${g.id}/purge`, { method: "DELETE" });
    ElMessage.success(t("已彻底删除游戏"));
    await loadTrash();
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除失败"));
  } finally {
    trashBusyId.value = null;
  }
}

function onTrashSelectionChange(rows: TrashGame[]) {
  selectedTrashIds.value = rows.map((r) => r.id);
}

async function batchTrash(action: "restore" | "purge") {
  const ids = selectedTrashIds.value;
  if (!ids.length) return;
  if (action === "purge") {
    try {
      await ElMessageBox.confirm(t("确定彻底删除选中的 {n} 个游戏吗？此操作无法恢复。", { n: ids.length }), t("批量彻底删除"), {
        type: "warning",
        confirmButtonText: t("彻底删除"),
        cancelButtonText: t("取消"),
        confirmButtonClass: "el-button--danger",
      });
    } catch {
      return;
    }
  }
  trashBatchBusy.value = true;
  try {
    const res = await api<{ updated: number; failed: number[] }>("/admin/games/trash/batch", {
      method: "POST",
      body: { ids, action },
    });
    const failed = res.failed?.length || 0;
    if (failed) {
      ElMessage.warning(t("已处理 {n} 个游戏，{failed} 个失败", { n: res.updated, failed }));
    } else {
      ElMessage.success(action === "restore" ? t("已恢复选中的游戏") : t("已彻底删除选中的游戏"));
    }
    await Promise.all([loadTrash(), action === "restore" ? loadGames(true) : Promise.resolve()]);
  } catch (e: any) {
    ElMessage.error(e?.message || (action === "restore" ? t("恢复失败") : t("删除失败")));
  } finally {
    trashBatchBusy.value = false;
  }
}

async function emptyTrash() {
  if (!trashGames.value.length) return;
  try {
    await ElMessageBox.confirm(
      t("确定彻底删除回收站中的全部 {n} 个游戏吗？此操作无法恢复。", { n: trashGames.value.length }),
      t("清空回收站"),
      { type: "warning", confirmButtonText: t("清空回收站"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  try {
    await api("/admin/games/trash/batch", {
      method: "POST",
      body: { ids: trashGames.value.map((g) => g.id), action: "purge" },
    });
    ElMessage.success(t("已清空回收站"));
    await loadTrash();
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除失败"));
  }
}

onMounted(() => {
  void loadGames();
  void loadPrimaryBackend();
});

onBeforeUnmount(() => {
  if (searchTimer) clearTimeout(searchTimer);
});

defineExpose({ reload: loadGames });
</script>

<template>
  <section class="panel games-panel">
    <div class="section-head">
      <div>
        <h2>
          {{ t("已登记游戏") }} <em>{{ totalAll }}</em>
        </h2>
        <p>
          {{
            t(
              "停用后普通玩家看不到该游戏，管理员仍可在游戏库中看到；启动次数与存档数据保持不变。可在列表中切换“所有玩家 / 指定玩家”并筛选。"
            )
          }}
        </p>
      </div>
      <div class="head-actions games-head-actions">
        <el-radio-group v-model="accessFilter" size="small" @change="applyFilter">
          <el-radio-button value="all">{{ t("全部") }} ({{ counts.all }})</el-radio-button>
          <el-radio-button value="public">{{ t("所有玩家") }} ({{ publicCount }})</el-radio-button>
          <el-radio-button value="restricted">{{ t("指定玩家") }} ({{ restrictedCount }})</el-radio-button>
        </el-radio-group>
        <el-button
          v-if="selectedGameIds.length"
          type="primary"
          plain
          @click="openBatchDialog(games.filter((g) => selectedGameIds.includes(g.id)))"
        >
          {{ t("批量操作") }} ({{ selectedGameIds.length }})
        </el-button>
        <el-button :title="t('查看回收站中的游戏并恢复或彻底删除')" @click="openTrash">{{ t("回收站") }}</el-button>
        <el-button :loading="metadataRefreshing" :title="t('按来源链接批量刷新游戏元数据')" @click="refreshAllMetadata">
          <el-icon><Refresh /></el-icon>
          <span>{{ t("批量刷新元数据") }}</span>
        </el-button>
        <el-button :loading="healthChecking" :title="t('检查全部游戏的存储可用性')" @click="checkAllHealth">
          <el-icon><Monitor /></el-icon>
          <span>{{ t("全部健康检查") }}</span>
        </el-button>
        <el-button :loading="loadingGames" @click="loadGames()">
          <el-icon><Refresh /></el-icon>
          <span>{{ t("刷新") }}</span>
        </el-button>
      </div>
    </div>

    <div class="game-filters">
      <el-input
        v-model="query"
        class="filter-search"
        clearable
        :placeholder="t('搜索游戏名称、标题、标签、开发者或 Key')"
        @input="onSearchInput"
        @keyup.enter="onSearchEnter"
        @clear="onSearchEnter"
      >
        <template #prefix
          ><el-icon><Search /></el-icon
        ></template>
      </el-input>
      <el-select v-model="engineFilter" class="filter-select" :aria-label="t('按引擎筛选')" @change="applyFilter">
        <el-option value="all" :label="t('全部引擎')" />
        <el-option value="mv" label="MV" />
        <el-option value="mz" label="MZ" />
      </el-select>
      <el-select v-model="storageFilter" class="filter-select" :aria-label="t('按存储类型筛选')" @change="applyFilter">
        <el-option value="all" :label="t('全部存储')" />
        <el-option value="local" :label="t('本地')" />
        <el-option value="smb" label="SMB" />
        <el-option value="s3" label="S3" />
        <el-option value="remote" :label="t('远程')" />
        <el-option value="archive" :label="t('压缩包')" />
      </el-select>
      <el-select v-model="statusFilter" class="filter-select" :aria-label="t('按状态筛选')" @change="applyFilter">
        <el-option value="all" :label="t('全部状态')" />
        <el-option value="enabled" :label="t('已启用')" />
        <el-option value="disabled" :label="t('已停用')" />
      </el-select>
      <el-select v-model="healthFilter" class="filter-select" :aria-label="t('按健康状态筛选')" @change="applyFilter">
        <el-option value="all" :label="t('全部健康状态')" />
        <el-option value="ok" :label="t('正常')" />
        <el-option value="error" :label="t('异常')" />
        <el-option value="unchecked" :label="t('未检查')" />
      </el-select>
      <el-select
        v-model="tagFilter"
        class="filter-select"
        clearable
        filterable
        :aria-label="t('按标签筛选')"
        :placeholder="t('全部标签')"
        @change="applyFilter"
      >
        <el-option v-for="tag in tagOptions" :key="tag" :value="tag" :label="tag" />
      </el-select>
      <el-select v-model="sortKey" class="filter-select" :aria-label="t('排序字段')" @change="applyFilter">
        <el-option value="name" :label="t('按名称')" />
        <el-option value="created" :label="t('按登记时间')" />
        <el-option value="updated" :label="t('按更新时间')" />
        <el-option value="playtime" :label="t('按游玩时长')" />
        <el-option value="saves" :label="t('按存档占用')" />
        <el-option value="rating" :label="t('按评分')" />
      </el-select>
      <el-select v-model="sortOrder" class="filter-order" :aria-label="t('排序方向')" @change="applyFilter">
        <el-option value="asc" :label="t('升序')" />
        <el-option value="desc" :label="t('降序')" />
      </el-select>
      <el-button v-if="showingFiltered" link type="primary" @click="resetFilters">{{ t("清除筛选") }}</el-button>
    </div>

    <div v-if="gamesError && games.length" class="state-box compact state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取游戏列表失败") }}</div>
      <p class="state-desc">{{ gamesError }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="loadGames()">{{ t("重试") }}</el-button>
      </div>
    </div>
    <el-table
      v-if="games.length"
      :key="filterResetKey"
      v-loading="loadingGames"
      :data="games"
      row-key="id"
      style="width: 100%"
      @selection-change="onGameSelectionChange"
    >
      <el-table-column type="selection" width="46" />
      <el-table-column :label="t('游戏')" min-width="250">
        <template #default="{ row }">
          <div class="game-cell">
            <div class="mini-cover" :class="`v${row.id % 5}`">
              <img
                v-if="row.has_icon && !failedIcons[row.id]"
                :src="`/api/v1/games/${row.id}/icon`"
                alt=""
                @error="failedIcons[row.id] = true"
              />
              <span v-else>{{ row.name.slice(0, 1).toUpperCase() }}</span>
            </div>
            <div class="game-cell-text">
              <router-link :to="`/games/${row.id}`" class="game-link">{{ row.name }}</router-link>
              <span v-if="row.developer || row.publisher" class="game-dev">{{
                [row.developer, row.publisher].filter(Boolean).join(" / ")
              }}</span>
              <span class="game-key mono"
                >{{ row.key }}
                <span
                  class="storage-pill inline"
                  :class="{
                    s3: row.storage_kind === 's3',
                    pack:
                      row.storage_kind === 'pack' || row.storage_kind === 'tar' || row.storage_kind === 'zip' || row.storage_kind === '7z',
                    smb: row.smb,
                    remote: row.storage_kind === 'remote',
                  }"
                  >{{
                    row.storage_kind === "s3"
                      ? "S3"
                      : row.storage_kind === "remote"
                        ? t("远程")
                        : row.storage_kind === "pack"
                          ? t("压缩包")
                          : row.storage_kind === "tar"
                            ? t("TAR 压缩包")
                            : row.storage_kind === "zip"
                              ? t("ZIP 压缩包")
                              : row.storage_kind === "7z"
                                ? t("7Z 压缩包")
                                : row.smb
                                  ? "SMB"
                                  : t("本地")
                  }}</span
                ></span
              >
            </div>
          </div>
        </template>
      </el-table-column>
      <el-table-column :label="t('引擎')" width="80">
        <template #default="{ row }"
          ><span class="engine-badge" :class="row.engine">{{ row.engine.toUpperCase() }}</span></template
        >
      </el-table-column>
      <el-table-column :label="t('存档')" width="130">
        <template #default="{ row }">{{ t("{n} 个", { n: row.save_count }) }} · {{ formatBytes(row.save_bytes) }}</template>
      </el-table-column>
      <el-table-column :label="t('访问权限')" width="112">
        <template #default="{ row }">
          <el-tag size="small" :type="row.access_mode === 'restricted' ? 'warning' : 'info'" effect="plain">
            {{ row.access_mode === "restricted" ? t("指定玩家") : t("所有玩家") }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column :label="t('启用')" width="86">
        <template #default="{ row }">
          <el-switch
            :model-value="row.enabled"
            :loading="busyId === row.id"
            :aria-label="`${t('启用')} ${row.name}`"
            @change="(v: string | number | boolean) => toggleEnabled(row, Boolean(v))"
          />
        </template>
      </el-table-column>
      <el-table-column :label="t('健康')" width="104">
        <template #default="{ row }">
          <div class="health-cell">
            <el-tooltip v-if="row.health && row.health.status !== 'ok'" :content="row.health.message || ''" placement="top">
              <el-tag size="small" type="danger" effect="plain">{{ t("异常") }}</el-tag>
            </el-tooltip>
            <el-tooltip v-else-if="row.health" :content="formatDateTime(row.health.checked_at)" placement="top">
              <el-tag size="small" type="success" effect="plain">{{ t("正常") }}</el-tag>
            </el-tooltip>
            <el-tag v-else size="small" type="info" effect="plain">{{ t("未检查") }}</el-tag>
          </div>
        </template>
      </el-table-column>
      <el-table-column :label="t('操作')" width="200" fixed="right">
        <template #default="{ row }">
          <el-button link type="primary" @click="router.push(`/games/${row.id}`)">{{ t("详情") }}</el-button>
          <el-popover trigger="click" placement="bottom-end" :width="140" popper-class="row-more-popover">
            <template #reference>
              <el-button link type="primary"
                >{{ t("更多") }}<el-icon class="el-icon--right"><ArrowDown /></el-icon
              ></el-button>
            </template>
            <div class="row-more-menu">
              <el-button link type="primary" :loading="busyId === row.id" @click="refreshGame(row)">{{ t("刷新信息") }}</el-button>
              <el-button link type="primary" :loading="healthBusyId === row.id" @click="checkHealth(row)">{{ t("健康检查") }}</el-button>
              <el-button link type="primary" :loading="busyId === row.id" @click="toggleAccess(row)">
                {{ row.access_mode === "restricted" ? t("设为公开") : t("设为受限") }}
              </el-button>
            </div>
          </el-popover>
          <el-button link type="danger" :loading="busyId === row.id" @click="removeGame(row)">
            <el-icon><Delete /></el-icon>{{ t("移除") }}
          </el-button>
        </template>
      </el-table-column>
    </el-table>
    <div v-else-if="gamesError" class="state-box compact state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取游戏列表失败") }}</div>
      <p class="state-desc">{{ gamesError }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="loadGames()">{{ t("重试") }}</el-button>
      </div>
    </div>
    <div v-else-if="loadingGames" class="state-box compact">
      <el-icon class="is-loading" :size="24"><Refresh /></el-icon>
      <div class="muted">{{ t("正在读取…") }}</div>
    </div>
    <div v-else-if="showingFiltered" class="state-box compact">
      <span class="state-icon"
        ><el-icon><Monitor /></el-icon
      ></span>
      <div class="state-title">{{ t("没有符合筛选条件的游戏") }}</div>
      <p class="state-desc">{{ t("试试调整搜索关键词或筛选条件。") }}</p>
      <div class="state-actions">
        <el-button @click="resetFilters">{{ t("清除筛选") }}</el-button>
      </div>
    </div>
    <div v-else class="state-box compact">
      <span class="state-icon"
        ><el-icon><Monitor /></el-icon
      ></span>
      <div class="state-title">{{ t("还没有登记任何游戏") }}</div>
      <p class="state-desc">{{ t("在上方输入游戏所在目录并扫描，勾选检测到的游戏后点击“登记所选”。") }}</p>
    </div>

    <div v-if="games.length" class="game-pagination">
      <el-pagination
        :current-page="page"
        :page-size="pageSize"
        :page-sizes="[10, 20, 50, 100]"
        :total="total"
        :layout="'total, sizes, prev, pager, next'"
        @current-change="onPageChange"
        @size-change="onPageSizeChange"
      />
    </div>
  </section>

  <el-dialog v-model="batchVisible" :title="t('批量编辑游戏')" width="min(520px, 94vw)" append-to-body>
    <p class="batch-tip">{{ t("将对选中的 {n} 个游戏应用以下修改。", { n: selectedGameIds.length }) }}</p>
    <el-form label-position="top">
      <el-form-item :label="t('启用状态')">
        <el-radio-group v-model="batchForm.enabledMode">
          <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
          <el-radio-button value="enable">{{ t("启用") }}</el-radio-button>
          <el-radio-button value="disable">{{ t("停用") }}</el-radio-button>
        </el-radio-group>
      </el-form-item>
      <el-form-item :label="t('访问权限')">
        <el-radio-group v-model="batchForm.accessMode">
          <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
          <el-radio-button value="public">{{ t("所有玩家") }}</el-radio-button>
          <el-radio-button value="restricted">{{ t("指定玩家") }}</el-radio-button>
        </el-radio-group>
      </el-form-item>
      <el-form-item :label="t('添加标签')">
        <el-input v-model="batchForm.tagsAdd" :placeholder="t('用逗号或空格分隔多个标签')" />
      </el-form-item>
      <el-form-item :label="t('移除标签')">
        <el-input v-model="batchForm.tagsRemove" :placeholder="t('用逗号或空格分隔多个标签')" />
      </el-form-item>
      <el-form-item>
        <el-checkbox v-model="batchForm.clearTags">{{ t("清空原有标签后再应用上面的变更") }}</el-checkbox>
      </el-form-item>
      <el-form-item :label="t('开放时间与运行策略（留空/0 不修改）')">
        <div class="batch-runtime-grid">
          <el-date-picker
            v-model="batchForm.availableFrom"
            type="datetime"
            size="small"
            value-format="x"
            :placeholder="t('开放开始时间')"
          />
          <el-date-picker
            v-model="batchForm.availableUntil"
            type="datetime"
            size="small"
            value-format="x"
            :placeholder="t('开放结束时间')"
          />
          <el-input-number
            v-model="batchForm.saveQuotaMB"
            :min="0"
            :max="1048576"
            size="small"
            controls-position="right"
            :placeholder="t('每用户存档配额 MB')"
          />
          <el-input-number
            v-model="batchForm.historyKeep"
            :min="0"
            :max="1000"
            size="small"
            controls-position="right"
            :placeholder="t('历史版本保留数')"
          />
          <el-input-number
            v-model="batchForm.maxSaveMB"
            :min="0"
            :max="1048576"
            size="small"
            controls-position="right"
            :placeholder="t('单文件上限 MB')"
          />
          <el-input v-model="batchForm.contentCheckFiles" size="small" :placeholder="t('额外内容检查文件（逗号分隔）')" />
        </div>
      </el-form-item>
      <el-form-item :label="t('禁用存档 / 内置作弊')">
        <div class="batch-mode-row">
          <span>{{ t("禁用存档") }}</span>
          <el-radio-group v-model="batchForm.disableSavesMode" size="small">
            <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
            <el-radio-button value="true">{{ t("禁用") }}</el-radio-button>
            <el-radio-button value="false">{{ t("允许") }}</el-radio-button>
          </el-radio-group>
        </div>
        <div class="batch-mode-row">
          <span>{{ t("禁用内置作弊 UI") }}</span>
          <el-radio-group v-model="batchForm.disableCheatMode" size="small">
            <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
            <el-radio-button value="true">{{ t("禁用") }}</el-radio-button>
            <el-radio-button value="false">{{ t("允许") }}</el-radio-button>
          </el-radio-group>
        </div>
        <el-checkbox v-model="batchForm.clearContentCheckFiles">{{ t("清空自定义内容检查文件") }}</el-checkbox>
      </el-form-item>
      <el-form-item :label="t('其他操作')">
        <el-checkbox v-model="batchForm.refresh">{{ t("刷新游戏信息") }}</el-checkbox>
        <el-checkbox v-model="batchForm.healthCheck">{{ t("执行健康检查") }}</el-checkbox>
        <el-checkbox v-model="batchForm.fetchMetadata">{{ t("抓取元数据（按来源链接）") }}</el-checkbox>
      </el-form-item>
      <el-form-item :label="t('封面处理')">
        <el-radio-group v-model="batchForm.coverAction" size="small">
          <el-radio-button value="">{{ t("不修改") }}</el-radio-button>
          <el-radio-button value="clear">{{ t("清除") }}</el-radio-button>
          <el-radio-button value="fill">{{ t("补全") }}</el-radio-button>
          <el-radio-button value="crop">{{ t("裁剪") }}</el-radio-button>
        </el-radio-group>
        <el-select
          v-if="batchForm.coverAction === 'crop'"
          v-model="batchForm.coverAspect"
          size="small"
          style="width: 96px; margin-left: 8px"
        >
          <el-option value="3:4" label="3:4" />
          <el-option value="1:1" label="1:1" />
          <el-option value="4:3" label="4:3" />
          <el-option value="16:9" label="16:9" />
        </el-select>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="batchVisible = false">{{ t("取消") }}</el-button>
      <el-button type="primary" :loading="batchSaving" @click="submitBatch">{{ t("应用修改") }}</el-button>
    </template>
  </el-dialog>

  <el-dialog v-model="trashVisible" :title="t('游戏回收站')" width="min(720px, 96vw)" append-to-body>
    <div v-loading="trashLoading">
      <el-table
        v-if="trashGames.length"
        :key="trashTableKey"
        :data="trashGames"
        row-key="id"
        size="small"
        style="width: 100%"
        @selection-change="onTrashSelectionChange"
      >
        <el-table-column type="selection" width="42" />
        <el-table-column :label="t('游戏')" min-width="180">
          <template #default="{ row }">
            <div class="game-link">{{ row.name }}</div>
            <div class="game-key mono">{{ row.key }}</div>
            <div v-if="row.root_exists === false" class="trash-missing">{{ t("源文件可能已丢失") }}</div>
          </template>
        </el-table-column>
        <el-table-column :label="t('存档')" width="120">
          <template #default="{ row }">{{ t("{n} 个", { n: row.save_count }) }} · {{ formatBytes(row.save_bytes) }}</template>
        </el-table-column>
        <el-table-column :label="t('删除时间')" width="160">
          <template #default="{ row }">{{ formatDateTime(row.deleted_at) }}</template>
        </el-table-column>
        <el-table-column :label="t('操作')" width="160">
          <template #default="{ row }">
            <el-button link type="primary" :loading="trashBusyId === row.id" @click="restoreTrashed(row)">{{ t("恢复") }}</el-button>
            <el-button link type="danger" :loading="trashBusyId === row.id" @click="purgeTrashed(row)">{{ t("彻底删除") }}</el-button>
          </template>
        </el-table-column>
      </el-table>
      <div v-else-if="!trashLoading" class="state-box compact">
        <div class="state-title">{{ t("回收站是空的") }}</div>
      </div>
    </div>
    <template #footer>
      <el-button v-if="selectedTrashIds.length" type="primary" plain :loading="trashBatchBusy" @click="batchTrash('restore')"
        >{{ t("批量恢复") }} ({{ selectedTrashIds.length }})</el-button
      >
      <el-button v-if="selectedTrashIds.length" type="danger" plain :loading="trashBatchBusy" @click="batchTrash('purge')"
        >{{ t("批量彻底删除") }} ({{ selectedTrashIds.length }})</el-button
      >
      <el-button v-if="trashGames.length" type="danger" plain @click="emptyTrash">{{ t("清空回收站") }}</el-button>
      <el-button @click="trashVisible = false">{{ t("关闭") }}</el-button>
    </template>
  </el-dialog>

  <el-dialog v-model="removeDialogVisible" :title="t('移除游戏登记')" width="min(520px, 94vw)" append-to-body>
    <p class="remove-tip">
      {{
        deletePrimaryFiles && removeOnPrimary
          ? t("确定彻底删除“{name}”的登记及其全部云端存档吗？此操作无法恢复；还会删除主存储后端上的游戏文件。", {
              name: removeTarget?.name || "",
            })
          : t("确定将“{name}”移入回收站吗？移入回收站后玩家将无法看到或启动该游戏，存档、快照与登记信息都会保留，可在回收站中恢复。", {
              name: removeTarget?.name || "",
            })
      }}
    </p>
    <div v-if="removeOnPrimary" class="remove-primary">
      <el-checkbox v-model="deletePrimaryFiles">{{ t("同时删除主存储后端上的游戏文件（彻底删除）") }}</el-checkbox>
      <p class="remove-hint">
        {{ t("勾选后会跳过回收站直接删除游戏登记、全部存档与主存储后端中的当前存储文件或目录，且无法恢复；其他存储源的文件不受影响。") }}
      </p>
    </div>
    <template #footer>
      <el-button @click="removeDialogVisible = false">{{ t("取消") }}</el-button>
      <el-button type="danger" :loading="removing" @click="confirmRemoveGame">
        {{ removeOnPrimary && deletePrimaryFiles ? t("移除并删除文件") : t("移入回收站") }}
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
section {
  margin-bottom: 18px;
}
.games-panel {
  padding: 22px 24px 24px;
}
.games-head-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  flex-wrap: wrap;
}
.games-head-actions .el-button {
  margin-left: 0;
}
.batch-tip {
  margin: 0 0 12px;
  color: var(--muted);
}
.remove-tip {
  margin: 0 0 12px;
  color: var(--muted);
  line-height: 1.65;
}
.remove-primary {
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid var(--warn-border);
  background: var(--warn-soft);
}
.remove-hint {
  margin: 4px 0 0;
  color: var(--warn-text);
  font-size: 12px;
  line-height: 1.55;
}
.batch-runtime-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  width: 100%;
}
.batch-mode-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  width: 100%;
  margin-bottom: 6px;
  font-size: 12px;
}
.trash-missing {
  color: var(--warn-text);
  font-size: 11px;
}
.row-more-menu {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
}
.row-more-menu .el-button {
  margin-left: 0;
}
.health-cell {
  display: flex;
  align-items: center;
  gap: 6px;
}
.game-filters {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
}
.filter-search {
  width: min(320px, 100%);
  flex: 1 1 220px;
}
.filter-select {
  width: 136px;
}
.filter-order {
  width: 92px;
}
.game-pagination {
  display: flex;
  justify-content: flex-end;
  margin-top: 12px;
}
@media (max-width: 620px) {
  .filter-select,
  .filter-order {
    flex: 1 1 120px;
    width: auto;
  }
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 14px;
  flex-wrap: wrap;
  margin-bottom: 14px;
}
.section-head h2 {
  margin: 0;
  font-size: 17px;
}
.section-head h2 em {
  font-style: normal;
  margin-left: 5px;
  padding: 1px 8px;
  border-radius: 99px;
  background: var(--surface-4);
  color: var(--muted);
  font-size: 12px;
  font-weight: 600;
}
.section-head p {
  margin: 5px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
}
.game-cell {
  display: flex;
  align-items: center;
  gap: 10px;
}
.mini-cover {
  width: 36px;
  height: 36px;
  flex: none;
  border-radius: 9px;
  overflow: hidden;
  display: grid;
  place-items: center;
  background: var(--cover-v0);
  color: rgba(255, 255, 255, 0.9);
  font-weight: 800;
  font-size: 15px;
}
.mini-cover.v0 {
  background: var(--cover-v0);
}
.mini-cover.v1 {
  background: var(--cover-v1);
}
.mini-cover.v2 {
  background: var(--cover-v2);
}
.mini-cover.v3 {
  background: var(--cover-v3);
}
.mini-cover.v4 {
  background: var(--cover-v4);
}
.mini-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.game-cell-text {
  display: flex;
  flex-direction: column;
  min-width: 0;
  line-height: 1.35;
}
.game-link {
  font-weight: 600;
  color: var(--text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.game-link:hover {
  color: var(--tag-text);
}
.game-dev {
  color: var(--muted);
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.game-key {
  color: var(--faint);
  font-size: 11px;
  margin-top: 2px;
}
.storage-pill {
  display: inline-flex;
  align-items: center;
  padding: 1px 6px;
  border-radius: 99px;
  border: 1px solid var(--line-strong);
  background: var(--surface-3);
  color: var(--muted);
  font-size: 10.5px;
  font-weight: 600;
  line-height: 1.55;
  vertical-align: middle;
}
.storage-pill.s3 {
  color: var(--info);
  border-color: var(--accent-border);
  background: var(--accent-tint);
}
.storage-pill.pack {
  color: var(--green-text);
  border-color: var(--success-border);
  background: var(--success-soft);
}
.storage-pill.smb,
.storage-pill.remote {
  color: var(--warn-text);
  border-color: var(--warn-border);
  background: var(--warn-soft);
}
.storage-pill.inline {
  margin-left: 5px;
}
@media (max-width: 620px) {
  .games-panel {
    padding: 18px 16px;
  }
}
</style>
