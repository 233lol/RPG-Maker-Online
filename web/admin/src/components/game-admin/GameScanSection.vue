<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { Search, Plus, FolderOpened } from "@element-plus/icons-vue";
import { api } from "../../api";
import { loadStorageBackends } from "../../admin_cache";
import { backoffPollDelay, documentHidden, waitForVisiblePollDelay } from "../../admin_poll";
import type { AdminInfo, Candidate, GameScanJob, GameScanMissing, StorageBackendView } from "../../types";
import { t } from "../../i18n";
import StorageBrowserDialog from "../StorageBrowserDialog.vue";

const props = defineProps<{ info: AdminInfo | null }>();
const emit = defineEmits<{ (e: "registered"): void }>();

const scanPath = ref("");
const scanSource = ref<"local" | "smb" | "s3" | "remote">("local");
const s3ScanPrefix = ref("");
const lastScanSource = ref<"local" | "smb" | "s3" | "remote">("local");
const backends = ref<StorageBackendView[]>([]);
const s3BackendId = ref(0);
const smbBackendId = ref(0);
const localBackendId = ref(0);
const remoteBackendId = ref(0);
const browserVisible = ref(false);
const browserInitialPath = ref("");
const scanning = ref(false);
const scanningDone = ref(false);
const candidates = ref<Candidate[]>([]);
const missingGames = ref<GameScanMissing[]>([]);
const scanProgress = ref<{ scanned: number; found: number } | null>(null);
const activeScanId = ref<string | null>(null);
const cancelingScan = ref(false);
const selected = ref<string[]>([]);
const adding = ref(false);
const resultNote = ref("");
const scanHistory = ref<GameScanJob[]>([]);
const compareBaseId = ref("");
const compareTargetId = ref("");
const compareOpen = ref(false);
const excludeText = ref("");
let loadedExcludeText = "";
// Incremented whenever a scan starts, finishes or is cancelled so stale
// polling responses are ignored.
let scanSeq = 0;
watch(
  () => props.info,
  (value) => {
    if (!value) return;
    if (!scanPath.value && value.library_roots?.length) scanPath.value = value.library_roots[0];
    if (!s3ScanPrefix.value && value.s3_prefix) s3ScanPrefix.value = value.s3_prefix;
  },
  { immediate: true }
);

function parsedExcludeRules(): string[] {
  return excludeText.value
    .split(/[,，\n]/)
    .map((s) => s.trim())
    .filter(Boolean);
}

async function loadScanHistory() {
  try {
    const res = await api<{ jobs: GameScanJob[] }>("/admin/scan/jobs");
    const jobs = (res.jobs || []).slice(0, 12);
    scanHistory.value = jobs;
    if (jobs.length >= 2) {
      if (!jobs.some((j) => j.id === compareTargetId.value)) compareTargetId.value = jobs[0].id;
      if (!jobs.some((j) => j.id === compareBaseId.value) || compareBaseId.value === compareTargetId.value) {
        const base = jobs.find((j) => j.id !== compareTargetId.value);
        if (base) compareBaseId.value = base.id;
      }
    } else {
      compareTargetId.value = jobs[0]?.id || "";
      compareBaseId.value = "";
    }
  } catch {
    /* ignore: older servers may not expose job history */
  }
}

function scanStatusLabel(status: string): string {
  if (status === "done") return t("已完成");
  if (status === "failed") return t("失败");
  if (status === "canceled") return t("已取消");
  if (status === "running") return t("扫描中");
  return status;
}

function scanDuration(job: GameScanJob): string {
  if (!job.finished_at || !job.started_at) return "—";
  const ms = Math.max(0, job.finished_at - job.started_at);
  if (ms < 1000) return `${ms} ms`;
  const secs = ms / 1000;
  if (secs < 60) return t("{n} 秒", { n: secs < 10 ? secs.toFixed(1) : Math.round(secs) });
  const m = Math.floor(secs / 60);
  const s = Math.round(secs % 60);
  return t("{m} 分 {s} 秒", { m, s });
}

function historyJobLabel(job: GameScanJob): string {
  const where = job.path || job.prefix || job.source || "scan";
  return `${formatHistoryTime(job.started_at)} · ${where} · ${scanStatusLabel(job.status)}`;
}

function formatHistoryTime(tsSec: number): string {
  if (!tsSec) return "—";
  const d = new Date(tsSec * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getMonth() + 1}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

const compareBase = computed(() => scanHistory.value.find((j) => j.id === compareBaseId.value) || null);
const compareTarget = computed(() => scanHistory.value.find((j) => j.id === compareTargetId.value) || null);
const scanDiff = computed(() => {
  const base = compareBase.value;
  const target = compareTarget.value;
  const empty = {
    added: [] as Candidate[],
    removed: [] as Candidate[],
    changed: [] as { before: Candidate; after: Candidate }[],
    newMissing: [] as GameScanMissing[],
    resolvedMissing: [] as GameScanMissing[],
  };
  if (!base || !target) return empty;
  const baseByPath = new Map((base.candidates || []).map((c) => [c.path, c]));
  const targetByPath = new Map((target.candidates || []).map((c) => [c.path, c]));
  const sig = (c: Candidate) => [c.name, c.engine, c.version, c.already ? 1 : 0, c.changed ? 1 : 0, c.duplicate_name || ""].join("|");
  for (const [path, c] of targetByPath) {
    const prev = baseByPath.get(path);
    if (!prev) empty.added.push(c);
    else if (sig(prev) !== sig(c)) empty.changed.push({ before: prev, after: c });
  }
  for (const [path, c] of baseByPath) if (!targetByPath.has(path)) empty.removed.push(c);
  const baseMissing = new Set((base.missing || []).map((m) => m.id));
  const targetMissing = new Set((target.missing || []).map((m) => m.id));
  empty.newMissing = (target.missing || []).filter((m) => !baseMissing.has(m.id));
  empty.resolvedMissing = (base.missing || []).filter((m) => !targetMissing.has(m.id));
  return empty;
});

function openCompare() {
  if (!compareBase.value || !compareTarget.value) return;
  if (compareBaseId.value === compareTargetId.value) {
    ElMessage.warning(t("请选择两次不同的扫描任务"));
    return;
  }
  compareOpen.value = true;
}

function applyOnlyNewCandidates() {
  if (!compareTarget.value) return;
  const added = scanDiff.value.added;
  candidates.value = added;
  missingGames.value = compareTarget.value.missing || [];
  selected.value = added.filter((c) => !c.already).map((c) => c.path);
  scanningDone.value = true;
  resultNote.value = t("仅显示与基准扫描相比新增的候选");
  compareOpen.value = false;
}

function openHistoryJob(job: GameScanJob) {
  candidates.value = job.candidates || [];
  missingGames.value = job.missing || [];
  selected.value = candidates.value.filter((c) => !c.already).map((c) => c.path);
  scanningDone.value = true;
  if (job.source) lastScanSource.value = job.source as "local" | "smb" | "s3" | "remote";
  resultNote.value = "";
}

async function loadScanRules() {
  try {
    const res = await api<{ exclude: string[] }>("/admin/scan/rules");
    excludeText.value = (res.exclude || []).join(", ");
    loadedExcludeText = excludeText.value;
  } catch {
    /* ignore: older servers may not expose scan rules */
  }
}

async function saveScanRulesIfChanged() {
  if (excludeText.value.trim() === loadedExcludeText.trim()) return;
  const res = await api<{ exclude: string[] }>("/admin/scan/rules", {
    method: "PUT",
    body: { exclude: parsedExcludeRules() },
  });
  excludeText.value = (res.exclude || []).join(", ");
  loadedExcludeText = excludeText.value;
}

async function ignoreCandidate(c: Candidate) {
  try {
    await api("/admin/scan/ignores", { method: "POST", body: { path: c.path } });
    candidates.value = candidates.value.filter((item) => item.path !== c.path);
    selected.value = selected.value.filter((p) => p !== c.path);
    ElMessage.success(t("已忽略该候选"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存扫描规则失败"));
  }
}

async function loadBackends() {
  try {
    const res = await loadStorageBackends();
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
  if (props.info?.s3_configured) {
    out.push({
      id: 0,
      name: t("默认对象存储（环境变量）"),
      bucket: props.info.s3_bucket || "",
      prefix: props.info.s3_prefix || "",
    });
  }
  for (const b of enabledBackends.value) {
    if (b.kind === "s3") out.push({ id: b.id, name: b.name, bucket: b.bucket || "", prefix: b.prefix || "" });
  }
  return out;
});
const smbOptions = computed(() => enabledBackends.value.filter((b) => b.kind === "smb"));
const localOptions = computed(() => enabledBackends.value.filter((b) => b.kind === "local"));
const remoteOptions = computed(() => enabledBackends.value.filter((b) => b.kind === "remote"));
const currentS3 = computed(() => s3Options.value.find((o) => o.id === s3BackendId.value) || s3Options.value[0] || null);
const currentSmb = computed(() => smbOptions.value.find((b) => b.id === smbBackendId.value) || smbOptions.value[0] || null);
const currentLocal = computed(() => localOptions.value.find((b) => b.id === localBackendId.value) || null);
const currentRemote = computed(() => remoteOptions.value.find((b) => b.id === remoteBackendId.value) || remoteOptions.value[0] || null);
const browserBackendId = computed(() => {
  if (scanSource.value === "s3") return currentS3.value?.id || 0;
  if (scanSource.value === "smb") return currentSmb.value?.id || 0;
  if (scanSource.value === "remote") return currentRemote.value?.id || 0;
  return currentLocal.value?.id || 0;
});
const canBrowse = computed(() => {
  if (scanSource.value === "s3") return !!currentS3.value;
  if (scanSource.value === "smb") return !!currentSmb.value || !!scanPath.value.trim();
  if (scanSource.value === "remote") return !!currentRemote.value;
  return true;
});
const browseHint = computed(() => {
  if (scanSource.value === "s3") return currentS3.value ? t("打开对象存储前缀浏览器") : t("对象存储未配置，无法浏览");
  if (scanSource.value === "smb" && !currentSmb.value) return t("指定 SMB 存储后端后可浏览共享目录，或直接输入路径");
  if (scanSource.value === "remote") return currentRemote.value ? t("打开远程存储节点目录浏览器") : t("指定远程存储节点后可浏览目录");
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

function onRemoteBackendChange(id: number) {
  remoteBackendId.value = id;
}

function canRescanLast(): boolean {
  if (lastScanSource.value === "s3") return !!currentS3.value;
  if (lastScanSource.value === "smb") return smbOptions.value.length > 0 || !!scanPath.value.trim();
  if (lastScanSource.value === "remote") return !!currentRemote.value;
  if (lastScanSource.value === "local" && currentLocal.value && !scanPath.value.trim()) return true;
  return !!scanPath.value.trim();
}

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
  if (scanSource.value === "remote")
    return currentRemote.value ? t("留空扫描该远程存储节点的根目录，或输入子目录") : t("例如 游戏目录（相对节点根目录）");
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
  } else if (source === "remote") {
    if (!currentRemote.value) {
      ElMessage.warning(t("远程存储节点未配置"));
      return;
    }
  } else if (!p && !currentLocal.value) {
    ElMessage.warning(t("请输入服务器上的游戏目录路径"));
    return;
  }
  scanning.value = true;
  if (!keepNote) resultNote.value = "";
  lastScanSource.value = source;
  const mySeq = ++scanSeq;
  try {
    let body: Record<string, unknown>;
    if (source === "s3") {
      body = { source: "s3", prefix: p };
      if (currentS3.value && currentS3.value.id > 0) body.backend_id = currentS3.value.id;
    } else if (source === "smb") {
      body = { source: "smb", path: p };
      if (currentSmb.value) body.backend_id = currentSmb.value.id;
    } else if (source === "remote") {
      body = { source: "remote", path: p, backend_id: currentRemote.value?.id || 0 };
    } else {
      body = { source, path: p };
      if (currentLocal.value) body.backend_id = currentLocal.value.id;
    }
    scanProgress.value = { scanned: 0, found: 0 };
    await saveScanRulesIfChanged();
    const started = await api<{ job: GameScanJob }>("/admin/scan/jobs", { method: "POST", body });
    let job = started.job;
    activeScanId.value = job.id;
    let pollAttempt = 0;
    while (job.status === "running") {
      if (mySeq !== scanSeq) return;
      scanProgress.value = { scanned: job.scanned || 0, found: job.found || 0 };
      await waitForVisiblePollDelay(backoffPollDelay(pollAttempt, 350, 2000));
      if (mySeq !== scanSeq) return;
      const polled = await api<{ job: GameScanJob }>(`/admin/scan/jobs/${encodeURIComponent(job.id)}`);
      job = polled.job;
      pollAttempt++;
    }
    if (mySeq !== scanSeq) return;
    activeScanId.value = null;
    scanProgress.value = null;
    if (job.status === "canceled") {
      ElMessage.warning(t("已取消扫描"));
      return;
    }
    if (job.status === "failed") {
      ElMessage.error(job.error || t("扫描失败"));
      return;
    }
    const found = job.candidates || [];
    candidates.value = found;
    missingGames.value = job.missing || [];
    selected.value = found.filter((c) => !c.already).map((c) => c.path);
    scanningDone.value = true;
    void loadScanHistory();
    if (showMessage) {
      if (found.length === 0)
        ElMessage.warning(
          source === "s3" ? t("该前缀下没有检测到 RPG Maker MV / MZ 游戏") : t("该目录下没有检测到 RPG Maker MV / MZ 游戏")
        );
      else
        ElMessage.success(
          t("找到 {total} 个游戏，其中 {addable} 个可以登记", {
            total: found.length,
            addable: found.filter((c) => !c.already).length,
          })
        );
    }
  } catch (e: any) {
    if (mySeq === scanSeq) {
      activeScanId.value = null;
      scanProgress.value = null;
      ElMessage.error(e?.message || t("扫描失败"));
    }
  } finally {
    if (mySeq === scanSeq) scanning.value = false;
  }
}

async function cancelScan() {
  const id = activeScanId.value;
  if (!id || cancelingScan.value) return;
  cancelingScan.value = true;
  try {
    await api(`/admin/scan/jobs/${encodeURIComponent(id)}`, { method: "DELETE" });
    scanSeq++;
    activeScanId.value = null;
    scanProgress.value = null;
    scanning.value = false;
    ElMessage.warning(t("已取消扫描"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("取消扫描失败"));
  } finally {
    cancelingScan.value = false;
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
    emit("registered");
    if (canRescanLast()) await scan(false, true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("登记失败"));
  } finally {
    adding.value = false;
  }
}

onMounted(() => {
  void loadBackends();
  void loadScanRules();
  void loadScanHistory();
});

onBeforeUnmount(() => {
  scanSeq++;
});

defineExpose({
  async rescanAfterRemove() {
    if (scanningDone.value && canRescanLast()) await scan(false);
  },
});
</script>

<template>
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
              : scanSource === "remote"
                ? t("输入存储节点根目录内的相对目录（最多向下查找两层）；只登记位置，不复制文件。")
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
        <el-radio-button value="remote">{{ t("远程存储节点") }}</el-radio-button>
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
      <span v-else-if="scanSource === 'remote'" class="scan-source-note">
        <template v-if="currentRemote">
          {{ t("存储节点") }} <code>{{ currentRemote.name }}</code> · {{ currentRemote.node_id }}
          <template v-if="currentRemote.root">
            · {{ t("根目录") }} <code>{{ currentRemote.root }}</code></template
          >
        </template>
        <template v-else>{{ t("请先在“存储后端”页面添加并启用远程存储节点。") }}</template>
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
    <div v-else-if="scanSource === 'remote' && remoteOptions.length" class="scan-backend-row">
      <span class="chips-label">{{ t("远程存储后端") }}</span>
      <el-select :model-value="currentRemote?.id" size="default" style="min-width: 240px" @change="onRemoteBackendChange">
        <el-option v-for="opt in remoteOptions" :key="opt.id" :label="opt.name" :value="opt.id" />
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
      <el-button
        type="primary"
        size="large"
        :loading="scanning"
        :disabled="(scanSource === 's3' && !currentS3) || (scanSource === 'remote' && !currentRemote)"
        @click="scan()"
      >
        <el-icon><Search /></el-icon>
        <span>{{
          scanSource === "s3"
            ? t("扫描对象存储")
            : scanSource === "remote"
              ? t("扫描远程节点")
              : scanSource === "smb"
                ? t("扫描共享")
                : t("扫描目录")
        }}</span>
      </el-button>
    </div>
    <div v-if="scanning" class="scan-progress" role="status" aria-live="polite">
      <span class="scan-progress-text">
        {{
          t("正在扫描… 已检查 {scanned} 项，发现 {found} 个游戏", {
            scanned: scanProgress?.scanned || 0,
            found: scanProgress?.found || 0,
          })
        }}
      </span>
      <el-button v-if="activeScanId" link type="danger" :loading="cancelingScan" @click="cancelScan">{{ t("取消扫描") }}</el-button>
    </div>
    <div class="scan-exclude-row">
      <span class="chips-label">{{ t("排除规则") }}</span>
      <el-input
        v-model="excludeText"
        size="small"
        clearable
        :placeholder="t('排除目录或路径前缀（逗号分隔），例如 node_modules, tools/test')"
      />
    </div>
    <div v-if="scanHistory.length" class="scan-history">
      <span class="chips-label">{{ t("最近扫描任务") }}</span>
      <div class="scan-history-list">
        <div v-for="job in scanHistory" :key="job.id" class="scan-history-item">
          <button class="root-chip" type="button" @click="openHistoryJob(job)">
            {{ job.path || job.prefix || job.source || "scan" }} · {{ scanStatusLabel(job.status) }} ·
            {{ t("找到 {n} 个", { n: job.found || 0 }) }} · {{ t("缺失 {n} 个", { n: (job.missing || []).length }) }} ·
            {{ scanDuration(job) }}
          </button>
          <span v-if="job.status === 'failed' && job.error" class="scan-history-error" :title="job.error">{{ job.error }}</span>
        </div>
      </div>
      <div v-if="scanHistory.length >= 2" class="scan-compare-row">
        <span class="chips-label">{{ t("对比两次扫描") }}</span>
        <el-select v-model="compareBaseId" size="small" class="scan-compare-select" :aria-label="t('基准扫描')">
          <el-option v-for="job in scanHistory" :key="job.id" :label="historyJobLabel(job)" :value="job.id" />
        </el-select>
        <span>→</span>
        <el-select v-model="compareTargetId" size="small" class="scan-compare-select" :aria-label="t('目标扫描')">
          <el-option v-for="job in scanHistory" :key="job.id" :label="historyJobLabel(job)" :value="job.id" />
        </el-select>
        <el-button size="small" @click="openCompare">{{ t("查看差异") }}</el-button>
      </div>
    </div>
    <p v-if="scanSource === 's3'" class="hint">
      {{ t("配置项") }} <code>RMO_S3_ENDPOINT</code> / <code>RMO_S3_BUCKET</code> / <code>RMO_S3_PREFIX</code>
      {{ t("用于限定对象存储范围；密钥只通过运行时环境变量或启动参数提供，不会返回给管理端。") }}
      {{ t("也可以在“存储后端”页面在线添加多个对象存储、SMB 共享或远程存储节点。") }}
    </p>
    <p v-else-if="scanSource === 'remote'" class="hint">
      <template v-if="currentRemote">
        {{ t("使用“存储后端”页面配置的远程存储节点；扫描只读取少量元数据，不会修改节点上的文件。") }}
      </template>
      <template v-else>{{ t("请先在“存储后端”页面添加并启用远程存储节点。") }}</template>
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

      <el-alert
        v-if="missingGames.length"
        type="warning"
        :closable="false"
        show-icon
        class="missing-alert"
        :title="t('以下 {n} 个已登记游戏的源在本次扫描范围内未找到，可能已被移动或删除：', { n: missingGames.length })"
      >
        <ul class="missing-list">
          <li v-for="m in missingGames" :key="m.id">
            <router-link :to="`/games/${m.id}`">{{ m.name }}</router-link>
            <span class="mono">{{ m.root_path || m.key }}</span>
          </li>
        </ul>
      </el-alert>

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
                pack: row.storage_kind === 'pack' || row.storage_kind === 'tar' || row.storage_kind === 'zip' || row.storage_kind === '7z',
                smb: row.storage_kind === 'smb' || (row.storage_kind === 'local' && looksLikeSMBPath(row.path)),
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
            <span v-if="row.already && row.changed" class="state-tag changed">{{ t("源已变化") }}</span>
            <span v-else-if="row.already" class="state-tag added">{{ t("已登记") }}</span>
            <span v-else-if="row.duplicate_name" class="state-tag changed" :title="row.duplicate_name">{{ t("重复内容") }}</span>
            <span v-else class="state-tag ready">{{ t("可添加") }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('操作')" width="80">
          <template #default="{ row }">
            <el-button link type="primary" @click="ignoreCandidate(row)">{{ t("忽略") }}</el-button>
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

  <el-dialog v-model="compareOpen" :title="t('扫描差异对比')" width="min(760px, 96vw)" append-to-body>
    <div class="compare-summary">
      <div>{{ t("基准扫描") }}：{{ compareBase ? historyJobLabel(compareBase) : "—" }}</div>
      <div>{{ t("目标扫描") }}：{{ compareTarget ? historyJobLabel(compareTarget) : "—" }}</div>
    </div>
    <div class="compare-grid">
      <div class="compare-col">
        <h4>{{ t("新增候选") }} ({{ scanDiff.added.length }})</h4>
        <ul>
          <li v-for="c in scanDiff.added.slice(0, 20)" :key="c.path">
            <strong>{{ c.name }}</strong>
            <span class="mono">{{ c.directory || c.path }}</span>
            <span v-if="c.duplicate_name" class="compare-tag">{{ t("重复内容") }}</span>
          </li>
          <li v-if="!scanDiff.added.length" class="compare-empty">{{ t("无") }}</li>
        </ul>
      </div>
      <div class="compare-col">
        <h4>{{ t("消失候选") }} ({{ scanDiff.removed.length }})</h4>
        <ul>
          <li v-for="c in scanDiff.removed.slice(0, 20)" :key="c.path">
            <strong>{{ c.name }}</strong>
            <span class="mono">{{ c.directory || c.path }}</span>
          </li>
          <li v-if="!scanDiff.removed.length" class="compare-empty">{{ t("无") }}</li>
        </ul>
      </div>
      <div class="compare-col">
        <h4>{{ t("变化候选") }} ({{ scanDiff.changed.length }})</h4>
        <ul>
          <li v-for="item in scanDiff.changed.slice(0, 20)" :key="item.after.path">
            <strong>{{ item.after.name }}</strong>
            <span class="mono">{{ item.before.version || "?" }} → {{ item.after.version || "?" }}</span>
            <span v-if="!item.before.already && item.after.already" class="compare-tag">{{ t("已登记") }}</span>
            <span v-else-if="item.after.changed" class="compare-tag">{{ t("源已变化") }}</span>
          </li>
          <li v-if="!scanDiff.changed.length" class="compare-empty">{{ t("无") }}</li>
        </ul>
      </div>
      <div class="compare-col">
        <h4>{{ t("缺失变化") }} (+{{ scanDiff.newMissing.length }} / -{{ scanDiff.resolvedMissing.length }})</h4>
        <ul>
          <li v-for="m in scanDiff.newMissing" :key="`n-${m.id}`">
            <strong>{{ m.name }}</strong> <span class="compare-tag">{{ t("新缺失") }}</span>
          </li>
          <li v-for="m in scanDiff.resolvedMissing" :key="`r-${m.id}`">
            <strong>{{ m.name }}</strong> <span class="compare-tag">{{ t("已恢复") }}</span>
          </li>
          <li v-if="!scanDiff.newMissing.length && !scanDiff.resolvedMissing.length" class="compare-empty">{{ t("无") }}</li>
        </ul>
      </div>
    </div>
    <template #footer>
      <el-button v-if="compareTarget" @click="applyOnlyNewCandidates">{{ t("仅查看新增候选") }}</el-button>
      <el-button @click="compareOpen = false">{{ t("关闭") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
section {
  margin-bottom: 18px;
}
.scan-panel,
.candidates-panel {
  padding: 22px 24px 24px;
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
.scan-history {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 7px;
  margin-top: 10px;
}
.scan-history-list {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
  flex: 1;
}
.scan-history-item {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.scan-history-error {
  color: var(--danger-text, #d9534f);
  font-size: 11.5px;
  max-width: 460px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.scan-compare-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  flex-basis: 100%;
  margin-top: 4px;
}
.scan-compare-select {
  width: min(240px, 100%);
}
.compare-summary {
  color: var(--muted);
  font-size: 12px;
  line-height: 1.8;
  margin-bottom: 12px;
}
.compare-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 12px;
}
.compare-col {
  border: 1px solid var(--line);
  border-radius: 9px;
  padding: 10px 12px;
  min-width: 0;
}
.compare-col h4 {
  margin: 0 0 8px;
  font-size: 13px;
}
.compare-col ul {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12px;
}
.compare-col li {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 8px;
  align-items: baseline;
  word-break: break-word;
}
.compare-tag {
  font-size: 10.5px;
  padding: 1px 6px;
  border-radius: 99px;
  background: var(--accent-soft);
  color: var(--tag-text);
}
.compare-empty {
  color: var(--faint);
}
.scan-exclude-row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 10px;
  max-width: 720px;
}
.scan-exclude-row .chips-label {
  flex: none;
  white-space: nowrap;
}
.scan-progress {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  margin-top: 10px;
  color: var(--muted);
  font-size: 12.5px;
}
.missing-alert {
  margin-bottom: 12px;
}
.missing-list {
  margin: 6px 0 0;
  padding-left: 18px;
  display: flex;
  flex-direction: column;
  gap: 3px;
  font-size: 12px;
  word-break: break-all;
}
.missing-list .mono {
  margin-left: 6px;
  color: var(--faint);
}
.state-tag.changed {
  color: var(--warn-text);
  background: var(--warn-soft);
  border-color: var(--warn-border);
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
.scan-backend-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 10px;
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
.hint code {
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
@media (max-width: 620px) {
  .scan-row {
    flex-direction: column;
    align-items: stretch;
  }
  .scan-panel,
  .candidates-panel {
    padding: 18px 16px;
  }
}
</style>
