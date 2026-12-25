<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from "vue";
import { useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { Refresh, Search, Plus, Delete, Monitor, FolderOpened, VideoPlay, Download, Upload, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type {
  AdminInfo,
  ArchiveUploadJob,
  ArchiveUploadSession,
  Candidate,
  GameListResponse,
  GameSummary,
  StorageBackendView,
} from "../types";
import { locale, t } from "../i18n";
import { formatBytes } from "../format";
import { sha256Blob } from "../sha256";
import StorageBrowserDialog from "../components/StorageBrowserDialog.vue";

const router = useRouter();
const info = ref<AdminInfo | null>(null);
const games = ref<GameSummary[]>([]);
const loadingGames = ref(true);
const gamesError = ref("");
const accessFilter = ref<"all" | "public" | "restricted">("all");
const publicCount = computed(() => games.value.filter((g) => (g.access_mode || "public") !== "restricted").length);
const restrictedCount = computed(() => games.value.length - publicCount.value);
const filteredGames = computed(() =>
  games.value.filter((g) => accessFilter.value === "all" || (g.access_mode || "public") === accessFilter.value)
);
const scanPath = ref("");
const scanSource = ref<"local" | "smb" | "s3">("local");
const s3ScanPrefix = ref("");
const lastScanSource = ref<"local" | "smb" | "s3">("local");
const backends = ref<StorageBackendView[]>([]);
const s3BackendId = ref(0);
const smbBackendId = ref(0);
const localBackendId = ref(0);
const browserVisible = ref(false);
const browserInitialPath = ref("");
const scanning = ref(false);
const scanningDone = ref(false);
const candidates = ref<Candidate[]>([]);
const selected = ref<string[]>([]);
const adding = ref(false);
const resultNote = ref("");
const busyId = ref<number | null>(null);
const failedIcons = ref<Record<number, boolean>>({});
const selectedGameIds = ref<number[]>([]);
const batchVisible = ref(false);
const batchSaving = ref(false);
const batchForm = reactive({ enabledMode: "keep" as "keep" | "enable" | "disable", tagsAdd: "", tagsRemove: "", clearTags: false });

function onGameSelectionChange(rows: GameSummary[]) {
  selectedGameIds.value = rows.map((r) => r.id);
}

function openBatchDialog(rows: GameSummary[]) {
  if (!rows.length) {
    ElMessage.warning(t("请先勾选要操作的游戏"));
    return;
  }
  batchForm.enabledMode = "keep";
  batchForm.tagsAdd = "";
  batchForm.tagsRemove = "";
  batchForm.clearTags = false;
  batchVisible.value = true;
}

async function submitBatch() {
  if (batchForm.enabledMode === "keep" && !batchForm.tagsAdd.trim() && !batchForm.tagsRemove.trim() && !batchForm.clearTags) {
    ElMessage.warning(t("没有需要修改的内容"));
    return;
  }
  batchSaving.value = true;
  try {
    const res = await api<{ updated: number }>("/admin/games/batch", {
      method: "POST",
      body: {
        ids: selectedGameIds.value,
        enabled: batchForm.enabledMode === "keep" ? null : batchForm.enabledMode === "enable",
        tags_add: batchForm.tagsAdd.trim(),
        tags_remove: batchForm.tagsRemove.trim(),
        clear_tags: batchForm.clearTags,
      },
    });
    ElMessage.success(t("已更新 {n} 个游戏", { n: res.updated }));
    batchVisible.value = false;
    selectedGameIds.value = [];
    await loadGames(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量更新失败"));
  } finally {
    batchSaving.value = false;
  }
}

async function loadGames(silent = false) {
  if (!silent) loadingGames.value = true;
  gamesError.value = "";
  try {
    const res = await api<GameListResponse>("/games");
    games.value = res.games;
  } catch (e: any) {
    gamesError.value = e?.message || t("读取游戏列表失败");
  } finally {
    loadingGames.value = false;
  }
}

async function loadInfo() {
  try {
    const res = await api<AdminInfo>("/admin/info");
    info.value = { ...res, library_roots: res.library_roots || [] };
    if (!scanPath.value && info.value.library_roots.length) scanPath.value = info.value.library_roots[0];
    if (!s3ScanPrefix.value && info.value.s3_prefix) s3ScanPrefix.value = info.value.s3_prefix;
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取配置失败"));
  }
}

async function loadBackends() {
  try {
    const res = await api<{ backends: StorageBackendView[] }>("/admin/storage-backends");
    backends.value = res.backends || [];
  } catch {
    /* ignore: older servers or tests without backend listing */
  }
}

const enabledBackends = computed(() => backends.value.filter((b) => b.enabled));
interface S3ScanOption {
  id: number;
  name: string;
  bucket: string;
  prefix: string;
}
const s3Options = computed<S3ScanOption[]>(() => {
  const out: S3ScanOption[] = [];
  if (info.value?.s3_configured) {
    out.push({
      id: 0,
      name: t("默认对象存储（环境变量）"),
      bucket: info.value.s3_bucket || "",
      prefix: info.value.s3_prefix || "",
    });
  }
  for (const b of enabledBackends.value) {
    if (b.kind === "s3") out.push({ id: b.id, name: b.name, bucket: b.bucket || "", prefix: b.prefix || "" });
  }
  return out;
});
const smbOptions = computed(() => enabledBackends.value.filter((b) => b.kind === "smb"));
const localOptions = computed(() => enabledBackends.value.filter((b) => b.kind === "local"));
const currentS3 = computed(() => s3Options.value.find((o) => o.id === s3BackendId.value) || s3Options.value[0] || null);
const currentSmb = computed(() => smbOptions.value.find((b) => b.id === smbBackendId.value) || smbOptions.value[0] || null);
const currentLocal = computed(() => localOptions.value.find((b) => b.id === localBackendId.value) || null);
const browserBackendId = computed(() => {
  if (scanSource.value === "s3") return currentS3.value?.id || 0;
  if (scanSource.value === "smb") return currentSmb.value?.id || 0;
  return currentLocal.value?.id || 0;
});
const canBrowse = computed(() => {
  if (scanSource.value === "s3") return !!currentS3.value;
  if (scanSource.value === "smb") return !!currentSmb.value || !!scanPath.value.trim();
  return true;
});
const browseHint = computed(() => {
  if (scanSource.value === "s3") return currentS3.value ? t("打开对象存储前缀浏览器") : t("对象存储未配置，无法浏览");
  if (scanSource.value === "smb" && !currentSmb.value) return t("指定 SMB 存储后端后可浏览共享目录，或直接输入路径");
  return t("像文件浏览器一样选择扫描目录");
});

function openBrowser() {
  if (!canBrowse.value) {
    ElMessage.warning(browseHint.value);
    return;
  }
  if (scanSource.value === "s3") {
    browserInitialPath.value = s3ScanPrefix.value.trim() || currentS3.value?.prefix || "";
  } else {
    browserInitialPath.value = scanPath.value.trim();
  }
  browserVisible.value = true;
}

function onBrowserSelect(path: string) {
  if (scanSource.value === "s3") s3ScanPrefix.value = path;
  else scanPath.value = path;
}

function onS3BackendChange(id: number) {
  s3BackendId.value = id;
  const opt = s3Options.value.find((o) => o.id === id);
  if (opt) s3ScanPrefix.value = opt.prefix;
}

function onSmbBackendChange(id: number) {
  smbBackendId.value = id;
}

function onLocalBackendChange(id: number) {
  localBackendId.value = id;
}

function canRescanLast(): boolean {
  if (lastScanSource.value === "s3") return !!currentS3.value;
  if (lastScanSource.value === "smb") return smbOptions.value.length > 0 || !!scanPath.value.trim();
  if (lastScanSource.value === "local" && currentLocal.value && !scanPath.value.trim()) return true;
  return !!scanPath.value.trim();
}

onMounted(() => {
  void loadInfo();
  void loadBackends();
  void loadGames();
});

watch(scanSource, (src) => {
  if (src === "smb" && currentSmb.value) scanPath.value = "";
});

const addable = computed(() => candidates.value.filter((c) => !c.already));
const allSelected = computed(() => addable.value.length > 0 && addable.value.every((c) => selected.value.includes(c.path)));

function looksLikeSMBPath(p: string): boolean {
  return /^[\\/]{2}/.test(p || "") && !/^[\\/]{2}[?.][\\/]/.test(p || "");
}

function scanInputPlaceholder(): string {
  if (scanSource.value === "smb")
    return currentSmb.value ? t("例如 游戏目录（留空扫描共享根目录）") : t("例如 SMB 共享路径") + " \\\\192.168.1.5\\Disk1\\test";
  if (scanSource.value === "local" && currentLocal.value) return t("留空扫描该本地存储后端根目录，或输入其子目录");
  return t("例如 D:\\Games 或 /srv/games");
}

async function scan(showMessage = true, keepNote = false) {
  const source = scanSource.value;
  const p = source === "s3" ? s3ScanPrefix.value.trim() : scanPath.value.trim();
  if (source === "s3") {
    if (!currentS3.value) {
      ElMessage.warning(t("对象存储未配置"));
      return;
    }
  } else if (source === "smb") {
    if (!currentSmb.value && !p) {
      ElMessage.warning(t("请输入服务器上的游戏目录路径"));
      return;
    }
  } else if (!p && !currentLocal.value) {
    ElMessage.warning(t("请输入服务器上的游戏目录路径"));
    return;
  }
  scanning.value = true;
  if (!keepNote) resultNote.value = "";
  lastScanSource.value = source;
  try {
    let body: Record<string, unknown>;
    if (source === "s3") {
      body = { source: "s3", prefix: p };
      if (currentS3.value && currentS3.value.id > 0) body.backend_id = currentS3.value.id;
    } else if (source === "smb") {
      body = { source: "smb", path: p };
      if (currentSmb.value) body.backend_id = currentSmb.value.id;
    } else {
      body = { source, path: p };
      if (currentLocal.value) body.backend_id = currentLocal.value.id;
    }
    const res = await api<{ candidates: Candidate[] }>("/admin/scan", { method: "POST", body });
    candidates.value = res.candidates;
    selected.value = res.candidates.filter((c) => !c.already).map((c) => c.path);
    scanningDone.value = true;
    if (showMessage) {
      if (res.candidates.length === 0)
        ElMessage.warning(
          source === "s3" ? t("该前缀下没有检测到 RPG Maker MV / MZ 游戏") : t("该目录下没有检测到 RPG Maker MV / MZ 游戏")
        );
      else
        ElMessage.success(
          t("找到 {total} 个游戏，其中 {addable} 个可以登记", {
            total: res.candidates.length,
            addable: res.candidates.filter((c) => !c.already).length,
          })
        );
    }
  } catch (e: any) {
    ElMessage.error(e?.message || t("扫描失败"));
  } finally {
    scanning.value = false;
  }
}

function useRoot(root: string) {
  scanPath.value = root;
  void scan();
}

function toggleSelect(path: string) {
  const i = selected.value.indexOf(path);
  if (i >= 0) selected.value.splice(i, 1);
  else selected.value.push(path);
}

function toggleAll() {
  if (allSelected.value) selected.value = [];
  else selected.value = addable.value.map((c) => c.path);
}

async function addSelected() {
  if (!selected.value.length) {
    ElMessage.warning(t("请先勾选要登记的游戏"));
    return;
  }
  adding.value = true;
  try {
    const chosen = candidates.value.filter((c) => selected.value.includes(c.path));
    const useItems = chosen.some((c) => (c.storage_backend_id || 0) > 0);
    const body = useItems
      ? { items: chosen.map((c) => ({ path: c.path, backend_id: c.storage_backend_id || 0 })) }
      : { paths: selected.value };
    const res = await api<{ added: { name: string }[]; skipped: string[]; failed: { path: string; error: string }[] }>("/admin/games", {
      method: "POST",
      body,
    });
    const parts = [t("成功登记 {n} 个", { n: res.added.length })];
    if (res.skipped.length) parts.push(t("跳过已登记 {n} 个", { n: res.skipped.length }));
    if (res.failed.length) parts.push(t("失败 {n} 个", { n: res.failed.length }));
    resultNote.value =
      parts.join(t("，")) +
      (res.failed.length
        ? t("。失败示例：{path}（{error}）", { path: res.failed[0].path, error: res.failed[0].error })
        : t("。现在可以去游戏库启动了。"));
    ElMessage.success(t("已登记 {n} 个游戏", { n: res.added.length }));
    await loadGames(true);
    if (canRescanLast()) await scan(false, true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("登记失败"));
  } finally {
    adding.value = false;
  }
}

async function toggleEnabled(g: GameSummary, enabled: boolean) {
  busyId.value = g.id;
  try {
    await api(`/games/${g.id}`, { method: "PATCH", body: { enabled } });
    g.enabled = enabled;
    ElMessage.success(enabled ? t("已启用") : t("已停用"));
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
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    busyId.value = null;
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

async function removeGame(g: GameSummary) {
  try {
    await ElMessageBox.confirm(
      t("确定移除“{name}”的登记吗？这会同时删除所有玩家在该游戏下的云端存档，但不会删除或修改磁盘上的原始游戏目录。", { name: g.name }),
      t("移除游戏登记"),
      { type: "warning", confirmButtonText: t("移除登记"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  busyId.value = g.id;
  try {
    await api(`/admin/games/${g.id}`, { method: "DELETE" });
    ElMessage.success(t("已移除游戏登记"));
    await loadGames(true);
    if (scanningDone.value && canRescanLast()) await scan(false);
  } catch (e: any) {
    ElMessage.error(e?.message || t("移除失败"));
  } finally {
    busyId.value = null;
  }
}

function downloadBackup() {
  window.location.href = "/api/v1/admin/backup";
}

interface ArchiveUploadState {
  filename: string;
  phase: "hashing" | "uploading" | "converting" | "done" | "failed";
  uploadPercent: number;
  job: ArchiveUploadJob | null;
  sessionId?: string;
  error?: string;
}

const archiveInput = ref<HTMLInputElement | null>(null);
const archiveUpload = ref<ArchiveUploadState | null>(null);
const archiveCancelled = ref(false);
const archiveBusy = computed(() => {
  const p = archiveUpload.value?.phase;
  return p === "hashing" || p === "uploading" || p === "converting";
});
const maxArchiveBytes = computed(() => (info.value?.max_archive_upload_mb || 4096) * 1024 * 1024);
const archivePercent = computed(() => {
  const s = archiveUpload.value;
  if (!s) return 0;
  if (s.phase === "uploading") return s.uploadPercent;
  return s.phase === "converting" || s.phase === "hashing" ? 0 : 100;
});
const archiveProgressStatus = computed<"success" | "exception" | undefined>(() => {
  if (archiveUpload.value?.phase === "done") return "success";
  if (archiveUpload.value?.phase === "failed") return "exception";
  return undefined;
});
let archivePollTimer: number | undefined;

function archivePhaseLabel(phase: string): string {
  switch (phase) {
    case "hashing":
      return t("校验中");
    case "uploading":
      return t("上传中");
    case "converting":
      return t("转换中");
    case "done":
      return t("已完成");
    case "failed":
      return t("失败");
    default:
      return phase;
  }
}

function stopArchivePolling() {
  if (archivePollTimer !== undefined) {
    window.clearInterval(archivePollTimer);
    archivePollTimer = undefined;
  }
}

function startArchivePolling(id: string) {
  stopArchivePolling();
  archivePollTimer = window.setInterval(() => void pollArchiveJob(id), 1000);
}

function pickGameArchive() {
  if (archiveBusy.value) return;
  archiveInput.value?.click();
}

interface SavedArchiveUpload {
  id: string;
  filename: string;
  size: number;
  lastModified: number;
}

const ARCHIVE_UPLOAD_STORAGE_KEY = "rmo_archive_upload_session";
const ARCHIVE_UPLOAD_CHUNK_SIZE = 4 << 20;

function saveArchiveUploadSession(file: File, id: string) {
  try {
    const saved: SavedArchiveUpload = { id, filename: file.name, size: file.size, lastModified: file.lastModified };
    localStorage.setItem(ARCHIVE_UPLOAD_STORAGE_KEY, JSON.stringify(saved));
  } catch {
    /* ignore storage failures */
  }
}

function clearArchiveUploadSession() {
  try {
    localStorage.removeItem(ARCHIVE_UPLOAD_STORAGE_KEY);
  } catch {
    /* ignore storage failures */
  }
}

function loadArchiveUploadSession(file: File): SavedArchiveUpload | null {
  try {
    const raw = localStorage.getItem(ARCHIVE_UPLOAD_STORAGE_KEY);
    if (!raw) return null;
    const saved = JSON.parse(raw) as Partial<SavedArchiveUpload>;
    if (saved.id && saved.filename === file.name && saved.size === file.size && saved.lastModified === file.lastModified) {
      return saved as SavedArchiveUpload;
    }
  } catch {
    /* ignore malformed state */
  }
  return null;
}

function xhrRequest<T>(
  method: string,
  url: string,
  body?: any,
  headers?: Record<string, string>,
  onUploadProgress?: (loaded: number, total: number) => void
): Promise<{ status: number; data: T | null }> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open(method, url);
    xhr.setRequestHeader("Accept-Language", locale.value === "en" ? "en" : "zh-CN");
    if (headers) {
      for (const [key, value] of Object.entries(headers)) xhr.setRequestHeader(key, value);
    }
    if (onUploadProgress) {
      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable && ev.total > 0) onUploadProgress(ev.loaded, ev.total);
      };
    }
    xhr.onerror = () => reject(new Error(t("无法连接服务器，请检查网络或服务是否运行")));
    xhr.onload = () => {
      let data: T | null;
      try {
        data = xhr.responseText ? (JSON.parse(xhr.responseText) as T) : null;
      } catch {
        data = null;
      }
      resolve({ status: xhr.status, data });
    };
    xhr.send(body ?? null);
  });
}

function xhrErrorMessage(data: any, status: number): string {
  return (data && typeof data.error === "string" && data.error) || t("请求失败 ({status})", { status });
}

// Uploads the archive in resumable chunks: progress is stored on the server
// (offset via X-RMO-Offset) and the session ID is kept in localStorage so a
// transient network failure or page reload can continue from the last chunk.
async function uploadArchiveResumable(
  file: File,
  expectedSha256: string,
  onProgress: (percent: number) => void,
  onSession: (id: string) => void
): Promise<{ job: ArchiveUploadJob }> {
  let session: ArchiveUploadSession | null = null;
  const saved = loadArchiveUploadSession(file);
  if (saved) {
    const res = await xhrRequest<{ upload: ArchiveUploadSession }>(
      "GET",
      `/api/v1/admin/games/upload/sessions/${encodeURIComponent(saved.id)}`
    );
    if (res.status === 200 && res.data?.upload && res.data.upload.size === file.size) {
      session = res.data.upload;
    } else if (res.status === 404) {
      clearArchiveUploadSession();
    }
  }
  if (!session) {
    const res = await xhrRequest<{ upload: ArchiveUploadSession }>(
      "POST",
      "/api/v1/admin/games/upload/init",
      JSON.stringify({ filename: file.name, size: file.size, sha256: expectedSha256 }),
      { "Content-Type": "application/json" }
    );
    if (res.status < 200 || res.status >= 300 || !res.data?.upload) {
      throw new Error(xhrErrorMessage(res.data, res.status));
    }
    session = res.data.upload;
    saveArchiveUploadSession(file, session.id);
  }
  onSession(session.id);
  const report = (received: number) => onProgress(Math.min(100, Math.round((received / file.size) * 100)));
  let offset = session.received || 0;
  report(offset);
  let failures = 0;
  while (offset < file.size) {
    if (archiveCancelled.value) throw new Error(t("已取消上传"));
    const end = Math.min(file.size, offset + ARCHIVE_UPLOAD_CHUNK_SIZE);
    const chunk = file.slice(offset, end);
    try {
      const res = await xhrRequest<{ upload: ArchiveUploadSession }>(
        "PUT",
        `/api/v1/admin/games/upload/sessions/${encodeURIComponent(session.id)}`,
        chunk,
        { "X-RMO-Offset": String(offset) },
        (loaded) => report(offset + loaded)
      );
      if (res.status === 409) {
        const latest = await xhrRequest<{ upload: ArchiveUploadSession }>(
          "GET",
          `/api/v1/admin/games/upload/sessions/${encodeURIComponent(session.id)}`
        );
        if (latest.status !== 200 || !latest.data?.upload) {
          throw new Error(xhrErrorMessage(latest.data, latest.status));
        }
        offset = latest.data.upload.received;
        failures = 0;
        continue;
      }
      if (res.status < 200 || res.status >= 300 || !res.data?.upload) {
        if (res.status === 404) clearArchiveUploadSession();
        throw new Error(xhrErrorMessage(res.data, res.status));
      }
      offset = res.data.upload.received;
      failures = 0;
      report(offset);
    } catch (e) {
      failures++;
      if (failures > 3) throw e;
      await new Promise((resolve) => window.setTimeout(resolve, 1000 * failures));
      try {
        const latest = await xhrRequest<{ upload: ArchiveUploadSession }>(
          "GET",
          `/api/v1/admin/games/upload/sessions/${encodeURIComponent(session.id)}`
        );
        if (latest.status === 200 && latest.data?.upload) {
          offset = latest.data.upload.received;
          report(offset);
        } else if (latest.status === 404) {
          clearArchiveUploadSession();
          throw e;
        }
      } catch (statusErr) {
        if (statusErr === e) throw e;
      }
    }
  }
  if (archiveCancelled.value) throw new Error(t("已取消上传"));
  const complete = await xhrRequest<{ job: ArchiveUploadJob }>(
    "POST",
    `/api/v1/admin/games/upload/sessions/${encodeURIComponent(session.id)}/complete`
  );
  if (complete.status < 200 || complete.status >= 300 || !complete.data?.job) {
    if (complete.status >= 400 && complete.status < 500) clearArchiveUploadSession();
    throw new Error(xhrErrorMessage(complete.data, complete.status));
  }
  clearArchiveUploadSession();
  return complete.data;
}

async function pollArchiveJob(id: string) {
  try {
    const res = await api<{ job: ArchiveUploadJob | null }>(`/admin/games/upload/${encodeURIComponent(id)}`);
    const job = res.job;
    const current = archiveUpload.value;
    if (!job || !current) {
      stopArchivePolling();
      return;
    }
    if (job.status === "converting") {
      archiveUpload.value = { ...current, filename: job.filename, phase: "converting", job };
      return;
    }
    stopArchivePolling();
    const phase = job.status === "done" ? "done" : "failed";
    archiveUpload.value = { ...current, filename: job.filename, phase, job, error: job.error };
    if (phase === "done") {
      ElMessage.success(t("已上传并创建游戏：{name}", { name: job.game_name || job.filename }));
      await loadGames(true);
    } else {
      ElMessage.error(job.error || t("上传压缩包失败"));
    }
  } catch (e: any) {
    stopArchivePolling();
    const current = archiveUpload.value;
    if (current) archiveUpload.value = { ...current, phase: "failed", error: e?.message || t("上传压缩包失败") };
    ElMessage.error(e?.message || t("上传压缩包失败"));
  }
}

async function onGameArchiveSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  if (file.size > maxArchiveBytes.value) {
    const msg = t("上传文件过大");
    archiveUpload.value = { filename: file.name, phase: "failed", uploadPercent: 0, job: null, error: msg };
    ElMessage.error(msg);
    return;
  }
  stopArchivePolling();
  archiveCancelled.value = false;
  archiveUpload.value = { filename: file.name, phase: "hashing", uploadPercent: 0, job: null };
  try {
    const checksum = await sha256Blob(file);
    if (archiveCancelled.value) {
      archiveUpload.value = null;
      return;
    }
    archiveUpload.value = { filename: file.name, phase: "uploading", uploadPercent: 0, job: null };
    const res = await uploadArchiveResumable(
      file,
      checksum,
      (pct) => {
        const cur = archiveUpload.value;
        if (cur && cur.phase === "uploading") archiveUpload.value = { ...cur, uploadPercent: pct };
      },
      (id) => {
        const cur = archiveUpload.value;
        if (cur && cur.phase === "uploading") archiveUpload.value = { ...cur, sessionId: id };
      }
    );
    if (archiveCancelled.value) return;
    archiveUpload.value = { filename: res.job.filename, phase: "converting", uploadPercent: 100, job: res.job };
    startArchivePolling(res.job.id);
    void pollArchiveJob(res.job.id);
  } catch (e: any) {
    if (archiveCancelled.value) {
      archiveUpload.value = null;
      return;
    }
    const msg = e?.message || t("上传压缩包失败");
    archiveUpload.value = { filename: file.name, phase: "failed", uploadPercent: 0, job: null, error: msg };
    ElMessage.error(msg);
  }
}

async function cancelArchiveUpload() {
  const cur = archiveUpload.value;
  if (!cur || (cur.phase !== "uploading" && cur.phase !== "hashing")) return;
  archiveCancelled.value = true;
  clearArchiveUploadSession();
  archiveUpload.value = null;
  if (cur.sessionId) {
    try {
      await xhrRequest("DELETE", `/api/v1/admin/games/upload/sessions/${encodeURIComponent(cur.sessionId)}`);
    } catch {
      /* the session also expires automatically */
    }
  }
}

onUnmounted(stopArchivePolling);

const restoreInput = ref<HTMLInputElement | null>(null);
const restoring = ref(false);

function pickRestoreBackup() {
  restoreInput.value?.click();
}

async function onRestoreFileSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  input.value = "";
  if (!files.length) return;
  const file = files[0];
  try {
    await ElMessageBox.confirm(
      t(
        "确定从备份文件“{name}”恢复数据库吗？当前全部账号、游戏、存档、快照与设置都会被备份内容替换；恢复完成后所有会话会被注销，需要重新登录。",
        { name: file.name }
      ),
      t("从备份恢复数据库"),
      { type: "warning", confirmButtonText: t("恢复数据库"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  restoring.value = true;
  try {
    await api("/admin/restore", { method: "POST", body: file, headers: { "Content-Type": "application/octet-stream" } });
    ElMessage.success(t("数据库已恢复，请重新登录"));
    window.setTimeout(() => {
      window.location.href = "/login";
    }, 700);
  } catch (e: any) {
    ElMessage.error(e?.message || t("恢复备份失败"));
  } finally {
    restoring.value = false;
  }
}
</script>

<template>
  <div class="page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · GAMES</p>
        <h1>{{ t("游戏管理") }}</h1>
        <p class="sub">
          {{
            t("扫描服务器上的 RPG Maker MV / MZ 游戏目录或 .rmopk / .tar / .zip / .7z 压缩包并原地只读登记；原始游戏目录不会被复制或修改。")
          }}
        </p>
      </div>
      <div class="backup-actions">
        <el-button class="backup-btn" :title="t('下载包含全部账号、游戏、存档、历史版本与快照的 SQLite 在线备份')" @click="downloadBackup">
          <el-icon><Download /></el-icon>
          <span>{{ t("下载数据库备份") }}</span>
        </el-button>
        <el-button :loading="restoring" :title="t('上传 SQLite 备份文件并恢复数据库')" @click="pickRestoreBackup">
          <el-icon><Upload /></el-icon>
          <span>{{ t("从备份恢复") }}</span>
        </el-button>
        <input
          ref="restoreInput"
          type="file"
          accept=".db,.enc,application/octet-stream"
          style="display: none"
          @change="onRestoreFileSelected"
        />
        <el-button :loading="archiveBusy" :title="t('上传 zip / 7z 等游戏压缩包，转换为 .rmopk 并登记为游戏')" @click="pickGameArchive">
          <el-icon><Upload /></el-icon>
          <span>{{ t("上传压缩包创建游戏") }}</span>
        </el-button>
        <input
          ref="archiveInput"
          type="file"
          accept=".zip,.7z,.tar,.tar.gz,.tgz,.tar.zst,.tzst,.tar.bz2,.tbz2"
          style="display: none"
          @change="onGameArchiveSelected"
        />
      </div>
    </div>

    <section class="panel scan-panel">
      <div class="panel-title">
        <span class="title-icon"
          ><el-icon><FolderOpened /></el-icon
        ></span>
        <div>
          <h2>{{ t("扫描并登记游戏") }}</h2>
          <p>
            {{
              scanSource === "s3"
                ? t("输入桶内前缀（最多向下查找两层）；只登记对象位置，不复制对象。")
                : scanSource === "smb"
                  ? t("输入 SMB / UNC 共享路径或已挂载的共享目录（最多向下查找两层）。")
                  : t("输入服务器上的目录路径（最多向下查找两层）。也可以直接点击已配置的游戏库根目录。")
            }}
          </p>
        </div>
      </div>

      <div class="scan-source-row">
        <el-radio-group v-model="scanSource" size="default">
          <el-radio-button value="local">{{ t("本地目录") }}</el-radio-button>
          <el-radio-button value="smb">{{ t("SMB 网络共享") }}</el-radio-button>
          <el-radio-button value="s3">{{ t("对象存储") }}</el-radio-button>
        </el-radio-group>
        <span v-if="scanSource === 's3'" class="scan-source-note">
          <template v-if="currentS3">
            {{ t("桶") }} <code>{{ currentS3.bucket }}</code>
            <template v-if="currentS3.prefix">
              · {{ t("前缀范围") }} <code>{{ currentS3.prefix }}</code></template
            >
          </template>
          <template v-else>{{ t("对象存储未配置，请设置 RMO_S3_* 环境变量或 -s3-* 参数。") }}</template>
        </span>
        <span v-else-if="scanSource === 'smb'" class="scan-source-note">
          <template v-if="currentSmb">
            {{ t("SMB 后端") }} <code>{{ currentSmb.name }}</code> · {{ currentSmb.host }}:/{{ currentSmb.share }}
          </template>
          <template v-else>{{ t("SMB 共享由操作系统挂载和认证；Windows 可直接填写 UNC 路径，Linux / macOS 请先挂载共享目录。") }}</template>
        </span>
      </div>

      <div v-if="scanSource === 's3' && s3Options.length > 1" class="scan-backend-row">
        <span class="chips-label">{{ t("存储后端") }}</span>
        <el-select :model-value="currentS3?.id" size="default" style="min-width: 240px" @change="onS3BackendChange">
          <el-option v-for="opt in s3Options" :key="opt.id" :label="opt.name" :value="opt.id" />
        </el-select>
      </div>
      <div v-else-if="scanSource === 'smb' && smbOptions.length" class="scan-backend-row">
        <span class="chips-label">{{ t("SMB 存储后端") }}</span>
        <el-select :model-value="currentSmb?.id" size="default" style="min-width: 240px" @change="onSmbBackendChange">
          <el-option v-for="opt in smbOptions" :key="opt.id" :label="opt.name" :value="opt.id" />
        </el-select>
      </div>
      <div v-else-if="scanSource === 'local' && localOptions.length" class="scan-backend-row">
        <span class="chips-label">{{ t("本地存储后端") }}</span>
        <el-select :model-value="currentLocal?.id || 0" size="default" style="min-width: 240px" @change="onLocalBackendChange">
          <el-option :label="t('不指定（直接输入服务器路径）')" :value="0" />
          <el-option v-for="opt in localOptions" :key="opt.id" :label="`${opt.name} · ${opt.root_path || ''}`" :value="opt.id" />
        </el-select>
      </div>

      <div v-if="(scanSource === 'local' || (scanSource === 'smb' && !currentSmb)) && info?.library_roots?.length" class="root-chips">
        <span class="chips-label">{{ t("已配置根目录") }}</span>
        <button
          v-for="r in info.library_roots"
          :key="r"
          class="root-chip"
          :class="{ active: scanPath === r }"
          :aria-pressed="scanPath === r"
          @click="useRoot(r)"
        >
          {{ r }}
        </button>
      </div>

      <div class="scan-row">
        <el-input
          v-if="scanSource === 's3'"
          v-model="s3ScanPrefix"
          size="large"
          clearable
          :placeholder="t('例如 rmo/games（留空使用配置前缀）')"
          @keyup.enter="scan()"
        >
          <template #prefix
            ><el-icon><Search /></el-icon
          ></template>
        </el-input>
        <el-input v-else v-model="scanPath" size="large" clearable :placeholder="scanInputPlaceholder()" @keyup.enter="scan()">
          <template #prefix
            ><el-icon><Search /></el-icon
          ></template>
        </el-input>
        <el-button size="large" :disabled="!canBrowse" :title="browseHint" :aria-label="t('浏览目录')" @click="openBrowser">
          <el-icon><FolderOpened /></el-icon>
          <span>{{ t("浏览目录") }}</span>
        </el-button>
        <el-button type="primary" size="large" :loading="scanning" :disabled="scanSource === 's3' && !currentS3" @click="scan()">
          <el-icon><Search /></el-icon>
          <span>{{ scanSource === "s3" ? t("扫描对象存储") : scanSource === "smb" ? t("扫描共享") : t("扫描目录") }}</span>
        </el-button>
      </div>
      <p v-if="scanSource === 's3'" class="hint">
        {{ t("配置项") }} <code>RMO_S3_ENDPOINT</code> / <code>RMO_S3_BUCKET</code> / <code>RMO_S3_PREFIX</code>
        {{ t("用于限定对象存储范围；密钥只通过运行时环境变量或启动参数提供，不会返回给管理端。") }}
        {{ t("也可以在“存储后端”页面在线添加多个对象存储或 SMB 共享。") }}
      </p>
      <p v-else-if="scanSource === 'smb'" class="hint">
        <template v-if="currentSmb">
          {{ t("使用“存储后端”页面配置的 SMB 共享；扫描只会读取少量元数据，不会修改共享中的文件。") }}
        </template>
        <template v-else>
          {{ t("SMB 共享使用系统已挂载的连接，无需在此填写账号密码；扫描只读取少量元数据，不会修改共享中的文件。") }}
          <code>RMO_LIBRARY_ROOTS</code> / <code>-library-roots</code> {{ t("也可以预设常用的共享根目录。") }}
        </template>
      </p>
      <p v-else class="hint">
        {{ t("配置项") }} <code>RMO_LIBRARY_ROOTS</code> {{ t("或") }} <code>-library-roots</code>
        {{ t("可以预设常用根目录（用分号分隔）。扫描只读取少量元数据，不会哈希或遍历全部资源文件。") }}
        <template v-if="info">
          {{ t("当前游戏路由：") }}
          <template v-if="info.game_routing !== 'path'"
            >{{ t("子域") }} <code>.{{ info.game_domain }}</code></template
          >
          <template v-if="info.game_routing === 'both'"> / </template>
          <template v-if="info.game_routing !== 'host'"
            >{{ t("路径") }} <code>{{ info.game_path_prefix || "/play" }}/&lt;key&gt;/</code></template
          >
          {{ t("，单存档上限：") }}<code>{{ info.max_save_mb }} MB</code>。
        </template>
      </p>
    </section>

    <section v-if="archiveUpload" class="panel archive-upload-panel">
      <div class="archive-upload-head">
        <div>
          <strong>{{ archiveUpload.filename }}</strong>
          <span class="archive-phase">{{ archivePhaseLabel(archiveUpload.phase) }}</span>
        </div>
        <el-button v-if="archiveUpload.phase === 'uploading'" link type="danger" @click="cancelArchiveUpload">{{
          t("取消上传")
        }}</el-button>
        <el-button v-else-if="!archiveBusy" link type="primary" @click="archiveUpload = null">{{ t("关闭") }}</el-button>
      </div>
      <el-progress
        :percentage="archivePercent"
        :status="archiveProgressStatus"
        :indeterminate="archiveUpload.phase === 'converting' || archiveUpload.phase === 'hashing'"
        :show-text="archiveUpload.phase !== 'converting' && archiveUpload.phase !== 'hashing'"
      />
      <p v-if="archiveUpload.phase === 'converting'" class="hint">
        {{
          t("正在转换：已处理 {n} 个文件（{size}）", {
            n: archiveUpload.job?.processed_files || 0,
            size: formatBytes(archiveUpload.job?.processed_bytes || 0),
          })
        }}
      </p>
      <p v-else-if="archiveUpload.phase === 'uploading'" class="hint">{{ t("正在上传压缩包…") }}</p>
      <p v-else-if="archiveUpload.phase === 'hashing'" class="hint">{{ t("正在计算文件校验和…") }}</p>
      <p v-else-if="archiveUpload.phase === 'failed'" class="upload-error">
        {{ archiveUpload.error || archiveUpload.job?.error || t("上传压缩包失败") }}
      </p>
    </section>

    <transition name="page">
      <section v-if="scanningDone" class="panel candidates-panel">
        <div class="section-head">
          <div>
            <h2>
              {{ t("扫描结果") }} <em>{{ candidates.length }}</em>
            </h2>
            <p>{{ t("检测到的游戏如下。已登记的游戏会自动跳过；取消勾选即可不添加。") }}</p>
          </div>
          <div class="section-actions" v-if="candidates.length">
            <el-button size="small" @click="toggleAll" :disabled="!addable.length">{{
              allSelected ? t("取消全选") : t("全选可添加")
            }}</el-button>
            <el-button type="primary" :loading="adding" :disabled="!selected.length" @click="addSelected">
              <el-icon><Plus /></el-icon>
              <span>{{ t("登记所选") }}（{{ selected.length }}）</span>
            </el-button>
          </div>
        </div>

        <el-alert v-if="resultNote" :title="resultNote" type="success" :closable="false" show-icon class="result-note" />

        <el-table v-if="candidates.length" :data="candidates" style="width: 100%">
          <el-table-column width="50">
            <template #default="{ row }">
              <el-checkbox :model-value="selected.includes(row.path)" :disabled="row.already" @change="toggleSelect(row.path)" />
            </template>
          </el-table-column>
          <el-table-column :label="t('游戏')" min-width="230">
            <template #default="{ row }">
              <div class="cand-name">{{ row.name }}</div>
              <div class="cand-dir">{{ row.directory }}</div>
            </template>
          </el-table-column>
          <el-table-column :label="t('引擎')" width="86">
            <template #default="{ row }"
              ><span class="engine-badge" :class="row.engine">{{ row.engine.toUpperCase() }}</span></template
            >
          </el-table-column>
          <el-table-column :label="t('来源')" width="92">
            <template #default="{ row }">
              <span
                class="storage-pill"
                :class="{
                  s3: row.storage_kind === 's3',
                  pack:
                    row.storage_kind === 'pack' || row.storage_kind === 'tar' || row.storage_kind === 'zip' || row.storage_kind === '7z',
                  smb: row.storage_kind === 'smb' || (row.storage_kind === 'local' && looksLikeSMBPath(row.path)),
                }"
                >{{
                  row.storage_kind === "s3"
                    ? "S3"
                    : row.storage_kind === "pack"
                      ? t("压缩包")
                      : row.storage_kind === "tar"
                        ? t("TAR 压缩包")
                        : row.storage_kind === "zip"
                          ? t("ZIP 压缩包")
                          : row.storage_kind === "7z"
                            ? t("7Z 压缩包")
                            : row.storage_kind === "smb" || (row.storage_kind === "local" && looksLikeSMBPath(row.path))
                              ? "SMB"
                              : t("本地")
                }}</span
              >
            </template>
          </el-table-column>
          <el-table-column :label="t('版本')" width="90">
            <template #default="{ row }">v{{ row.version }}</template>
          </el-table-column>
          <el-table-column :label="lastScanSource === 's3' ? t('对象路径') : t('服务器路径')" min-width="260">
            <template #default="{ row }"
              ><span class="mono path-text">{{ row.path }}</span></template
            >
          </el-table-column>
          <el-table-column :label="t('状态')" width="100">
            <template #default="{ row }">
              <span v-if="row.already" class="state-tag added">{{ t("已登记") }}</span>
              <span v-else class="state-tag ready">{{ t("可添加") }}</span>
            </template>
          </el-table-column>
        </el-table>
        <div v-else class="state-box compact">
          <span class="state-icon"
            ><el-icon><FolderOpened /></el-icon
          ></span>
          <div class="state-title">{{ t("没有检测到 RPG Maker MV / MZ 游戏") }}</div>
          <p class="state-desc">
            {{
              t("请确认目录中包含 {mv}（MV）或 {mz}（MZ），且存在 {index}。", {
                mv: "www/js/rpg_core.js",
                mz: "js/rmmz_core.js",
                index: "index.html",
              })
            }}
          </p>
        </div>
      </section>
    </transition>

    <StorageBrowserDialog
      v-model="browserVisible"
      :source="scanSource"
      :backend-id="browserBackendId"
      :initial-path="browserInitialPath"
      @select="onBrowserSelect"
    />

    <section class="panel games-panel">
      <div class="section-head">
        <div>
          <h2>
            {{ t("已登记游戏") }} <em>{{ games.length }}</em>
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
          <el-radio-group v-model="accessFilter" size="small">
            <el-radio-button value="all">{{ t("全部") }} ({{ games.length }})</el-radio-button>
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
          <el-button :loading="loadingGames" @click="loadGames()">
            <el-icon><Refresh /></el-icon>
            <span>{{ t("刷新") }}</span>
          </el-button>
        </div>
      </div>

      <el-table
        v-if="filteredGames.length"
        :data="filteredGames"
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
                        row.storage_kind === 'pack' ||
                        row.storage_kind === 'tar' ||
                        row.storage_kind === 'zip' ||
                        row.storage_kind === '7z',
                      smb: row.smb,
                    }"
                    >{{
                      row.storage_kind === "s3"
                        ? "S3"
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
              @change="(v: string | number | boolean) => toggleEnabled(row, Boolean(v))"
            />
          </template>
        </el-table-column>
        <el-table-column :label="t('操作')" width="340" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="router.push(`/games/${row.id}`)">
              <el-icon><VideoPlay /></el-icon>{{ t("详情") }}
            </el-button>
            <el-button
              link
              :type="row.access_mode === 'restricted' ? 'success' : 'warning'"
              :loading="busyId === row.id"
              @click="toggleAccess(row)"
            >
              {{ row.access_mode === "restricted" ? t("设为公开") : t("设为受限") }}
            </el-button>
            <el-button link type="primary" :loading="busyId === row.id" @click="refreshGame(row)">{{ t("刷新信息") }}</el-button>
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
      <div v-else-if="games.length" class="state-box compact">
        <span class="state-icon"
          ><el-icon><Monitor /></el-icon
        ></span>
        <div class="state-title">{{ t("没有符合筛选条件的游戏") }}</div>
        <p class="state-desc">{{ t("试试切换访问权限筛选。") }}</p>
        <div class="state-actions">
          <el-button @click="accessFilter = 'all'">{{ t("显示全部") }}</el-button>
        </div>
      </div>
      <div v-else class="state-box compact">
        <span class="state-icon"
          ><el-icon><Monitor /></el-icon
        ></span>
        <div class="state-title">{{ t("还没有登记任何游戏") }}</div>
        <p class="state-desc">{{ t("在上方输入游戏所在目录并扫描，勾选检测到的游戏后点击“登记所选”。") }}</p>
      </div>
    </section>

    <el-dialog v-model="batchVisible" :title="t('批量编辑游戏')" width="min(520px, 94vw)">
      <p class="batch-tip">{{ t("将对选中的 {n} 个游戏应用以下修改。", { n: selectedGameIds.length }) }}</p>
      <el-form label-position="top">
        <el-form-item :label="t('启用状态')">
          <el-radio-group v-model="batchForm.enabledMode">
            <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
            <el-radio-button value="enable">{{ t("启用") }}</el-radio-button>
            <el-radio-button value="disable">{{ t("停用") }}</el-radio-button>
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
      </el-form>
      <template #footer>
        <el-button @click="batchVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="batchSaving" @click="submitBatch">{{ t("应用修改") }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.games-head-actions {
  justify-content: flex-end;
}
.batch-tip {
  margin: 0 0 12px;
  color: var(--muted);
}
section {
  margin-bottom: 18px;
}
.scan-panel,
.candidates-panel,
.games-panel {
  padding: 22px 24px 24px;
}
.archive-upload-panel {
  padding: 18px 24px 20px;
}
.archive-upload-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 10px;
}
.archive-upload-head > div {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  min-width: 0;
}
.archive-upload-head strong {
  overflow-wrap: anywhere;
}
.archive-phase {
  color: var(--muted);
  font-size: 12px;
}
.upload-error {
  margin: 10px 0 0;
  color: var(--danger-text);
  font-size: 13px;
  overflow-wrap: anywhere;
}
.panel-title {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  margin-bottom: 16px;
}
.title-icon {
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  flex: none;
  border-radius: 11px;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
  font-size: 18px;
}
.panel-title h2 {
  margin: 0;
  font-size: 17px;
}
.panel-title p {
  margin: 5px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
}
.scan-source-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  margin-bottom: 12px;
}
.scan-source-note {
  color: var(--faint);
  font-size: 12px;
  line-height: 1.6;
}
.scan-source-note code {
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--surface-4);
  font-family: ui-monospace, Consolas, monospace;
  font-size: 11.5px;
  color: var(--muted-strong);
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
.storage-pill.smb {
  color: var(--warn-text);
  border-color: var(--warn-border);
  background: var(--warn-soft);
}
.storage-pill.inline {
  margin-left: 5px;
}
.root-chips {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 7px;
  margin-bottom: 12px;
}
.chips-label {
  color: var(--faint);
  font-size: 12px;
  margin-right: 2px;
}
.root-chip {
  max-width: 100%;
  padding: 5px 10px;
  border-radius: 8px;
  border: 1px solid var(--line);
  background: var(--surface-2);
  color: var(--muted);
  font: 500 12px var(--font);
  cursor: pointer;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  transition: all 0.15s ease;
}
.root-chip:hover,
.root-chip.active {
  color: var(--accent-contrast);
  border-color: var(--accent-border);
  background: var(--accent-tint);
}
.scan-row {
  display: flex;
  gap: 10px;
  align-items: center;
}
.scan-row :deep(.el-input__wrapper) {
  background: var(--surface-input);
  border-radius: 11px;
}
.scan-row .el-button {
  height: 40px;
  border-radius: 11px;
  padding: 0 18px;
}
.hint {
  margin: 12px 0 0;
  color: var(--faint);
  font-size: 12px;
  line-height: 1.7;
}
.hint code,
.empty-box code {
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--surface-4);
  font-family: ui-monospace, Consolas, monospace;
  font-size: 11.5px;
  color: var(--muted-strong);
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
.section-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.result-note {
  margin-bottom: 12px;
}
.cand-name {
  font-weight: 600;
}
.cand-dir {
  color: var(--faint);
  font-size: 11.5px;
  margin-top: 2px;
}
.path-text {
  color: var(--muted);
  font-size: 12px;
  word-break: break-all;
}
.state-tag {
  display: inline-flex;
  padding: 2px 8px;
  border-radius: 99px;
  font-size: 11.5px;
  font-weight: 600;
}
.state-tag.added {
  color: var(--success-text);
  background: var(--success-soft);
  border: 1px solid var(--success-border);
}
.state-tag.ready {
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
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
  background: linear-gradient(135deg, #4b3f8f, #22274d);
  color: rgba(255, 255, 255, 0.9);
  font-weight: 800;
  font-size: 15px;
}
.mini-cover.v0 {
  background: linear-gradient(135deg, #4b3f8f, #22274d);
}
.mini-cover.v1 {
  background: linear-gradient(135deg, #215c5c, #182b3c);
}
.mini-cover.v2 {
  background: linear-gradient(135deg, #7a4532, #2e2230);
}
.mini-cover.v3 {
  background: linear-gradient(135deg, #3c4f86, #1c2546);
}
.mini-cover.v4 {
  background: linear-gradient(135deg, #6b3466, #251d40);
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
.empty-box.small {
  padding: 36px 18px;
}
.empty-box p {
  margin: 0;
  max-width: 520px;
  line-height: 1.7;
  font-size: 13px;
}

@media (max-width: 620px) {
  .scan-row {
    flex-direction: column;
    align-items: stretch;
  }
  .scan-panel,
  .candidates-panel,
  .games-panel,
  .archive-upload-panel {
    padding: 18px 16px;
  }
}
.backup-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
</style>
