<script setup lang="ts">
import { computed, onMounted, reactive, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import {
  ArrowLeft,
  Camera,
  Clock,
  Delete,
  Download,
  Edit,
  Files,
  FolderOpened,
  Refresh,
  RefreshLeft,
  Star,
  StarFilled,
  Upload,
  VideoPlay,
  Warning,
} from "@element-plus/icons-vue";
import { api, auth } from "../api";
import { usePagination } from "../pagination";
import type { EventItem, GameDetail, GameReview, Revision, SaveDiffEntry, SaveDiffResponse, SaveMeta, SaveSummary, Snapshot } from "../types";
import { t, locale } from "../i18n";

const route = useRoute();
const router = useRouter();
const id = Number(route.params.id);

const detail = ref<GameDetail | null>(null);
const loading = ref(true);
const error = ref("");
const iconFailed = ref(false);
const fileInput = ref<HTMLInputElement | null>(null);
const importing = ref(false);
const deletingId = ref<number | null>(null);
const coverInput = ref<HTMLInputElement | null>(null);
const coverUploading = ref(false);
const coverStamp = ref(Date.now());

function pickCover() {
  coverInput.value?.click();
}

async function onCoverSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  input.value = "";
  if (!files.length) return;
  const fd = new FormData();
  fd.append("cover", files[0], files[0].name);
  coverUploading.value = true;
  try {
    await api(`/admin/games/${id}/cover`, { method: "POST", body: fd });
    ElMessage.success("封面已更新");
    iconFailed.value = false;
    coverStamp.value = Date.now();
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "上传封面失败");
  } finally {
    coverUploading.value = false;
  }
}

async function removeCover() {
  try {
    await ElMessageBox.confirm("确定移除自定义封面并恢复为游戏原目录图标吗？", "移除自定义封面", {
      type: "warning",
      confirmButtonText: "移除",
      cancelButtonText: "取消",
    });
  } catch {
    return;
  }
  coverUploading.value = true;
  try {
    await api(`/admin/games/${id}/cover`, { method: "DELETE" });
    ElMessage.success("已移除自定义封面");
    iconFailed.value = false;
    coverStamp.value = Date.now();
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "移除失败");
  } finally {
    coverUploading.value = false;
  }
}

const events = ref<EventItem[]>([]);
const eventLevel = ref("all");
const eventsHasMore = ref(false);
const eventsLoading = ref(false);

const reviewDraft = reactive({ rating: 0, comment: "" });
const reviewSaving = ref(false);
const deletingReviewId = ref<number | null>(null);

function syncReviewDraft() {
  const mine = detail.value?.my_review;
  reviewDraft.rating = mine?.rating || 0;
  reviewDraft.comment = mine?.comment || "";
}

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    const d = await api<GameDetail>(`/games/${id}`);
    detail.value = d;
    syncReviewDraft();
    events.value = d.events || [];
    eventsHasMore.value = (d.events?.length || 0) >= 20;
    eventLevel.value = "all";
    if (d.is_admin) void loadCompat();
  } catch (e: any) {
    error.value = e?.message || "读取游戏详情失败";
  } finally {
    loading.value = false;
  }
}

async function saveReview() {
  if (reviewDraft.rating < 1 || reviewDraft.rating > 5) {
    ElMessage.warning(t("请先选择 1-5 星评分"));
    return;
  }
  const had = !!detail.value?.my_review;
  reviewSaving.value = true;
  try {
    await api(`/games/${id}/review`, {
      method: "POST",
      body: { rating: reviewDraft.rating, comment: reviewDraft.comment.trim() },
    });
    ElMessage.success(had ? t("评价已更新") : t("评价已提交"));
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存评价失败"));
  } finally {
    reviewSaving.value = false;
  }
}

async function deleteMyReview() {
  try {
    await ElMessageBox.confirm(t("确定删除你对这个游戏的评价吗？"), t("删除我的评价"), {
      type: "warning",
      confirmButtonText: t("删除评价"),
      cancelButtonText: t("取消"),
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  reviewSaving.value = true;
  try {
    await api(`/games/${id}/review`, { method: "DELETE" });
    ElMessage.success(t("评价已删除"));
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除评价失败"));
  } finally {
    reviewSaving.value = false;
  }
}

async function deleteReview(rev: GameReview) {
  if (rev.user_id === auth.user?.id) {
    await deleteMyReview();
    return;
  }
  try {
    await ElMessageBox.confirm(
      t("确定删除玩家“{name}”对游戏的评价吗？", { name: rev.username || `#${rev.user_id}` }),
      t("删除玩家评价"),
      {
        type: "warning",
        confirmButtonText: t("删除评价"),
        cancelButtonText: t("取消"),
        confirmButtonClass: "el-button--danger",
      }
    );
  } catch {
    return;
  }
  deletingReviewId.value = rev.user_id;
  try {
    await api(`/games/${id}/reviews/${rev.user_id}`, { method: "DELETE" });
    ElMessage.success(t("评价已删除"));
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除评价失败"));
  } finally {
    deletingReviewId.value = null;
  }
}

const compatModules = ref<{ module: string; count: number; last_at: number }[]>([]);
const compatLoading = ref(false);
const compatSaving = ref(false);
const compatDisableCheat = ref(false);
const compatHasEmbeddedCheat = ref(false);

async function loadCompat() {
  compatLoading.value = true;
  try {
    const res = await api<{
      missing_modules: { module: string; count: number; last_at: number }[];
      runtime_config: { disable_cheat?: boolean };
      has_embedded_cheat?: boolean;
    }>(`/admin/games/${id}/compat`);
    compatModules.value = res.missing_modules || [];
    compatDisableCheat.value = !!res.runtime_config?.disable_cheat;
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
    await api(`/admin/games/${id}/compat`, { method: "PATCH", body: { disable_cheat: compatDisableCheat.value } });
    ElMessage.success(t("运行配置已保存"));
    await loadCompat();
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存运行配置失败"));
  } finally {
    compatSaving.value = false;
  }
}

async function loadEvents(more = false) {
  if (eventsLoading.value) return;
  eventsLoading.value = true;
  try {
    const q = new URLSearchParams({ limit: "50" });
    if (eventLevel.value !== "all") q.set("level", eventLevel.value);
    if (more && events.value.length) q.set("before_id", String(events.value[events.value.length - 1].id));
    const res = await api<{ events: EventItem[] }>(`/admin/games/${id}/events?${q.toString()}`);
    if (more) events.value.push(...res.events);
    else events.value = res.events;
    eventsHasMore.value = res.events.length === 50;
  } catch (e: any) {
    ElMessage.error(e?.message || "读取运行诊断失败");
  } finally {
    eventsLoading.value = false;
  }
}

async function clearEvents() {
  try {
    await ElMessageBox.confirm("确定清空该游戏的全部运行诊断日志吗？该操作不会影响存档。", "清空诊断日志", {
      type: "warning",
      confirmButtonText: "清空",
      cancelButtonText: "取消",
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  try {
    await api(`/admin/games/${id}/events`, { method: "DELETE" });
    events.value = [];
    eventsHasMore.value = false;
    ElMessage.success("已清空运行诊断日志");
  } catch (e: any) {
    ElMessage.error(e?.message || "清空失败");
  }
}

onMounted(() => void load());

const activeSaves = computed(() => (detail.value?.saves || []).filter((s) => !s.deleted));
const totalBytes = computed(() => activeSaves.value.reduce((sum, s) => sum + s.size, 0));

function formatBytes(n: number): string {
  if (!n) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(2)} MB`;
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

function formatDuration(sec: number): string {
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

function formatDateTime(ts: number | null | undefined): string {
  if (!ts) return "—";
  return new Date(ts * 1000).toLocaleString("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function reasonLabel(reason: string): string {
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

function kindLabel(kind?: string): string {
  switch (kind) {
    case "slot":
      return "存档槽位";
    case "autosave":
      return "自动存档";
    case "config":
      return "配置";
    case "global":
      return "全局读档信息";
    case "other":
      return "插件数据";
    default:
      return "文件";
  }
}

function slotLabel(s: SaveMeta): string {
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

function saveSummary(s: SaveMeta): string[] {
  const parts: string[] = [];
  if (s.playtime) parts.push(`${t("游玩")} ${s.playtime}`);
  if (s.location) parts.push(s.location);
  if (s.characters && s.characters.length) parts.push(s.characters.join(" / "));
  if (s.unparsed) parts.push(t("未识别存档格式"));
  return parts;
}

/* ---------- import saves from the original game folder (admin) ---------- */
const importingLocal = ref(false);

async function importLocalSaves() {
  try {
    await ElMessageBox.confirm(
      "将读取原始游戏目录下 save 文件夹中的存档文件，并导入 / 覆盖到当前管理员账号的云端存档。原目录中的文件只会被读取，不会被修改或删除；被覆盖的云端存档仍保留在历史版本中。",
      "导入原目录存档",
      { type: "warning", confirmButtonText: "开始导入", cancelButtonText: "取消" }
    );
  } catch {
    return;
  }
  importingLocal.value = true;
  try {
    const res = await api<{ source_dir: string; imported: string[]; unchanged: string[]; skipped: { name: string; reason: string }[] }>(
      `/admin/games/${id}/import-local-saves`,
      { method: "POST" }
    );
    const parts = [`新导入 ${res.imported.length} 个`, `未变化 ${res.unchanged.length} 个`];
    if (res.skipped.length) parts.push(`跳过 ${res.skipped.length} 个`);
    ElMessage.success(`原目录存档处理完成：${parts.join("，")}`);
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "导入原目录存档失败");
  } finally {
    importingLocal.value = false;
  }
}

function tagList(tags: string): string[] {
  return tags
    .split(/[,，\s]+/)
    .map((t) => t.trim())
    .filter(Boolean);
}

async function toggleFavorite() {
  if (!detail.value) return;
  try {
    const res = await api<{ favorite: boolean }>(`/games/${id}/favorite`, { method: "POST" });
    detail.value.favorite = res.favorite;
  } catch (e: any) {
    ElMessage.error(e?.message || "操作失败");
  }
}

/* ---------- import / export / download ---------- */
function pickFiles() {
  fileInput.value?.click();
}

async function onFilesSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  input.value = "";
  if (!files.length) return;
  const fd = new FormData();
  for (const f of files) fd.append("files", f, f.name);
  importing.value = true;
  try {
    const res = await api<{ imported: { name: string }[]; skipped?: string[] }>(`/games/${id}/saves`, { method: "POST", body: fd });
    const skipped = res.skipped?.length || 0;
    ElMessage.success(skipped ? `已导入 ${res.imported.length} 个存档文件，跳过 ${skipped} 个非存档文件` : `已导入 ${res.imported.length} 个存档文件`);
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "导入失败");
  } finally {
    importing.value = false;
  }
}

function downloadSave(s: SaveMeta) {
  const a = document.createElement("a");
  a.href = `/api/v1/games/${id}/saves/${s.id}/download`;
  a.download = s.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
}

function exportAll() {
  const a = document.createElement("a");
  a.href = `/api/v1/games/${id}/saves/export`;
  a.download = "";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

const saveTable = ref<{ clearSelection: () => void } | null>(null);
const selectedSaveIds = ref<number[]>([]);
const batchSaving = ref(false);

const savesSource = computed(() => detail.value?.saves || []);
const {
  page: savePage,
  pageSize: savePageSize,
  total: saveTotal,
  paged: pagedSaves,
} = usePagination(savesSource, 50);

function onSaveSelectionChange(rows: SaveMeta[]) {
  selectedSaveIds.value = rows.filter((r) => !r.deleted).map((r) => r.id);
}

function exportSelectedSaves() {
  if (!selectedSaveIds.value.length) {
    ElMessage.warning(t("请先勾选要导出的存档"));
    return;
  }
  const a = document.createElement("a");
  a.href = `/api/v1/games/${id}/saves/export?ids=${selectedSaveIds.value.join(",")}`;
  a.download = "";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

async function batchDeleteSaves() {
  if (!selectedSaveIds.value.length) {
    ElMessage.warning(t("请先勾选要删除的存档"));
    return;
  }
  try {
    await ElMessageBox.confirm(
      t("确定批量删除选中的 {n} 个云端存档吗？删除后历史版本与快照仍会保留。", { n: selectedSaveIds.value.length }),
      t("批量删除存档"),
      { type: "warning", confirmButtonText: t("删除"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" },
    );
  } catch {
    return;
  }
  batchSaving.value = true;
  try {
    const res = await api<{ deleted: string[]; skipped: number[] }>(`/games/${id}/saves/batch-delete`, {
      method: "POST",
      body: { ids: selectedSaveIds.value },
    });
    ElMessage.success(t("已删除 {n} 个存档", { n: res.deleted.length }));
    selectedSaveIds.value = [];
    saveTable.value?.clearSelection();
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量删除失败"));
  } finally {
    batchSaving.value = false;
  }
}

async function deleteSave(s: SaveMeta) {
  try {
    await ElMessageBox.confirm(
      `确定删除云端存档 “${s.name}” 吗？删除后游戏内的读档列表可能需要等 global 存档刷新，历史版本仍可在恢复窗口中找到。`,
      "删除存档",
      { type: "warning", confirmButtonText: "删除", cancelButtonText: "取消", confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  deletingId.value = s.id;
  try {
    await api(`/games/${id}/saves/${s.id}`, { method: "DELETE" });
    ElMessage.success("已删除存档，历史记录仍保留");
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "删除失败");
  } finally {
    deletingId.value = null;
  }
}

/* ---------- history ---------- */
const historyVisible = ref(false);
const historyLoading = ref(false);
const historyFile = ref<SaveMeta | null>(null);
const revisions = ref<Revision[]>([]);

async function openHistory(s: SaveMeta) {
  historyFile.value = s;
  revisions.value = [];
  historyVisible.value = true;
  historyLoading.value = true;
  try {
    const res = await api<{ revisions: Revision[] }>(`/games/${id}/saves/${s.id}/revisions`);
    revisions.value = res.revisions;
  } catch (e: any) {
    ElMessage.error(e?.message || "读取历史版本失败");
  } finally {
    historyLoading.value = false;
  }
}

function downloadRevision(rev: Revision) {
  if (!historyFile.value) return;
  const a = document.createElement("a");
  a.href = `/api/v1/games/${id}/saves/${historyFile.value.id}/revisions/${rev.version}/download`;
  a.download = historyFile.value.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
}

async function restoreRevision(rev: Revision) {
  if (!historyFile.value) return;
  try {
    await ElMessageBox.confirm(
      `确定将 “${historyFile.value.name}” 恢复到版本 v${rev.version} 吗？当前内容会作为新版本保留在历史记录中，正在运行的游戏需要重新启动后才能读到恢复后的内容。`,
      "恢复历史版本",
      { type: "warning", confirmButtonText: "恢复此版本", cancelButtonText: "取消" }
    );
  } catch {
    return;
  }
  try {
    await api(`/games/${id}/saves/${historyFile.value.id}/restore`, { method: "POST", body: { version: rev.version } });
    ElMessage.success(`已恢复到 v${rev.version}`);
    historyVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "恢复失败");
  }
}

/* ---------- snapshots ---------- */
const snapshots = computed(() => detail.value?.snapshots || []);
const {
  page: snapshotPage,
  pageSize: snapshotPageSize,
  total: snapshotTotal,
  paged: pagedSnapshots,
} = usePagination(snapshots, 50);
const snapshotDialogVisible = ref(false);
const snapshotSaving = ref(false);
const snapshotForm = reactive({ name: "", note: "" });
const snapshotBusyId = ref<number | null>(null);
const restoringSnapshotId = ref<number | null>(null);

function openSnapshotDialog() {
  snapshotForm.name = "";
  snapshotForm.note = "";
  snapshotDialogVisible.value = true;
}

async function createSnapshot() {
  snapshotSaving.value = true;
  try {
    await api(`/games/${id}/snapshots`, {
      method: "POST",
      body: { name: snapshotForm.name.trim(), note: snapshotForm.note.trim() },
    });
    ElMessage.success("快照已创建");
    snapshotDialogVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "创建快照失败");
  } finally {
    snapshotSaving.value = false;
  }
}

async function restoreSnapshot(s: Snapshot) {
  try {
    await ElMessageBox.confirm(
      `确定把云端存档整体回滚到快照“${s.name}”吗？快照中包含的 ${s.file_count} 个文件会恢复为当时内容，快照之后新增的存档会被删除（历史版本仍保留）；正在运行的游戏需要重新启动。`,
      "回滚存档快照",
      { type: "warning", confirmButtonText: "回滚到此快照", cancelButtonText: "取消" }
    );
  } catch {
    return;
  }
  restoringSnapshotId.value = s.id;
  try {
    const res = await api<{ restored: string[]; removed: string[] }>(`/games/${id}/snapshots/${s.id}/restore`, { method: "POST" });
    const parts = [`恢复 ${res.restored.length} 个文件`];
    if (res.removed.length) parts.push(`移除 ${res.removed.length} 个快照之后新增的文件`);
    ElMessage.success(`已回滚快照：${parts.join("，")}`);
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "回滚快照失败");
  } finally {
    restoringSnapshotId.value = null;
  }
}

function downloadSnapshot(s: Snapshot) {
  const a = document.createElement("a");
  a.href = `/api/v1/games/${id}/snapshots/${s.id}/download`;
  a.download = "";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

async function deleteSnapshot(s: Snapshot) {
  const msg = s.locked
    ? `快照“${s.name}”已锁定，确定强制删除吗？已回滚到该快照的存档内容不会受影响，但该快照将无法再次恢复。`
    : `确定删除快照“${s.name}”吗？已回滚到该快照的存档内容不会受影响，但该快照将无法再次恢复。`;
  try {
    await ElMessageBox.confirm(msg, s.locked ? "删除已锁定快照" : "删除快照", {
      type: "warning",
      confirmButtonText: s.locked ? "强制删除" : "删除",
      cancelButtonText: "取消",
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  snapshotBusyId.value = s.id;
  try {
    await api(`/games/${id}/snapshots/${s.id}${s.locked ? "?force=1" : ""}`, { method: "DELETE" });
    ElMessage.success("快照已删除");
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "删除快照失败");
  } finally {
    snapshotBusyId.value = null;
  }
}

const snapshotTable = ref<{ clearSelection: () => void } | null>(null);
const selectedSnapshotIds = ref<number[]>([]);
const selectedLockedSnapshotCount = ref(0);

function onSnapshotSelectionChange(rows: Snapshot[]) {
  selectedSnapshotIds.value = rows.map((r) => r.id);
  selectedLockedSnapshotCount.value = rows.filter((r) => r.locked).length;
}

async function batchDeleteSnapshots() {
  if (!selectedSnapshotIds.value.length) {
    ElMessage.warning(t("请先勾选要删除的快照"));
    return;
  }
  const locked = selectedLockedSnapshotCount.value;
  const msg = locked
    ? t("选中的快照中有 {n} 个已锁定，将继续删除其余快照吗？已锁定的快照会被跳过。", { n: locked })
    : t("确定批量删除选中的 {n} 个快照吗？该操作无法撤销。", { n: selectedSnapshotIds.value.length });
  try {
    await ElMessageBox.confirm(msg, t("批量删除快照"), {
      type: "warning",
      confirmButtonText: t("删除"),
      cancelButtonText: t("取消"),
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  batchSaving.value = true;
  try {
    const res = await api<{ deleted: number[]; locked: number[] }>(`/games/${id}/snapshots/batch-delete`, {
      method: "POST",
      body: { ids: selectedSnapshotIds.value, force: false },
    });
    if (res.locked.length) {
      ElMessage.warning(t("已删除 {d} 个快照，跳过 {l} 个已锁定快照", { d: res.deleted.length, l: res.locked.length }));
    } else {
      ElMessage.success(t("已删除 {n} 个快照", { n: res.deleted.length }));
    }
    selectedSnapshotIds.value = [];
    selectedLockedSnapshotCount.value = 0;
    snapshotTable.value?.clearSelection();
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量删除失败"));
  } finally {
    batchSaving.value = false;
  }
}

const snapshotEditVisible = ref(false);
const snapshotEditSaving = ref(false);
const snapshotEditCache = reactive({ id: 0, name: "", note: "", locked: false });

function openSnapshotEdit(s: Snapshot) {
  snapshotEditCache.id = s.id;
  snapshotEditCache.name = s.name;
  snapshotEditCache.note = s.note || "";
  snapshotEditCache.locked = s.locked;
  snapshotEditVisible.value = true;
}

async function saveSnapshotEdit() {
  if (!snapshotEditCache.name.trim()) {
    ElMessage.warning(t("请输入快照名称"));
    return;
  }
  snapshotEditSaving.value = true;
  try {
    await api(`/games/${id}/snapshots/${snapshotEditCache.id}`, {
      method: "PATCH",
      body: { name: snapshotEditCache.name.trim(), note: snapshotEditCache.note.trim(), locked: snapshotEditCache.locked },
    });
    ElMessage.success(t("快照已更新"));
    snapshotEditVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存快照失败"));
  } finally {
    snapshotEditSaving.value = false;
  }
}

async function toggleSnapshotLock(s: Snapshot) {
  snapshotBusyId.value = s.id;
  try {
    await api(`/games/${id}/snapshots/${s.id}`, { method: "PATCH", body: { locked: !s.locked } });
    ElMessage.success(s.locked ? t("已解锁快照") : t("已锁定快照"));
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    snapshotBusyId.value = null;
  }
}

/* ---------- diff ---------- */
const diffVisible = ref(false);
const diffLoading = ref(false);
const diffTitle = ref("");
const diffFiles = ref<SaveDiffEntry[]>([]);
const diffStats = reactive({ added: 0, removed: 0, changed: 0, unchanged: 0 });
const diffShowUnchanged = ref(false);

const snapshotDiffFrom = ref<number | null>(null);
const snapshotDiffTo = ref<number | null>(null);

const visibleDiffFiles = computed(() =>
  diffShowUnchanged.value ? diffFiles.value : diffFiles.value.filter((f) => f.status !== "unchanged"),
);

function statusLabel(status: string): string {
  switch (status) {
    case "added":
      return t("新增");
    case "removed":
      return t("移除");
    case "changed":
      return t("已修改");
    default:
      return t("未变化");
  }
}

function summaryLine(s: SaveSummary | undefined, size: number): string {
  if (!s) return size ? formatBytes(size) : "";
  const parts: string[] = [];
  if (s.playtime) parts.push(s.playtime);
  if (s.location) parts.push(s.location);
  if (s.characters?.length) parts.push(s.characters.join("、"));
  if (s.unparsed) parts.push(t("未识别存档格式"));
  if (!parts.length) return formatBytes(size);
  return parts.join(" · ");
}

function changedSummary(e: SaveDiffEntry): string {
  if (e.status === "added") return e.to ? summaryLine(e.to, e.size_to) : formatBytes(e.size_to);
  if (e.status === "removed") return e.from ? summaryLine(e.from, e.size_from) : formatBytes(e.size_from);
  const parts: string[] = [];
  if ((e.from?.playtime || "") !== (e.to?.playtime || "")) parts.push(`${t("游玩时间")}: ${e.from?.playtime || "-"} → ${e.to?.playtime || "-"}`);
  if ((e.from?.location || "") !== (e.to?.location || "")) parts.push(`${t("地点")}: ${e.from?.location || "-"} → ${e.to?.location || "-"}`);
  if ((e.from?.characters || []).join(",") !== (e.to?.characters || []).join(",")) {
    parts.push(`${t("队伍")}: ${(e.from?.characters || []).join("、") || "-"} → ${(e.to?.characters || []).join("、") || "-"}`);
  }
  if (!parts.length) parts.push(`${formatBytes(e.size_from)} → ${formatBytes(e.size_to)}`);
  return parts.join("；");
}

async function compareSnapshots() {
  if (!snapshotDiffFrom.value || !snapshotDiffTo.value) {
    ElMessage.warning(t("请选择两个快照"));
    return;
  }
  if (snapshotDiffFrom.value === snapshotDiffTo.value) {
    ElMessage.warning(t("请选择两个不同的快照"));
    return;
  }
  diffVisible.value = true;
  diffLoading.value = true;
  diffFiles.value = [];
  diffShowUnchanged.value = false;
  const fromSnap = snapshots.value.find((s) => s.id === snapshotDiffFrom.value);
  const toSnap = snapshots.value.find((s) => s.id === snapshotDiffTo.value);
  diffTitle.value = `${fromSnap?.name || ""} → ${toSnap?.name || ""}`;
  try {
    const res = await api<SaveDiffResponse>(`/games/${id}/snapshots/diff?from=${snapshotDiffFrom.value}&to=${snapshotDiffTo.value}`);
    diffFiles.value = res.files;
    Object.assign(diffStats, res.stats);
  } catch (e: any) {
    ElMessage.error(e?.message || t("对比失败"));
  } finally {
    diffLoading.value = false;
  }
}

const snapshotCompareVisible = ref(false);
function openSnapshotCompare() {
  const list = snapshots.value;
  if (list.length < 2) {
    ElMessage.warning(t("至少需要两个快照才能对比"));
    return;
  }
  snapshotDiffTo.value = list[0].id;
  snapshotDiffFrom.value = list[1].id;
  snapshotCompareVisible.value = true;
}

function openSnapshotCompareWith(s: Snapshot) {
  const list = snapshots.value;
  const idx = list.findIndex((x) => x.id === s.id);
  if (idx < 0 || list.length < 2) return;
  const other = idx + 1 < list.length ? list[idx + 1] : list[idx - 1];
  if (other.created_at <= s.created_at) {
    snapshotDiffFrom.value = other.id;
    snapshotDiffTo.value = s.id;
  } else {
    snapshotDiffFrom.value = s.id;
    snapshotDiffTo.value = other.id;
  }
  snapshotCompareVisible.value = true;
}

async function compareRevision(rev: Revision) {
  if (!historyFile.value) return;
  const idx = revisions.value.findIndex((r) => r.version === rev.version);
  const older = revisions.value[idx + 1];
  if (!older) {
    ElMessage.warning(t("没有更早的版本可以对比"));
    return;
  }
  diffVisible.value = true;
  diffLoading.value = true;
  diffFiles.value = [];
  diffShowUnchanged.value = false;
  diffTitle.value = `${historyFile.value.name} · v${older.version} → v${rev.version}`;
  try {
    const res = await api<SaveDiffResponse>(
      `/games/${id}/saves/${historyFile.value.id}/diff?from=${older.version}&to=${rev.version}`,
    );
    diffFiles.value = res.files;
    Object.assign(diffStats, res.stats);
  } catch (e: any) {
    ElMessage.error(e?.message || t("对比失败"));
  } finally {
    diffLoading.value = false;
  }
}

/* ---------- admin edit ---------- */
const editVisible = ref(false);
const editSaving = ref(false);
const editForm = reactive({ name: "", description: "", tags: "", enabled: true });

function openEdit() {
  if (!detail.value) return;
  const g = detail.value.game;
  editForm.name = g.name;
  editForm.description = g.description;
  editForm.tags = g.tags;
  editForm.enabled = g.enabled;
  editVisible.value = true;
}

async function saveEdit() {
  if (!editForm.name.trim()) {
    ElMessage.warning("游戏名称不能为空");
    return;
  }
  editSaving.value = true;
  try {
    await api(`/games/${id}`, { method: "PATCH", body: { ...editForm, name: editForm.name.trim() } });
    ElMessage.success("已保存");
    editVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "保存失败");
  } finally {
    editSaving.value = false;
  }
}

function levelLabel(level: string): string {
  if (level === "error") return t("错误");
  if (level === "warn") return t("警告");
  return t("信息");
}
</script>

<template>
  <div class="page detail-page">
    <div class="crumb-row">
      <button class="back-link" @click="router.push('/library')">
        <el-icon><ArrowLeft /></el-icon>
        <span>{{ t("返回游戏库") }}</span>
      </button>
    </div>

    <div v-if="error" class="panel empty-box">
      <div class="big">{{ error }}</div>
      <el-button @click="load()">{{ t("重试") }}</el-button>
    </div>

    <div v-else-if="loading" class="panel empty-box">
      <el-icon class="is-loading" :size="28"><Refresh /></el-icon>
      <div class="muted">正在读取游戏信息…</div>
    </div>

    <template v-else-if="detail">
      <!-- hero -->
      <section class="hero panel">
        <div class="hero-cover" :class="`v${detail.game.id % 5}`">
          <img v-if="detail.has_icon && !iconFailed" :src="`/api/v1/games/${id}/icon?v=${coverStamp}`" :alt="detail.game.name" @error="iconFailed = true" />
          <span v-else class="hero-mono">{{ detail.game.name.slice(0, 1).toUpperCase() }}</span>
        </div>
        <div class="hero-main">
          <div class="hero-badges">
            <span class="engine-badge" :class="detail.game.engine">{{ detail.game.engine.toUpperCase() }}</span>
            <span v-if="detail.game.version" class="tag-pill">v{{ detail.game.version }}</span>
            <span v-if="!detail.game.enabled" class="state-badge off">{{ t("已停用") }}</span>
            <span v-else-if="detail.root_exists === false" class="state-badge off">{{ t("原目录丢失") }}</span>
            <span v-else class="state-badge on">{{ t("可运行") }}</span>
            <span v-if="detail.favorite" class="state-badge fav">{{ t("已收藏") }}</span>
            <span v-if="detail.rating_count" class="state-badge fav">{{ (detail.rating_avg || 0).toFixed(1) }} ★ ({{ detail.rating_count }})</span>
          </div>
          <h1>{{ detail.game.name }}</h1>
          <p class="hero-desc">{{ detail.game.description || t("这个游戏还没有简介。管理员可以在游戏详情中补充介绍和标签。") }}</p>
          <div v-if="tagList(detail.game.tags).length" class="tag-row">
            <span v-for="t in tagList(detail.game.tags)" :key="t" class="tag-pill">{{ t }}</span>
          </div>
          <div class="hero-actions">
            <form :action="`/launch/${id}`" method="post" target="_blank">
              <button type="submit" class="play-btn" :disabled="!detail.game.enabled">
                <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true"><path d="M8 5.5v13l11-6.5-11-6.5Z" fill="currentColor" /></svg>
                <span>{{ t("开始游戏") }}</span>
              </button>
            </form>
            <el-button size="large" @click="toggleFavorite">
              <el-icon><StarFilled v-if="detail.favorite" /><Star v-else /></el-icon>
              <span>{{ detail.favorite ? t("取消收藏") : t("收藏") }}</span>
            </el-button>
            <el-button v-if="detail.is_admin" size="large" @click="openEdit">
              <el-icon><Edit /></el-icon>
              <span>{{ t("编辑信息") }}</span>
            </el-button>
          </div>
        </div>
      </section>

      <!-- stats -->
      <section class="stat-grid">
        <div class="stat-card panel">
          <span class="stat-icon"><el-icon><Files /></el-icon></span>
          <div>
            <div class="stat-value">{{ activeSaves.length }}</div>
            <div class="stat-label">{{ t("云端存档文件") }}</div>
          </div>
        </div>
        <div class="stat-card panel">
          <span class="stat-icon green"><el-icon><Download /></el-icon></span>
          <div>
            <div class="stat-value">{{ formatBytes(totalBytes) }}</div>
            <div class="stat-label">{{ t("云端占用空间") }}</div>
          </div>
        </div>
        <div class="stat-card panel">
          <span class="stat-icon green"><el-icon><Clock /></el-icon></span>
          <div>
            <div class="stat-value small">{{ formatDuration(detail.playtime_seconds || 0) }}</div>
            <div class="stat-label">{{ t("累计游玩") }}</div>
          </div>
        </div>
        <div class="stat-card panel">
          <span class="stat-icon amber"><el-icon><VideoPlay /></el-icon></span>
          <div>
            <div class="stat-value">{{ detail.play_count }}</div>
            <div class="stat-label">{{ t("启动次数") }}</div>
          </div>
        </div>
        <div class="stat-card panel">
          <span class="stat-icon purple"><el-icon><Clock /></el-icon></span>
          <div>
            <div class="stat-value small">{{ formatDateTime(detail.last_played_at) }}</div>
            <div class="stat-label">{{ t("最近游玩") }}</div>
          </div>
        </div>
      </section>

      <!-- saves -->
      <section class="panel saves-panel">
        <div class="section-head">
          <div>
            <h2>{{ t("云端存档") }}</h2>
            <p>{{ t("存档保存在服务端数据库，按账号隔离。导入 / 导出内容为引擎原始存档文件。") }}</p>
          </div>
          <div class="section-actions">
            <input ref="fileInput" type="file" multiple class="hidden-input" @change="onFilesSelected" />
            <el-button :loading="importing" :title="t('可导入为 zip 压缩包或选择多个存档文件')" @click="pickFiles">
              <el-icon><Upload /></el-icon>
              <span>{{ t("导入存档 / zip") }}</span>
            </el-button>
            <el-button :disabled="!activeSaves.length" @click="exportAll">
              <el-icon><Download /></el-icon>
              <span>{{ t("导出全部") }}</span>
            </el-button>
            <el-button v-if="selectedSaveIds.length" :loading="batchSaving" @click="exportSelectedSaves">
              <el-icon><Download /></el-icon>
              <span>{{ t("导出所选") }} ({{ selectedSaveIds.length }})</span>
            </el-button>
            <el-button v-if="selectedSaveIds.length" type="danger" plain :loading="batchSaving" @click="batchDeleteSaves">
              <el-icon><Delete /></el-icon>
              <span>{{ t("删除所选") }} ({{ selectedSaveIds.length }})</span>
            </el-button>
            <el-button circle :title="t('刷新')" @click="load(true)">
              <el-icon><Refresh /></el-icon>
            </el-button>
          </div>
        </div>

        <div class="caveat">
          <el-icon><Warning /></el-icon>
          <span>
            {{ t("提示：") }}{{ t("游戏内读档列表由 global 存档维护。单独删除或恢复某个槽位后，若游戏内列表没有立即变化，属于引擎的元数据缓存现象；整批导入 / 导出一致性更好。") }}{{ t("覆盖存档会保留历史版本") }}（{{ detail.history_keep }}）。
          </span>
        </div>

        <el-table ref="saveTable" v-if="detail.saves.length" :data="pagedSaves" row-key="id" style="width: 100%" @selection-change="onSaveSelectionChange">
          <el-table-column type="selection" width="46" :reserve-selection="true" :selectable="(row: SaveMeta) => !row.deleted" />
          <el-table-column :label="t('存档')" min-width="270">
            <template #default="{ row }">
              <div class="save-title-row">
                <span class="save-slot">{{ slotLabel(row) }}</span>
                <span v-if="row.deleted" class="deleted-tag">{{ t("已删除") }}</span>
              </div>
              <div v-if="saveSummary(row).length" class="save-summary">{{ saveSummary(row).join(" · ") }}</div>
              <span class="file-name mono">{{ row.name }}</span>
            </template>
          </el-table-column>
          <el-table-column :label="t('大小')" width="110">
            <template #default="{ row }">{{ formatBytes(row.size) }}</template>
          </el-table-column>
          <el-table-column :label="t('版本')" width="90">
            <template #default="{ row }"><span class="mono">v{{ row.version }}</span></template>
          </el-table-column>
          <el-table-column :label="t('更新时间')" width="175">
            <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
          </el-table-column>
          <el-table-column :label="t('操作')" width="230" fixed="right">
            <template #default="{ row }">
              <el-button link type="primary" :disabled="row.deleted" @click="downloadSave(row)">
                <el-icon><Download /></el-icon>{{ t("下载") }}
              </el-button>
              <el-button link type="primary" @click="openHistory(row)">
                <el-icon><Clock /></el-icon>{{ t("历史") }}
              </el-button>
              <el-button v-if="!row.deleted" link type="danger" :loading="deletingId === row.id" @click="deleteSave(row)">
                <el-icon><Delete /></el-icon>{{ t("删除") }}
              </el-button>
            </template>
          </el-table-column>
        </el-table>
        <div v-if="saveTotal > 20" class="table-pager">
          <el-pagination
            v-model:current-page="savePage"
            v-model:page-size="savePageSize"
            :total="saveTotal"
            :page-sizes="[20, 50, 100, 200]"
            layout="total, sizes, prev, pager, next"
            background
            small
          />
        </div>
        <div v-if="!detail.saves.length" class="empty-box small">
          <el-icon :size="34" style="color: var(--faint)"><Files /></el-icon>
          <div class="big">{{ t("还没有云端存档") }}</div>
          <p>{{ t("点击“开始游戏”进入游戏并保存一次，存档就会自动同步到这里。也可以导入桌面版的原始存档文件。") }}</p>
        </div>
      </section>

      <!-- snapshots -->
      <section class="panel snapshots-panel">
        <div class="section-head">
          <div>
            <h2>{{ t("存档快照") }}</h2>
            <p>{{ t("把当前全部云端存档冻结为一个时间点，可随时整包下载或回滚。快照独立保存，每个游戏最多 {n} 个；带“自动”标记的是系统定时创建的快照。", { n: detail.snapshot_limit }) }}</p>
          </div>
          <div class="section-actions">
            <el-button v-if="snapshots.length >= 2" plain @click="openSnapshotCompare">
              <el-icon><Files /></el-icon>
              <span>{{ t("对比快照") }}</span>
            </el-button>
            <el-button v-if="selectedSnapshotIds.length" type="danger" plain :loading="batchSaving" @click="batchDeleteSnapshots">
              <el-icon><Delete /></el-icon>
              <span>{{ t("删除所选") }} ({{ selectedSnapshotIds.length }})</span>
            </el-button>
            <el-button type="primary" plain :disabled="!activeSaves.length" @click="openSnapshotDialog">
              <el-icon><Camera /></el-icon>
              <span>{{ t("创建快照") }}</span>
            </el-button>
            <el-button circle :title="t('刷新')" @click="load(true)">
              <el-icon><Refresh /></el-icon>
            </el-button>
          </div>
        </div>

        <el-table ref="snapshotTable" v-if="snapshots.length" :data="pagedSnapshots" row-key="id" style="width: 100%" @selection-change="onSnapshotSelectionChange">
          <el-table-column type="selection" width="46" :reserve-selection="true" />
          <el-table-column :label="t('快照')" min-width="220">
            <template #default="{ row }">
              <div class="snap-name">
                {{ row.name }}
                <el-tag v-if="row.auto" size="small" type="info" effect="plain">{{ t("自动") }}</el-tag>
                <el-tag v-if="row.locked" size="small" type="warning" effect="plain">{{ t("已锁定") }}</el-tag>
              </div>
              <div v-if="row.note" class="snap-note">{{ row.note }}</div>
            </template>
          </el-table-column>
          <el-table-column :label="t('内容')" width="170">
            <template #default="{ row }">{{ t("{n} 个文件", { n: row.file_count }) }} · {{ formatBytes(row.total_size) }}</template>
          </el-table-column>
          <el-table-column :label="t('创建时间')" width="175">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column :label="t('操作')" width="230" fixed="right">
            <template #default="{ row }">
              <el-button link type="warning" :loading="restoringSnapshotId === row.id" @click="restoreSnapshot(row)">
                <el-icon><RefreshLeft /></el-icon>{{ t("回滚") }}
              </el-button>
              <el-button link type="primary" @click="downloadSnapshot(row)">
                <el-icon><Download /></el-icon>{{ t("下载") }}
              </el-button>
              <el-button v-if="snapshots.length >= 2" link type="primary" @click="openSnapshotCompareWith(row)">
                <el-icon><Files /></el-icon>{{ t("对比") }}
              </el-button>
              <el-button link type="primary" @click="openSnapshotEdit(row)">{{ t("编辑") }}</el-button>
              <el-button link :type="row.locked ? 'warning' : 'info'" @click="toggleSnapshotLock(row)">
                {{ row.locked ? t("解锁") : t("锁定") }}
              </el-button>
              <el-button link type="danger" :loading="snapshotBusyId === row.id" @click="deleteSnapshot(row)">
                <el-icon><Delete /></el-icon>{{ t("删除") }}
              </el-button>
            </template>
          </el-table-column>
        </el-table>
        <div v-if="snapshotTotal > 20" class="table-pager">
          <el-pagination
            v-model:current-page="snapshotPage"
            v-model:page-size="snapshotPageSize"
            :total="snapshotTotal"
            :page-sizes="[20, 50, 100, 200]"
            layout="total, sizes, prev, pager, next"
            background
            small
          />
        </div>
        <div v-if="!snapshots.length" class="empty-box small">
          <el-icon :size="34" style="color: var(--faint)"><Camera /></el-icon>
          <div class="big">{{ t("还没有存档快照") }}</div>
          <p>{{ t("在重要剧情节点或尝试危险操作前创建一个快照，之后可以一键把整套云端存档恢复到当时的状态。") }}</p>
        </div>
      </section>

      <!-- reviews -->
      <section class="panel reviews-panel">
        <div class="section-head">
          <div>
            <h2>{{ t("玩家评价") }}</h2>
            <p>{{ t("评分与评价对所有玩家可见；每位玩家每个游戏只能提交一条评价，可随时修改或删除。") }}</p>
          </div>
          <div class="rating-summary">
            <el-rate :model-value="detail.rating_avg || 0" disabled allow-half />
            <span class="rating-score">{{ detail.rating_count ? (detail.rating_avg || 0).toFixed(1) : t("暂无评分") }}</span>
            <span class="rating-count">{{ t("{n} 条评价", { n: detail.rating_count || 0 }) }}</span>
          </div>
        </div>

        <div class="review-editor">
          <div class="review-editor-head">
            <strong>{{ detail.my_review ? t("我的评价") : t("写下你的评价") }}</strong>
            <span v-if="detail.my_review" class="review-edited">
              {{ t("上次更新：") }}{{ formatDateTime(detail.my_review.updated_at) }}
            </span>
          </div>
          <div class="review-form-grid">
            <el-rate v-model="reviewDraft.rating" size="large" />
            <el-input
              v-model="reviewDraft.comment"
              type="textarea"
              :rows="3"
              maxlength="500"
              show-word-limit
              :placeholder="t('分享你的游玩感受（可选）…')"
            />
          </div>
          <div class="review-editor-actions">
            <el-button type="primary" :loading="reviewSaving" :disabled="reviewDraft.rating < 1" @click="saveReview">
              {{ detail.my_review ? t("更新评价") : t("提交评价") }}
            </el-button>
            <el-button v-if="detail.my_review" type="danger" plain :loading="reviewSaving" @click="deleteMyReview">
              {{ t("删除我的评价") }}
            </el-button>
          </div>
        </div>

        <div v-if="(detail.reviews || []).length" class="review-list">
          <div v-for="rev in detail.reviews || []" :key="rev.user_id" class="review-item">
            <div class="review-item-head">
              <span class="review-author">{{ rev.username || t("玩家") }}</span>
              <el-rate :model-value="rev.rating" disabled size="small" />
              <span class="review-time">{{ formatDateTime(rev.updated_at) }}</span>
              <el-button
                v-if="detail.is_admin"
                link
                type="danger"
                size="small"
                class="review-admin-del"
                :loading="deletingReviewId === rev.user_id"
                @click="deleteReview(rev)"
              >
                <el-icon><Delete /></el-icon>{{ t("删除评价") }}
              </el-button>
            </div>
            <p v-if="rev.comment" class="review-comment">{{ rev.comment }}</p>
            <p v-else class="review-comment muted">{{ t("该玩家只留下了评分。") }}</p>
          </div>
        </div>
        <div v-else class="empty-box small">
          <el-icon :size="30" style="color: var(--faint)"><StarFilled /></el-icon>
          <div class="big">{{ t("还没有玩家评价") }}</div>
          <p>{{ t("成为第一个评价这个游戏的玩家吧。") }}</p>
        </div>
      </section>

      <!-- admin info -->
      <section v-if="detail.is_admin" class="panel admin-panel">
        <div class="section-head compact">
          <div>
            <h2>{{ t("管理员信息") }}</h2>
            <p>{{ t("游戏以只读方式原地挂载，下面的目录中的任何文件都不会被修改。") }}</p>
          </div>
          <div class="section-actions">
            <el-button type="primary" plain :loading="importingLocal" :disabled="detail.root_exists === false" @click="importLocalSaves">
              <el-icon><FolderOpened /></el-icon>
              <span>{{ t("导入原目录存档") }}</span>
            </el-button>
          </div>
        </div>
        <dl class="kv">
          <div><dt>{{ t("原始目录") }}</dt><dd class="mono">{{ detail.game.root_path }}</dd></div>
          <div><dt>{{ t("Web 根目录") }}</dt><dd class="mono">{{ detail.game.web_root }}/</dd></div>
          <div><dt>{{ t("游戏 Key") }}</dt><dd class="mono">{{ detail.game.key }}</dd></div>
          <div><dt>{{ t("单文件上限") }}</dt><dd>{{ Math.round(detail.max_save_bytes / 1024 / 1024) }} MB</dd></div>
        </dl>
        <div class="compat-card">
          <div class="compat-head">
            <div>
              <h3 class="events-title">{{ t("兼容性诊断") }}</h3>
              <p class="compat-sub">{{ t("汇总游戏内插件请求但运行时尚未实现的 Node 模块；出现较多时说明该游戏插件可能需要额外兼容。") }}</p>
            </div>
            <el-button size="small" :loading="compatLoading" @click="loadCompat">{{ t("刷新") }}</el-button>
          </div>
          <div v-if="compatModules.length" class="compat-mods">
            <el-tag v-for="m in compatModules" :key="m.module" type="warning" effect="plain">
              {{ m.module }} × {{ m.count }}
            </el-tag>
          </div>
          <div v-else class="compat-ok">{{ t("暂未发现缺失模块") }}</div>
          <div v-if="compatHasEmbeddedCheat" class="compat-toggle">
            <el-checkbox v-model="compatDisableCheat">{{ t("为此游戏禁用内置作弊 UI") }}</el-checkbox>
            <el-button size="small" type="primary" plain :loading="compatSaving" @click="saveCompatConfig">{{ t("保存运行配置") }}</el-button>
          </div>
        </div>
        <div class="events-head">
          <h3 class="events-title">{{ t("最近运行诊断") }}</h3>
          <div class="events-tools">
            <el-select v-model="eventLevel" size="small" style="width: 120px" @change="loadEvents(false)">
              <el-option :label="t('全部级别')" value="all" />
              <el-option :label="t('错误')" value="error" />
              <el-option :label="t('警告')" value="warn" />
              <el-option :label="t('信息')" value="info" />
            </el-select>
            <el-button size="small" :loading="eventsLoading" @click="loadEvents(false)">{{ t("刷新") }}</el-button>
            <el-button size="small" type="danger" plain :disabled="!events.length || eventsLoading" @click="clearEvents">{{ t("清空") }}</el-button>
          </div>
        </div>
        <div v-if="events.length" class="event-list">
          <div v-for="ev in events" :key="ev.id" class="event-row" :class="ev.level">
            <span class="event-level">{{ levelLabel(ev.level) }}</span>
            <span class="event-msg">{{ ev.message }}</span>
            <span class="event-time">{{ formatDateTime(ev.created_at) }}</span>
          </div>
        </div>
        <div v-else class="events-empty">{{ t("暂无运行诊断记录") }}</div>
        <div v-if="eventsHasMore" class="events-more">
          <el-button size="small" :loading="eventsLoading" @click="loadEvents(true)">{{ t("加载更多") }}</el-button>
        </div>
      </section>
    </template>

    <!-- history dialog -->
    <el-dialog v-model="historyVisible" :title="`${t('历史版本')} · ${historyFile?.name || ''}`" width="min(760px, 94vw)">
      <div v-loading="historyLoading" class="history-body">
        <p class="history-tip">{{ t("恢复历史版本会把该版本内容写回当前存档，并生成一个新的版本号；原当前内容不会被丢弃。") }}</p>
        <el-table v-if="revisions.length" :data="revisions" max-height="420">
          <el-table-column :label="t('版本')" width="82">
            <template #default="{ row }"><span class="mono">v{{ row.version }}</span></template>
          </el-table-column>
          <el-table-column :label="t('大小')" width="100">
            <template #default="{ row }">{{ formatBytes(row.size) }}</template>
          </el-table-column>
          <el-table-column :label="t('时间')" width="170">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column :label="t('来源')" width="110">
            <template #default="{ row }">{{ t(reasonLabel(row.reason)) }}</template>
          </el-table-column>
          <el-table-column :label="t('操作')" min-width="150">
            <template #default="{ row }">
              <el-button link type="primary" @click="downloadRevision(row)">{{ t("下载") }}</el-button>
              <el-button
                v-if="revisions.length > 1"
                link
                type="primary"
                :disabled="revisions[revisions.length - 1].version === row.version"
                @click="compareRevision(row)"
              >{{ t("对比") }}</el-button>
              <el-button link type="warning" @click="restoreRevision(row)">{{ t("恢复此版本") }}</el-button>
            </template>
          </el-table-column>
        </el-table>
        <div v-else-if="!historyLoading" class="empty-box small"><p>{{ t("暂无历史版本") }}</p></div>
      </div>
    </el-dialog>

    <!-- snapshot compare picker -->
    <el-dialog v-model="snapshotCompareVisible" :title="t('对比快照')" width="min(520px, 94vw)">
      <p class="history-tip">{{ t("选择两个快照，查看期间新增、移除或修改的存档文件及进度变化。") }}</p>
      <el-form label-width="72px">
        <el-form-item :label="t('较早快照')">
          <el-select v-model="snapshotDiffFrom" style="width: 100%">
            <el-option v-for="s in snapshots" :key="s.id" :label="`${s.name} · ${formatDateTime(s.created_at)}`" :value="s.id" />
          </el-select>
        </el-form-item>
        <el-form-item :label="t('较新快照')">
          <el-select v-model="snapshotDiffTo" style="width: 100%">
            <el-option v-for="s in snapshots" :key="s.id" :label="`${s.name} · ${formatDateTime(s.created_at)}`" :value="s.id" />
          </el-select>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="snapshotCompareVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" @click="snapshotCompareVisible = false; compareSnapshots()">{{ t("开始对比") }}</el-button>
      </template>
    </el-dialog>

    <!-- diff result dialog -->
    <el-dialog v-model="diffVisible" :title="`${t('存档对比')} · ${diffTitle}`" width="min(860px, 96vw)">
      <div v-loading="diffLoading" class="diff-body">
        <div class="diff-stats">
          <el-tag type="success" effect="plain">{{ t("新增") }} {{ diffStats.added }}</el-tag>
          <el-tag type="warning" effect="plain">{{ t("已修改") }} {{ diffStats.changed }}</el-tag>
          <el-tag type="danger" effect="plain">{{ t("移除") }} {{ diffStats.removed }}</el-tag>
          <el-tag type="info" effect="plain">{{ t("未变化") }} {{ diffStats.unchanged }}</el-tag>
          <el-checkbox v-model="diffShowUnchanged" style="margin-left: auto">{{ t("显示未变化的文件") }}</el-checkbox>
        </div>
        <el-table v-if="visibleDiffFiles.length" :data="visibleDiffFiles" max-height="460">
          <el-table-column :label="t('文件')" min-width="170">
            <template #default="{ row }">
              <div class="mono diff-name">{{ row.name }}</div>
              <div class="diff-kind">{{ t(kindLabel(row.kind)) }}</div>
            </template>
          </el-table-column>
          <el-table-column :label="t('状态')" width="90">
            <template #default="{ row }">
              <el-tag
                size="small"
                :type="row.status === 'added' ? 'success' : row.status === 'removed' ? 'danger' : row.status === 'changed' ? 'warning' : 'info'"
                effect="plain"
              >{{ statusLabel(row.status) }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column :label="t('变化')" min-width="300">
            <template #default="{ row }">
              <div v-if="row.status === 'unchanged'" class="diff-same">{{ summaryLine(row.to || row.from, row.size_to || row.size_from) }}</div>
              <div v-else class="diff-change">{{ changedSummary(row) }}</div>
            </template>
          </el-table-column>
        </el-table>
        <div v-else-if="!diffLoading" class="empty-box small">
          <p>{{ diffStats.unchanged ? t("两个版本的内容完全一致") : t("没有差异") }}</p>
        </div>
      </div>
      <template #footer>
        <el-button @click="diffVisible = false">{{ t("关闭") }}</el-button>
      </template>
    </el-dialog>

    <!-- snapshot edit dialog -->
    <el-dialog v-model="snapshotEditVisible" :title="t('编辑快照')" width="min(520px, 94vw)">
      <el-form label-position="top">
        <el-form-item :label="t('快照名称')">
          <el-input v-model="snapshotEditCache.name" maxlength="120" show-word-limit />
        </el-form-item>
        <el-form-item :label="t('备注')">
          <el-input v-model="snapshotEditCache.note" type="textarea" :rows="3" maxlength="500" show-word-limit />
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="snapshotEditCache.locked">{{ t("锁定此快照（自动清理与手动淘汰都会跳过它）") }}</el-checkbox>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="snapshotEditVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="snapshotEditSaving" @click="saveSnapshotEdit">{{ t("保存") }}</el-button>
      </template>
    </el-dialog>

    <!-- snapshot create dialog -->
    <el-dialog v-model="snapshotDialogVisible" :title="t('创建存档快照')" width="min(520px, 94vw)">
      <el-form label-position="top" @submit.prevent>
        <el-form-item :label="t('快照名称（可选）')">
          <el-input v-model="snapshotForm.name" maxlength="120" show-word-limit :placeholder="t('例如：第三章通关前（留空则按当前时间命名）')" />
        </el-form-item>
        <el-form-item :label="t('备注（可选）')">
          <el-input v-model="snapshotForm.note" type="textarea" :rows="3" maxlength="500" show-word-limit :placeholder="t('记录这个时间点的进度或目的')" />
        </el-form-item>
      </el-form>
      <p class="history-tip">{{ t("将冻结当前的 {n} 个云端存档文件（共 {s}）。快照不会随历史版本清理而丢失。", { n: activeSaves.length, s: formatBytes(totalBytes) }) }}</p>
      <template #footer>
        <el-button @click="snapshotDialogVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="snapshotSaving" @click="createSnapshot">{{ t("创建快照") }}</el-button>
      </template>
    </el-dialog>

    <!-- edit dialog -->
    <el-dialog v-model="editVisible" :title="t('编辑游戏信息')" width="min(560px, 94vw)">
      <el-form label-position="top">
        <el-form-item :label="t('游戏封面（PNG / JPEG / GIF / WebP，最大 2 MB）')">
          <div class="cover-edit-row">
            <div class="cover-edit-preview">
              <img v-if="detail?.has_icon && !iconFailed" :src="`/api/v1/games/${id}/icon?v=${coverStamp}`" alt="" @error="iconFailed = true" />
              <span v-else>{{ t("暂无封面") }}</span>
            </div>
            <div class="cover-edit-actions">
              <input ref="coverInput" type="file" accept="image/png,image/jpeg,image/gif,image/webp" class="hidden-input" @change="onCoverSelected" />
              <div class="cover-edit-buttons">
                <el-button size="small" :loading="coverUploading" @click="pickCover">{{ t("上传封面") }}</el-button>
                <el-button v-if="detail?.custom_cover" size="small" type="danger" plain :loading="coverUploading" @click="removeCover">{{ t("移除自定义封面") }}</el-button>
              </div>
              <span class="cover-edit-hint">{{ detail?.custom_cover ? t("当前使用上传的自定义封面") : t("当前使用游戏原目录图标（如有）") }}</span>
            </div>
          </div>
        </el-form-item>
        <el-form-item :label="t('显示名称')">
          <el-input v-model="editForm.name" maxlength="120" show-word-limit />
        </el-form-item>
        <el-form-item :label="t('简介')">
          <el-input v-model="editForm.description" type="textarea" :rows="4" maxlength="2000" show-word-limit :placeholder="t('展示在游戏库卡片和详情页上的介绍')" />
        </el-form-item>
        <el-form-item :label="t('标签（空格或逗号分隔）')">
          <el-input v-model="editForm.tags" maxlength="200" :placeholder="t('例如：RPG 奇幻 剧情')" />
        </el-form-item>
        <el-form-item :label="t('启用状态')">
          <div class="enable-switch">
            <el-switch v-model="editForm.enabled" />
            <span class="enable-switch-text" :class="{ off: !editForm.enabled }">
              {{ editForm.enabled ? t("已启用，玩家可以启动") : t("已停用，玩家无法启动") }}
            </span>
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="editVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="editSaving" @click="saveEdit">{{ t("保存") }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.crumb-row {
  margin-bottom: 14px;
}
.back-link {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 6px 10px 6px 6px;
  margin-left: -6px;
  border: 0;
  border-radius: 9px;
  background: transparent;
  color: var(--muted);
  font: 500 13.5px var(--font);
  cursor: pointer;
  transition: all 0.15s ease;
}
.back-link:hover {
  color: #fff;
  background: rgba(255, 255, 255, 0.05);
}

.hero {
  display: flex;
  gap: 26px;
  padding: 26px;
  margin-bottom: 18px;
}
.hero-cover {
  flex: none;
  width: 156px;
  height: 156px;
  border-radius: 18px;
  overflow: hidden;
  display: grid;
  place-items: center;
  background: linear-gradient(135deg, #4b3f8f, #22274d);
  box-shadow: 0 16px 36px rgba(0, 0, 0, 0.36), inset 0 0 0 1px rgba(255, 255, 255, 0.12);
}
.hero-cover.v0 {
  background: linear-gradient(135deg, #4b3f8f, #22274d);
}
.hero-cover.v1 {
  background: linear-gradient(135deg, #215c5c, #182b3c);
}
.hero-cover.v2 {
  background: linear-gradient(135deg, #7a4532, #2e2230);
}
.hero-cover.v3 {
  background: linear-gradient(135deg, #3c4f86, #1c2546);
}
.hero-cover.v4 {
  background: linear-gradient(135deg, #6b3466, #251d40);
}
.hero-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}
.hero-mono {
  font-size: 68px;
  font-weight: 800;
  color: rgba(255, 255, 255, 0.92);
  text-shadow: 0 10px 28px rgba(0, 0, 0, 0.3);
}
.hero-main {
  flex: 1;
  min-width: 0;
}
.hero-badges {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 7px;
  margin-bottom: 9px;
}
.state-badge {
  display: inline-flex;
  align-items: center;
  padding: 3px 9px;
  border-radius: 99px;
  font-size: 11.5px;
  font-weight: 600;
}
.state-badge.on {
  color: #8ff0d8;
  background: rgba(80, 218, 186, 0.13);
  border: 1px solid rgba(80, 218, 186, 0.28);
}
.state-badge.off {
  color: #ffc1c6;
  background: rgba(255, 110, 122, 0.13);
  border: 1px solid rgba(255, 110, 122, 0.28);
}
.state-badge.fav {
  color: #ffdd9b;
  background: rgba(255, 200, 100, 0.12);
  border: 1px solid rgba(255, 200, 100, 0.28);
}
.hero h1 {
  margin: 0;
  font-size: 26px;
  line-height: 1.3;
  letter-spacing: 0.3px;
  word-break: break-word;
}
.hero-desc {
  margin: 10px 0 0;
  color: var(--muted);
  line-height: 1.75;
  max-width: 780px;
  white-space: pre-line;
}
.tag-row {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 12px;
}
.hero-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 20px;
}
.hero-actions form {
  display: flex;
}
.play-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  height: 40px;
  padding: 0 22px;
  border: 0;
  border-radius: 10px;
  background: linear-gradient(135deg, #8b9aff, #6f80f5);
  color: #0d1020;
  font: 700 14px var(--font);
  cursor: pointer;
  box-shadow: 0 10px 24px rgba(111, 128, 245, 0.32);
  transition: all 0.18s ease;
}
.play-btn:hover:not(:disabled) {
  filter: brightness(1.08);
  transform: translateY(-1px);
}
.play-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
  box-shadow: none;
}

.stat-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 14px;
  margin-bottom: 18px;
}
.stat-card {
  display: flex;
  align-items: center;
  gap: 13px;
  padding: 16px 17px;
  border-radius: 15px;
}
.stat-icon {
  display: grid;
  place-items: center;
  width: 40px;
  height: 40px;
  flex: none;
  border-radius: 12px;
  font-size: 18px;
  color: #b8c1ff;
  background: rgba(127, 143, 255, 0.14);
  border: 1px solid rgba(127, 143, 255, 0.2);
}
.stat-icon.green {
  color: #8ff0d8;
  background: rgba(80, 218, 186, 0.12);
  border-color: rgba(80, 218, 186, 0.2);
}
.stat-icon.amber {
  color: #ffd18a;
  background: rgba(255, 180, 80, 0.12);
  border-color: rgba(255, 180, 80, 0.2);
}
.stat-icon.purple {
  color: #e1b8ff;
  background: rgba(200, 130, 255, 0.12);
  border-color: rgba(200, 130, 255, 0.2);
}
.stat-value {
  font-size: 21px;
  font-weight: 800;
  line-height: 1.25;
  letter-spacing: 0.2px;
  white-space: nowrap;
}
.stat-value.small {
  font-size: 13.5px;
  font-weight: 700;
  line-height: 1.4;
}
.stat-label {
  margin-top: 3px;
  color: var(--faint);
  font-size: 12px;
}

.saves-panel,
.snapshots-panel,
.reviews-panel,
.admin-panel {
  padding: 22px 24px 24px;
  margin-bottom: 18px;
}
.table-pager {
  display: flex;
  justify-content: flex-end;
  margin-top: 12px;
  max-width: 100%;
  overflow-x: auto;
}
.snap-name {
  font-size: 13.5px;
  font-weight: 700;
  color: #f1f3fb;
  word-break: break-word;
}
.snap-note {
  margin-top: 3px;
  color: var(--muted);
  font-size: 12px;
  line-height: 1.5;
  word-break: break-word;
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
  margin-bottom: 14px;
}
.section-head.compact {
  margin-bottom: 12px;
}
.section-head h2 {
  margin: 0;
  font-size: 18px;
  letter-spacing: 0.2px;
}
.section-head p {
  margin: 6px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
}
.section-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.hidden-input {
  display: none;
}
.caveat {
  display: flex;
  gap: 8px;
  align-items: flex-start;
  padding: 10px 13px;
  margin-bottom: 14px;
  border-radius: 11px;
  background: rgba(255, 182, 92, 0.075);
  border: 1px solid rgba(255, 182, 92, 0.2);
  color: #e7c695;
  font-size: 12.5px;
  line-height: 1.65;
}
.caveat .el-icon {
  margin-top: 3px;
  flex: none;
}
.caveat code {
  padding: 1px 5px;
  border-radius: 4px;
  background: rgba(255, 255, 255, 0.09);
  font-size: 11.5px;
}
.file-name {
  display: block;
  margin-top: 3px;
  font-size: 11.5px;
  color: var(--faint);
}
.save-title-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.save-slot {
  font-size: 13.5px;
  font-weight: 700;
  color: #f1f3fb;
}
.save-summary {
  margin-top: 3px;
  color: #b8c0da;
  font-size: 12px;
  line-height: 1.5;
  word-break: break-word;
}
.deleted-tag {
  display: inline-block;
  margin-left: 7px;
  padding: 1px 7px;
  border-radius: 99px;
  font-size: 10.5px;
  color: #ffb3ba;
  background: rgba(255, 110, 122, 0.14);
  border: 1px solid rgba(255, 110, 122, 0.25);
}
.empty-box.small {
  padding: 38px 18px;
}
.empty-box p {
  margin: 0;
  max-width: 520px;
  line-height: 1.7;
  font-size: 13px;
}

.kv {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px 22px;
  margin: 0;
}
.kv > div {
  min-width: 0;
}
.kv dt {
  color: var(--faint);
  font-size: 11.5px;
  margin-bottom: 4px;
}
.kv dd {
  margin: 0;
  color: var(--text);
  font-size: 13px;
  word-break: break-all;
  line-height: 1.55;
}
.events-title {
  margin: 20px 0 9px;
  font-size: 14px;
  color: var(--muted);
  font-weight: 600;
}
.compat-card {
  margin-top: 16px;
  padding: 14px 16px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: rgba(255, 255, 255, 0.025);
}
.compat-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
}
.compat-sub {
  margin: 4px 0 8px;
  color: var(--faint);
  font-size: 12px;
  line-height: 1.55;
}
.compat-mods {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin: 8px 0;
}
.compat-ok {
  color: var(--faint);
  font-size: 12.5px;
  margin: 6px 0;
}
.compat-toggle {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 8px;
}
.events-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 20px;
  margin-bottom: 9px;
}
.events-head .events-title {
  margin: 0;
}
.events-tools {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.events-empty {
  padding: 14px 10px;
  color: var(--muted);
  font-size: 12.5px;
}
.events-more {
  display: flex;
  justify-content: center;
  margin-top: 10px;
}
.event-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 230px;
  overflow: auto;
}
.event-row {
  display: grid;
  grid-template-columns: 46px 1fr auto;
  gap: 9px;
  align-items: start;
  padding: 8px 10px;
  border-radius: 9px;
  background: rgba(255, 255, 255, 0.03);
  font-size: 12px;
  line-height: 1.55;
}
.event-level {
  font-weight: 700;
  color: #ffb3ba;
}
.event-row.warn .event-level {
  color: #ffd18a;
}
.event-row.info .event-level {
  color: #9fb0ff;
}
.event-msg {
  color: #ccd1e3;
  word-break: break-word;
}
.event-time {
  color: var(--faint);
  white-space: nowrap;
  font-size: 11px;
}

.history-body {
  min-height: 120px;
}
.cover-edit-row {
  display: flex;
  align-items: center;
  gap: 14px;
  width: 100%;
}
.cover-edit-preview {
  width: 82px;
  height: 82px;
  flex: none;
  border-radius: 12px;
  overflow: hidden;
  display: grid;
  place-items: center;
  background: rgba(8, 10, 18, 0.4);
  border: 1px solid var(--line);
  color: var(--muted);
  font-size: 12px;
}
.cover-edit-preview img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.cover-edit-actions {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
.cover-edit-buttons {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.cover-edit-hint {
  color: var(--muted);
  font-size: 12px;
}
.diff-stats {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.diff-name {
  font-size: 12.5px;
  word-break: break-all;
}
.diff-kind {
  color: var(--faint);
  font-size: 11.5px;
  margin-top: 2px;
}
.diff-change {
  font-size: 13px;
  line-height: 1.5;
}
.diff-same {
  color: var(--faint);
  font-size: 13px;
}
.history-tip {
  margin: 0 0 13px;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.65;
}

.rating-summary {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.rating-score {
  font-size: 18px;
  font-weight: 700;
  color: #ffd18a;
  font-variant-numeric: tabular-nums;
}
.rating-count {
  color: var(--muted);
  font-size: 12px;
}
.review-editor {
  padding: 14px 16px;
  border: 1px solid var(--line);
  border-radius: 13px;
  background: rgba(8, 10, 18, 0.28);
  margin-bottom: 18px;
}
.review-editor-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  margin-bottom: 10px;
  font-size: 13.5px;
}
.review-edited {
  color: var(--faint);
  font-size: 11.5px;
}
.review-form-grid {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.review-form-grid :deep(.el-textarea__inner) {
  background: rgba(8, 10, 18, 0.42);
  border-radius: 10px;
}
.review-editor-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-top: 12px;
}
.review-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.review-item {
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: rgba(255, 255, 255, 0.022);
}
.review-item-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.review-author {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
.review-time {
  color: var(--faint);
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
}
.review-admin-del {
  margin-left: auto;
}
.review-comment {
  margin: 7px 0 0;
  color: var(--muted);
  font-size: 13px;
  line-height: 1.65;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

@media (max-width: 960px) {
  .stat-grid {
    grid-template-columns: repeat(2, 1fr);
  }
}
@media (max-width: 700px) {
  .hero {
    flex-direction: column;
    gap: 16px;
    padding: 20px;
  }
  .hero-cover {
    width: 112px;
    height: 112px;
    border-radius: 16px;
  }
  .hero-mono {
    font-size: 50px;
  }
  .stat-grid {
    grid-template-columns: 1fr 1fr;
  }
  .kv {
    grid-template-columns: 1fr;
  }
  .saves-panel,
  .snapshots-panel,
  .reviews-panel,
  .admin-panel {
    padding: 18px 16px 18px;
  }
  .event-row {
    grid-template-columns: 42px 1fr;
  }
  .event-time {
    display: none;
  }
}
.enable-switch {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}
.enable-switch-text {
  color: var(--accent-2);
  font-size: 13px;
  font-weight: 600;
}
.enable-switch-text.off {
  color: var(--muted);
}
</style>
