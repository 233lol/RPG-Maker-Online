<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Download, Files, FolderOpened, Upload } from "@element-plus/icons-vue";
import { api } from "../../api";
import type {
  AdminInfo,
  GameDetail,
  GamePrimaryCacheStatus,
  GameSourceView,
  PackJob,
  S3UploadJob,
  StorageBackendView,
  StorageCheck,
} from "../../types";
import { t } from "../../i18n";
import { formatBytes, formatDateTime } from "../../format";
import { levelLabel } from "../../save_labels";
import StorageBrowserDialog from "../StorageBrowserDialog.vue";
import { useGameAdminAccess } from "../../composables/useGameAdminAccess";
import { loadAdminInfo, loadStorageBackends } from "../../admin_cache";
import { documentHidden } from "../../admin_poll";

const props = defineProps<{ id: number; detail: GameDetail }>();
const emit = defineEmits<{ (e: "changed"): void }>();

const importingLocal = ref(false);
const s3Configured = ref(false);
const s3Bucket = ref("");
const s3Prefix = ref("");
const backends = ref<StorageBackendView[]>([]);
const defaultStorageBackendId = ref(0);
const uploadBackendId = ref(0);
const uploadJob = ref<S3UploadJob | null>(null);
const uploadStarting = ref(false);
const uploadCanceling = ref(false);
const packJob = ref<PackJob | null>(null);
const packStarting = ref(false);
const packCanceling = ref(false);
const packCompress = ref<"auto" | "none" | "all">("auto");
const packChunkKB = ref(0);
const packLevel = ref(0);
const packDictLevel = ref(0);
const packMaxCompressMB = ref(0);
const packSourceId = ref(0);
const downloadVisible = ref(false);
const downloadFormat = ref<"zip" | "rmopk">("zip");
const downloadRawArchive = ref(false);
const downloadCompress = ref<"auto" | "none" | "all">("auto");
const downloadChunkKB = ref(0);
const downloadLevel = ref(0);
const downloadDictLevel = ref(0);
const downloadMaxCompressMB = ref(0);
const storageChecking = ref(false);
const storageCheck = ref<StorageCheck | null>(null);
const sources = ref<GameSourceView[]>([]);
const sourcesLoading = ref(false);
const sourceSaving = ref(false);
const addSourceVisible = ref(false);
const addSourceKind = ref("local");
const addSourceBackendId = ref(0);
const addSourcePath = ref("");
const addSourceLabel = ref("");
const sourceBrowserVisible = ref(false);
const sourceBrowserInitialPath = ref("");
const replacingContent = ref(false);
const replaceInput = ref<HTMLInputElement | null>(null);
const cacheStatus = ref<GamePrimaryCacheStatus | null>(null);
const cacheBusy = ref(false);
let uploadTimer: number | undefined;
let packTimer: number | undefined;
let adminUnmounted = false;
let uploadPollSeq = 0;
let uploadPollInFlight = false;
let packPollSeq = 0;
let packPollInFlight = false;

const storageKind = computed(() => props.detail.game.storage_kind || "local");
const isS3 = computed(() => storageKind.value === "s3");
const isSmb = computed(() => storageKind.value === "smb");
const isRemote = computed(() => storageKind.value === "remote");
const isPack = computed(() => storageKind.value === "pack");
const isTar = computed(() => storageKind.value === "tar");
const isZip = computed(() => storageKind.value === "zip");
const is7z = computed(() => storageKind.value === "7z");
const isZipOr7z = computed(() => isZip.value || is7z.value);
const isArchive = computed(() => isPack.value || isTar.value || isZipOr7z.value);
const isOnPrimary = computed(
  () => defaultStorageBackendId.value > 0 && (props.detail.game.storage_backend_id || 0) === defaultStorageBackendId.value
);
const isSmbLocal = computed(() => {
  const p = props.detail.game.root_path || "";
  return isSmb.value || (storageKind.value === "local" && /^[\\/]{2}/.test(p) && !/^[\\/]{2}[?.][\\/]/.test(p));
});
const packOnS3 = computed(() => isArchive.value && (props.detail.game.root_path || "").toLowerCase().startsWith("s3://"));
const packOnSMB = computed(() => isArchive.value && (props.detail.game.root_path || "").toLowerCase().startsWith("smb://"));
const packOnRemoteNode = computed(() => isArchive.value && (props.detail.game.root_path || "").toLowerCase().startsWith("remote://"));
const packOnRemote = computed(() => packOnS3.value || packOnSMB.value || packOnRemoteNode.value);
interface UploadBackendOption {
  id: number;
  kind: string;
  name: string;
  bucket: string;
  prefix: string;
  label: string;
}
const uploadBackends = computed<UploadBackendOption[]>(() => {
  const out: UploadBackendOption[] = [];
  if (s3Configured.value) {
    out.push({
      id: 0,
      kind: "s3",
      name: "default-s3",
      bucket: s3Bucket.value,
      prefix: s3Prefix.value,
      label: t("默认对象存储（环境变量）"),
    });
  }
  for (const b of backends.value) {
    if (!b.enabled || b.kind === "local" || b.kind === "remote") continue;
    out.push({
      id: b.id,
      kind: b.kind,
      name: b.name,
      bucket: b.bucket || "",
      prefix: b.prefix || "",
      label: `${b.name} · ${b.kind === "smb" ? t("SMB 共享") : t("对象存储")}`,
    });
  }
  return out;
});
const defaultPackBackend = computed(() => backends.value.find((b) => b.id === defaultStorageBackendId.value) || null);
const packTargetText = computed(() => (defaultPackBackend.value ? defaultPackBackend.value.name : t("保留在原存储位置")));
const selectedUploadBackend = computed(
  () => uploadBackends.value.find((b) => b.id === uploadBackendId.value) || uploadBackends.value[0] || null
);
const packSourceOptions = computed(() => sources.value.filter((s) => !s.active));
watch(
  packSourceOptions,
  (opts) => {
    if (opts.length && !opts.some((o) => o.id === packSourceId.value)) packSourceId.value = opts[0].id;
  },
  { immediate: true }
);
const canUpload = computed(() => uploadBackends.value.length > 0);
watch(
  uploadBackends,
  (opts) => {
    if (opts.length && !opts.some((o) => o.id === uploadBackendId.value)) uploadBackendId.value = opts[0].id;
  },
  { immediate: true }
);
const storageKindLabel = computed(() =>
  isS3.value
    ? t("对象存储")
    : isRemote.value
      ? t("远程存储节点")
      : isPack.value
        ? t("压缩包")
        : isTar.value
          ? t("TAR 压缩包")
          : isZip.value
            ? t("ZIP 压缩包")
            : is7z.value
              ? t("7Z 压缩包")
              : isSmbLocal.value
                ? t("SMB 网络共享")
                : t("本地目录")
);
const enabledBackends = computed(() => backends.value.filter((b) => b.enabled));
interface SourceBackendOption {
  id: number;
  kind: string;
  name: string;
  bucket: string;
  prefix: string;
  label: string;
}
const addSourceBackendOptions = computed<SourceBackendOption[]>(() => {
  const kind = addSourceKind.value;
  const out: SourceBackendOption[] = [];
  if (kind === "s3") {
    if (s3Configured.value) {
      out.push({
        id: 0,
        kind: "s3",
        name: "default-s3",
        bucket: s3Bucket.value,
        prefix: s3Prefix.value,
        label: t("默认对象存储（环境变量）"),
      });
    }
    for (const b of enabledBackends.value) {
      if (b.kind === "s3") out.push({ id: b.id, kind: "s3", name: b.name, bucket: b.bucket || "", prefix: b.prefix || "", label: b.name });
    }
    return out;
  }
  if (kind === "smb") {
    for (const b of enabledBackends.value) {
      if (b.kind === "smb") out.push({ id: b.id, kind: "smb", name: b.name, bucket: "", prefix: "", label: b.name });
    }
    return out;
  }
  if (kind === "remote") {
    for (const b of enabledBackends.value) {
      if (b.kind === "remote") out.push({ id: b.id, kind: "remote", name: b.name, bucket: "", prefix: "", label: b.name });
    }
    return out;
  }
  if (kind === "local") {
    out.push({ id: 0, kind: "local", name: "", bucket: "", prefix: "", label: t("不指定（直接输入服务器路径）") });
    for (const b of enabledBackends.value) {
      if (b.kind === "local") {
        out.push({
          id: b.id,
          kind: "local",
          name: b.name,
          bucket: "",
          prefix: "",
          label: `${b.name} · ${b.root_path || ""}`,
        });
      }
    }
    return out;
  }
  out.push({ id: 0, kind: "", name: "", bucket: "", prefix: "", label: t("不指定（直接输入服务器路径）") });
  for (const b of enabledBackends.value) {
    const kindText =
      b.kind === "smb" ? t("SMB 共享") : b.kind === "s3" ? t("对象存储") : b.kind === "remote" ? t("远程存储节点") : t("本地目录");
    out.push({ id: b.id, kind: b.kind, name: b.name, bucket: b.bucket || "", prefix: b.prefix || "", label: `${b.name} · ${kindText}` });
  }
  return out;
});
const selectedAddSourceBackend = computed(
  () => addSourceBackendOptions.value.find((o) => o.id === addSourceBackendId.value) || addSourceBackendOptions.value[0] || null
);
watch(
  addSourceBackendOptions,
  (opts) => {
    if (!opts.some((o) => o.id === addSourceBackendId.value)) addSourceBackendId.value = opts[0]?.id ?? 0;
  },
  { immediate: true }
);
watch(addSourceKind, () => {
  addSourcePath.value = "";
  addSourceBackendId.value = addSourceBackendOptions.value[0]?.id ?? 0;
});
const canBrowseAddSource = computed(() => {
  if (addSourceKind.value === "local") return true;
  if (addSourceKind.value === "s3") return !!selectedAddSourceBackend.value;
  if (addSourceKind.value === "smb" || addSourceKind.value === "remote") return (selectedAddSourceBackend.value?.id || 0) > 0;
  return false;
});
const sourceBrowserBackendId = computed(() => selectedAddSourceBackend.value?.id || 0);
const addSourcePlaceholder = computed(() => {
  switch (addSourceKind.value) {
    case "s3":
      return t("例如 s3://bucket/prefix");
    case "smb":
      return t("例如 smb://1/游戏目录");
    case "remote":
      return t("例如 remote://1/游戏目录");
    case "pack":
      return t("例如 /data/game.rmopk 或 s3://bucket/game.rmopk");
    case "tar":
      return t("例如 /data/game.tar 或 s3://bucket/game.tar");
    case "zip":
      return t("例如 /data/game.zip 或 s3://bucket/game.zip");
    case "7z":
      return t("例如 /data/game.7z 或 s3://bucket/game.7z");
    default:
      return t("例如 D:/Games 或 /srv/games");
  }
});
const addSourcePathHint = computed(() => {
  if (addSourceKind.value === "s3") return t("填写 s3://桶/前缀；如使用非默认对象存储后端请先选择对应后端。");
  if (addSourceKind.value === "smb") return t("填写 smb://后端 ID/共享内目录；或选择 SMB 后端后点击浏览目录。");
  if (addSourceKind.value === "remote") return t("填写 remote://后端 ID/节点内目录；或选择远程存储节点后点击浏览目录。");
  if (["pack", "tar", "zip", "7z"].includes(addSourceKind.value))
    return t("支持本地压缩包路径，或 s3:// / smb:// / remote:// 开头的远程压缩包地址。");
  return t("填写服务器上的游戏目录；如选择了本地存储后端，目录必须位于该后端根目录内。");
});
function packSourceOptionLabel(s: GameSourceView): string {
  const parts = [sourceKindLabel(s.storage_kind)];
  if (s.label) parts.push(s.label);
  if (s.backend_name) parts.push(s.backend_name);
  return `${parts.join(" · ")} — ${s.root_path}`;
}
function sourceKindLabel(kind: string): string {
  switch (kind) {
    case "s3":
      return t("对象存储");
    case "smb":
      return t("SMB 网络共享");
    case "remote":
      return t("远程存储节点");
    case "pack":
      return t("压缩包");
    case "tar":
      return t("TAR 压缩包");
    case "zip":
      return t("ZIP 压缩包");
    case "7z":
      return t("7Z 压缩包");
    default:
      return t("本地目录");
  }
}
const packActive = computed(() => packJob.value?.status === "running");
const packDone = computed(() => packJob.value?.status === "done");
const packFailed = computed(() => packJob.value?.status === "failed");
const packCanceled = computed(() => packJob.value?.status === "canceled");
const uploadActive = computed(() => uploadJob.value?.status === "running" || uploadJob.value?.status === "verifying");
const uploadCanceled = computed(() => uploadJob.value?.status === "canceled");
const uploadPercent = computed(() => {
  const j = uploadJob.value;
  if (!j || !j.total_files) return j?.status === "done" ? 100 : 0;
  return Math.min(100, Math.round((j.processed_files / j.total_files) * 100));
});
const targetUploadURL = computed(() => {
  const object = isPack.value
    ? `${props.detail.game.key}.rmopk`
    : isTar.value
      ? `${props.detail.game.key}.tar`
      : isZip.value
        ? `${props.detail.game.key}.zip`
        : is7z.value
          ? `${props.detail.game.key}.7z`
          : props.detail.game.key;
  const backend = selectedUploadBackend.value;
  if (backend && backend.kind === "smb") return `smb://${backend.name}/${object}`;
  const isCustomS3 = backend && backend.id > 0 && backend.kind === "s3";
  const bucket = isCustomS3 ? backend.bucket : s3Bucket.value;
  const basePrefix = isCustomS3 ? backend.prefix : s3Prefix.value;
  const prefix = [basePrefix.replace(/^\/+|\/+$/g, ""), object].filter(Boolean).join("/");
  return `s3://${bucket}/${prefix}`;
});

function uploadStatusLabel(status: string): string {
  switch (status) {
    case "running":
      return t("上传中");
    case "verifying":
      return t("校验中");
    case "done":
      return t("已完成");
    case "failed":
      return t("失败");
    case "canceled":
      return t("已取消");
    default:
      return status;
  }
}

function packStatusLabel(status: string): string {
  switch (status) {
    case "running":
      return t("打包中");
    case "done":
      return t("已完成");
    case "failed":
      return t("失败");
    default:
      return status;
  }
}

async function loadStorageInfo() {
  if (!props.detail.is_admin) return;
  const [infoRes, backendsRes] = await Promise.allSettled([loadAdminInfo(), loadStorageBackends()]);
  if (infoRes.status === "fulfilled") {
    const res = infoRes.value;
    s3Configured.value = !!res.s3_configured;
    s3Bucket.value = res.s3_bucket || "";
    s3Prefix.value = res.s3_prefix || "";
    defaultStorageBackendId.value = res.primary_storage_backend_id ?? res.default_storage_backend_id ?? 0;
  }
  if (backendsRes.status === "fulfilled") {
    backends.value = backendsRes.value.backends || [];
  }
}

function stopUploadPolling() {
  uploadPollSeq++;
  uploadPollInFlight = false;
  if (uploadTimer !== undefined) {
    window.clearInterval(uploadTimer);
    uploadTimer = undefined;
  }
}

function startUploadPolling() {
  stopUploadPolling();
  const seq = uploadPollSeq;
  uploadTimer = window.setInterval(() => {
    if (documentHidden() || uploadPollInFlight || adminUnmounted) return;
    uploadPollInFlight = true;
    void pollUploadJob(seq).finally(() => {
      if (seq === uploadPollSeq) uploadPollInFlight = false;
    });
  }, 1000);
}

function stopPackPolling() {
  packPollSeq++;
  packPollInFlight = false;
  if (packTimer !== undefined) {
    window.clearInterval(packTimer);
    packTimer = undefined;
  }
}

function startPackPolling() {
  stopPackPolling();
  const seq = packPollSeq;
  packTimer = window.setInterval(() => {
    if (documentHidden() || packPollInFlight || adminUnmounted) return;
    packPollInFlight = true;
    void pollPackJob(seq).finally(() => {
      if (seq === packPollSeq) packPollInFlight = false;
    });
  }, 1000);
}

async function pollPackJob(seq = packPollSeq) {
  let res: { job: PackJob | null };
  try {
    res = await api<{ job: PackJob | null }>(`/admin/games/${props.id}/pack`);
  } catch {
    return;
  }
  if (seq !== packPollSeq || adminUnmounted) return;
  packJob.value = res.job;
  const j = packJob.value;
  if (!j) {
    stopPackPolling();
    return;
  }
  if (j.status === "running") return;
  stopPackPolling();
  if (j.status === "done") {
    ElMessage.success(j.rebuild ? t("压缩包已重新生成") : t("已转换为压缩包"));
    emit("changed");
  } else if (j.status === "failed") {
    ElMessage.error(j.error || (j.rebuild ? t("重新生成压缩包失败") : t("转换为压缩包失败")));
  } else if (j.status === "canceled") {
    ElMessage.info(j.error || t("打包任务已取消"));
  }
}

async function loadPackJob() {
  if (!props.detail.is_admin) return;
  try {
    const res = await api<{ job: PackJob | null }>(`/admin/games/${props.id}/pack`);
    packJob.value = res.job;
    if (packJob.value && packJob.value.status === "running") startPackPolling();
  } catch {
    /* ignore */
  }
}

const packConfirmMessage = computed(() => {
  if (isPack.value) {
    const src = packSourceOptions.value.find((s) => s.id === packSourceId.value);
    return t("将从存储源 {source} 重新生成 .rmopk 并替换当前压缩包；云端存档、快照、评价和访问权限不受影响。", {
      source: src ? src.root_path : t("未选择"),
    });
  }
  if (isS3.value) {
    return t("将把对象存储中的游戏目录打包为 .rmopk 单个对象并切换到压缩包读取；原对象目录会保留，打包和上传期间请勿关闭服务。");
  }
  if (isSmb.value) {
    return t("将把 SMB 共享上的游戏目录打包为 .rmopk 并切换到压缩包读取；共享中的原目录会保留并作为可切换的存储源。");
  }
  if (isRemote.value) {
    return t("将把远程存储节点上的游戏目录打包为 .rmopk 并切换到压缩包读取；节点上的原目录会保留并作为可切换的存储源。");
  }
  if (isTar.value && packOnS3.value) {
    return t("将从对象存储中的 .tar 压缩包重新打包为 .rmopk 单个对象并切换到压缩包读取；原 .tar 对象会保留。");
  }
  if (isTar.value && packOnSMB.value) {
    return t("将把 SMB 共享中的 .tar 压缩包重新打包为 .rmopk 并切换到压缩包存储；原 .tar 压缩包会保留。");
  }
  if (isTar.value && packOnRemoteNode.value) {
    return t("将把远程存储节点中的 .tar 压缩包重新打包为 .rmopk 并切换到压缩包存储；原 .tar 压缩包会保留。");
  }
  if (isTar.value) {
    return t("将把本地 .tar 压缩包重新打包为 .rmopk 并切换到压缩包存储；原 .tar 文件会保留。");
  }
  if (isZipOr7z.value && packOnS3.value) {
    return t("将从对象存储中的 .zip / .7z 压缩包重新打包为 .rmopk 单个对象并切换到压缩包读取；原压缩包对象会保留。");
  }
  if (isZipOr7z.value && packOnSMB.value) {
    return t("将把 SMB 共享中的 .zip / .7z 压缩包重新打包为 .rmopk 并切换到压缩包存储；原压缩包文件会保留。");
  }
  if (isZipOr7z.value && packOnRemoteNode.value) {
    return t("将把远程存储节点中的 .zip / .7z 压缩包重新打包为 .rmopk 并切换到压缩包存储；原压缩包文件会保留。");
  }
  if (isZipOr7z.value) {
    return t("将把本地 .zip / .7z 压缩包重新打包为 .rmopk 并切换到压缩包存储；原压缩包文件会保留。");
  }
  return t(
    "将把本地游戏目录打包为 .rmopk 文件（跳过 save/、cheat-settings/ 与隐藏/节点模块）并切换到压缩包存储。原目录会完整保留并作为可切换的存储源；“导入原目录存档”在切换后不可用。"
  );
});

async function startPack() {
  if (isPack.value && !packSourceId.value) {
    ElMessage.warning(t("请先选择重新打包来源，或在下方添加存储源"));
    return;
  }
  try {
    await ElMessageBox.confirm(packConfirmMessage.value, isPack.value ? t("重新生成压缩包") : t("转换为压缩包"), {
      type: "warning",
      confirmButtonText: isPack.value ? t("开始重新生成") : t("开始转换"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  packStarting.value = true;
  try {
    const body: { compress: string; chunk_kb: number; level: number; dict_level: number; max_compress_mb: number; source_id?: number } = {
      compress: packCompress.value,
      chunk_kb: packChunkKB.value,
      level: packLevel.value,
      dict_level: packDictLevel.value,
      max_compress_mb: packMaxCompressMB.value,
    };
    if (isPack.value) body.source_id = packSourceId.value;
    const res = await api<{ job: PackJob }>(`/admin/games/${props.id}/pack`, {
      method: "POST",
      body,
    });
    packJob.value = res.job;
    if (res.job && res.job.status === "running") startPackPolling();
  } catch (e: any) {
    ElMessage.error(e?.message || t("启动打包任务失败"));
  } finally {
    packStarting.value = false;
  }
}

async function cancelPack() {
  try {
    await ElMessageBox.confirm(t("确定取消当前打包任务？"), t("取消任务"), {
      type: "warning",
      confirmButtonText: t("取消任务"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  packCanceling.value = true;
  try {
    await api<{ job: PackJob }>(`/admin/games/${props.id}/pack`, { method: "DELETE" });
    ElMessage.info(t("打包任务已取消"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("取消打包任务失败"));
  } finally {
    packCanceling.value = false;
  }
}

async function cancelUpload() {
  try {
    await ElMessageBox.confirm(t("确定取消当前上传任务？"), t("取消上传任务"), {
      type: "warning",
      confirmButtonText: t("取消上传任务"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  uploadCanceling.value = true;
  try {
    await api<{ job: S3UploadJob }>(`/admin/games/${props.id}/upload-s3`, { method: "DELETE" });
    ElMessage.info(t("上传任务已取消"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("取消上传任务失败"));
  } finally {
    uploadCanceling.value = false;
  }
}

async function pollUploadJob(seq = uploadPollSeq) {
  let res: { job: S3UploadJob | null };
  try {
    res = await api<{ job: S3UploadJob | null }>(`/admin/games/${props.id}/upload-s3`);
  } catch {
    return;
  }
  if (seq !== uploadPollSeq || adminUnmounted) return;
  uploadJob.value = res.job;
  const j = uploadJob.value;
  if (!j) {
    stopUploadPolling();
    return;
  }
  if (j.status === "running" || j.status === "verifying") return;
  stopUploadPolling();
  if (j.status === "done") {
    ElMessage.success(j.backend_kind === "smb" ? t("已上传并切换到 SMB 共享") : t("已上传并切换到对象存储"));
    emit("changed");
  } else if (j.status === "failed") {
    ElMessage.error(j.error || (j.backend_kind === "smb" ? t("上传到 SMB 共享失败") : t("上传到对象存储失败")));
  } else if (j.status === "canceled") {
    ElMessage.info(j.error || t("上传任务已取消"));
  }
}

async function loadUploadJob() {
  if (!props.detail.is_admin) return;
  try {
    const res = await api<{ job: S3UploadJob | null }>(`/admin/games/${props.id}/upload-s3`);
    uploadJob.value = res.job;
    if (uploadJob.value && (uploadJob.value.status === "running" || uploadJob.value.status === "verifying")) {
      startUploadPolling();
    }
  } catch {
    /* ignore */
  }
}

async function startUpload() {
  const backend = selectedUploadBackend.value;
  if (!backend) {
    ElMessage.warning(t("对象存储未配置"));
    return;
  }
  try {
    const message = isArchive.value
      ? t("将把本地压缩包作为单个对象上传到 {target} 并切换到远程存储读取；原压缩包文件会保留。", { target: targetUploadURL.value })
      : t(
          "将把本地游戏运行文件上传到 {target} 并切换到远程存储。本地原目录会完整保留并作为可切换的存储源；切换后“导入原目录存档”将不可用，如需导入桌面存档请先完成。",
          { target: targetUploadURL.value }
        );
    await ElMessageBox.confirm(message, t("上传到远程存储"), {
      type: "warning",
      confirmButtonText: t("开始上传"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  uploadStarting.value = true;
  try {
    const opts: { method: string; body?: Record<string, unknown> } = { method: "POST" };
    if (backend.id > 0) opts.body = { backend_id: backend.id };
    const res = await api<{ job: S3UploadJob }>(`/admin/games/${props.id}/upload-s3`, opts);
    uploadJob.value = res.job;
    if (res.job && (res.job.status === "running" || res.job.status === "verifying")) startUploadPolling();
  } catch (e: any) {
    ElMessage.error(e?.message || t("启动上传任务失败"));
  } finally {
    uploadStarting.value = false;
  }
}

function openDownload() {
  downloadFormat.value = "zip";
  downloadRawArchive.value = false;
  downloadCompress.value = "auto";
  downloadChunkKB.value = 0;
  downloadLevel.value = 0;
  downloadDictLevel.value = 0;
  downloadMaxCompressMB.value = 0;
  downloadVisible.value = true;
}

function startDownload() {
  const params = new URLSearchParams();
  params.set("format", downloadFormat.value);
  if (isArchive.value && downloadRawArchive.value) {
    params.set("raw", "1");
  } else if (downloadFormat.value === "rmopk") {
    params.set("compress", downloadCompress.value);
    params.set("chunk_kb", String(downloadChunkKB.value));
    params.set("level", String(downloadLevel.value));
    params.set("dict_level", String(downloadDictLevel.value));
    params.set("max_compress_mb", String(downloadMaxCompressMB.value));
  }
  const link = document.createElement("a");
  link.href = `/api/v1/admin/games/${props.id}/download?${params.toString()}`;
  link.download = "";
  document.body.appendChild(link);
  link.click();
  link.remove();
  downloadVisible.value = false;
}

async function checkStorage() {
  storageChecking.value = true;
  storageCheck.value = null;
  try {
    const res = await api<StorageCheck>(`/admin/games/${props.id}/check-storage`);
    storageCheck.value = res;
    if (res.ok) ElMessage.success(t("存储资源可用"));
    else ElMessage.warning(res.error || t("存储资源不可用"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("检查存储失败"));
  } finally {
    storageChecking.value = false;
  }
}

function pickReplaceContent() {
  replaceInput.value?.click();
}

async function onReplaceArchiveSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  input.value = "";
  if (!files.length) return;
  const file = files[0];
  try {
    await ElMessageBox.confirm(
      t("将用上传的压缩包重新生成 .rmopk 并替换当前主存储上的游戏文件，旧文件会被删除；云端存档、快照、评价和访问权限不受影响。"),
      t("替换游戏内容"),
      { type: "warning", confirmButtonText: t("开始替换"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  const fd = new FormData();
  fd.append("file", file, file.name);
  replacingContent.value = true;
  try {
    await api(`/admin/games/${props.id}/replace-content`, { method: "POST", body: fd });
    storageCheck.value = null;
    ElMessage.success(t("游戏内容已替换"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("替换游戏内容失败"));
  } finally {
    replacingContent.value = false;
  }
}

async function loadSources() {
  if (!props.detail.is_admin) return;
  sourcesLoading.value = true;
  try {
    const res = await api<{ sources: GameSourceView[] }>(`/admin/games/${props.id}/sources`);
    sources.value = res.sources || [];
  } catch {
    /* older servers may not expose sources */
  } finally {
    sourcesLoading.value = false;
  }
}

async function loadCacheStatus() {
  if (!props.detail.is_admin) return;
  try {
    cacheStatus.value = await api<GamePrimaryCacheStatus>(`/admin/games/${props.id}/primary-cache`);
  } catch {
    cacheStatus.value = null;
  }
}

async function pinGameCache() {
  if (cacheBusy.value) return;
  try {
    await ElMessageBox.confirm(
      t("将把该游戏的完整文件下载到服务器本地缓存并标记为手动指定，主存储不可访问时仍可游玩；不会修改主存储文件。"),
      t("手动缓存到本地"),
      { type: "warning", confirmButtonText: t("开始缓存"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  cacheBusy.value = true;
  try {
    const res = await api<{ cache: GamePrimaryCacheStatus }>(`/admin/games/${props.id}/primary-cache`, { method: "POST" });
    cacheStatus.value = res.cache;
    ElMessage.success(t("已缓存到本地"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("缓存到本地失败"));
  } finally {
    cacheBusy.value = false;
  }
}

async function removeGameCache() {
  if (cacheBusy.value) return;
  try {
    await ElMessageBox.confirm(t("确定移除该游戏的本地缓存吗？"), t("移除本地缓存"), {
      type: "warning",
      confirmButtonText: t("移除"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  cacheBusy.value = true;
  try {
    const res = await api<{ cache: GamePrimaryCacheStatus }>(`/admin/games/${props.id}/primary-cache`, { method: "DELETE" });
    cacheStatus.value = res.cache;
    ElMessage.success(t("本地缓存已移除"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("移除本地缓存失败"));
  } finally {
    cacheBusy.value = false;
  }
}

function openAddSource() {
  addSourceKind.value = "local";
  addSourceBackendId.value = addSourceBackendOptions.value[0]?.id ?? 0;
  addSourcePath.value = "";
  addSourceLabel.value = "";
  addSourceVisible.value = true;
}

function openSourceBrowser() {
  if (!canBrowseAddSource.value) return;
  if (addSourceKind.value === "local") {
    sourceBrowserInitialPath.value = addSourcePath.value.trim();
  } else if (addSourceKind.value === "s3") {
    sourceBrowserInitialPath.value = addSourcePath.value.trim().toLowerCase().startsWith("s3://")
      ? addSourcePath.value.trim().replace(/^s3:\/\/[^/]+\/?/i, "")
      : selectedAddSourceBackend.value?.prefix || "";
  } else {
    sourceBrowserInitialPath.value = "";
  }
  sourceBrowserVisible.value = true;
}

function onSourceBrowserSelect(path: string) {
  const kind = addSourceKind.value;
  if (kind === "local") {
    addSourcePath.value = path;
    return;
  }
  if (kind === "s3") {
    const bucket = selectedAddSourceBackend.value?.bucket || s3Bucket.value;
    addSourcePath.value = path ? `s3://${bucket}/${path}` : `s3://${bucket}`;
    return;
  }
  if (kind === "smb") {
    const id = selectedAddSourceBackend.value?.id || addSourceBackendId.value;
    addSourcePath.value = path ? `smb://${id}/${path}` : `smb://${id}`;
    return;
  }
  if (kind === "remote") {
    const id = selectedAddSourceBackend.value?.id || addSourceBackendId.value;
    addSourcePath.value = path ? `remote://${id}/${path}` : `remote://${id}`;
  }
}

async function submitAddSource() {
  if (!addSourcePath.value.trim()) {
    ElMessage.warning(t("请填写存储源路径"));
    return;
  }
  sourceSaving.value = true;
  try {
    const res = await api<{ sources: GameSourceView[] }>(`/admin/games/${props.id}/sources`, {
      method: "POST",
      body: {
        label: addSourceLabel.value.trim(),
        storage_kind: addSourceKind.value,
        storage_backend_id: addSourceBackendId.value,
        root_path: addSourcePath.value.trim(),
      },
    });
    sources.value = res.sources || [];
    addSourceVisible.value = false;
    ElMessage.success(t("已添加存储源"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("添加存储源失败"));
  } finally {
    sourceSaving.value = false;
  }
}

async function selectSource(src: GameSourceView) {
  if (src.active || sourceSaving.value) return;
  try {
    await ElMessageBox.confirm(t("确定切换到这个存储源吗？游戏将从新的位置读取文件，云端存档不受影响。"), t("设为当前存储源"), {
      type: "warning",
      confirmButtonText: t("切换"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  sourceSaving.value = true;
  try {
    const res = await api<{ sources: GameSourceView[] }>(`/admin/games/${props.id}/sources/${src.id}/select`, { method: "POST" });
    sources.value = res.sources || [];
    storageCheck.value = null;
    ElMessage.success(t("已切换存储源"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("切换存储源失败"));
  } finally {
    sourceSaving.value = false;
  }
}

async function deleteSource(src: GameSourceView) {
  if (src.active || sourceSaving.value) return;
  try {
    await ElMessageBox.confirm(t("确定删除这个存储源吗？只会移除记录，不会删除实际文件。"), t("删除存储源"), {
      type: "warning",
      confirmButtonText: t("删除"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  sourceSaving.value = true;
  try {
    const res = await api<{ sources: GameSourceView[] }>(`/admin/games/${props.id}/sources/${src.id}`, { method: "DELETE" });
    sources.value = res.sources || [];
    ElMessage.success(t("已删除存储源"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除存储源失败"));
  } finally {
    sourceSaving.value = false;
  }
}

onMounted(() => {
  void loadStorageInfo();
  void loadUploadJob();
  void loadPackJob();
});
watch(
  () => props.detail.is_admin,
  (isAdmin) => {
    if (!isAdmin) return;
    void loadStorageInfo();
    void loadUploadJob();
    void loadPackJob();
  }
);
onUnmounted(() => {
  adminUnmounted = true;
  stopUploadPolling();
  stopPackPolling();
});

const {
  events,
  eventLevel,
  eventsHasMore,
  eventsLoading,
  compatModules,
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
} = useGameAdminAccess(() => props.id, { onAccessChanged: () => emit("changed") });

function compatLevelLabel(level?: string) {
  if (level === "full") return t("兼容性良好");
  if (level === "limited") return t("兼容性受限");
  if (level === "partial") return t("部分兼容");
  return t("未知");
}

function compatLevelType(level?: string): "success" | "warning" | "danger" | "info" {
  if (level === "full") return "success";
  if (level === "limited") return "danger";
  if (level === "partial") return "warning";
  return "info";
}

function compatRecommendationLabel(code: string) {
  switch (code) {
    case "runtime_missing_modules":
      return t("运行日志显示插件请求了尚未实现的 Node 模块，请结合具体插件检查功能是否退化。");
    case "partial_shims":
      return t("插件使用了部分支持的 Node 模块或仅提供占位实现，相关功能可能不可用。");
    case "worker_threads_fallback":
      return t("脚本使用 worker_threads；依赖虚拟文件系统、DOM 或 ESM 的 Worker 会回退到主线程执行。");
    case "external_modules":
      return t("插件依赖外部模块或浏览器无法加载的模块，可能需要游戏内置的浏览器替代实现。");
    default:
      return code;
  }
}

function staticSupportLabel(support: string) {
  if (support === "partial") return t("部分支持");
  if (support === "unsupported") return t("不支持");
  if (support === "unknown") return t("外部依赖");
  return t("已支持");
}

async function importLocalSaves() {
  try {
    await ElMessageBox.confirm(
      t(
        "将读取原始游戏目录下 save 文件夹中的存档文件，并导入 / 覆盖到当前管理员账号的云端存档。原目录中的文件只会被读取，不会被修改或删除；被覆盖的云端存档仍保留在历史版本中。"
      ),
      t("导入原目录存档"),
      { type: "warning", confirmButtonText: t("开始导入"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  importingLocal.value = true;
  try {
    const res = await api<{ source_dir: string; imported: string[]; unchanged: string[]; skipped: { name: string; reason: string }[] }>(
      `/admin/games/${props.id}/import-local-saves`,
      { method: "POST" }
    );
    const parts = [t("新导入 {n} 个", { n: res.imported.length }), t("未变化 {n} 个", { n: res.unchanged.length })];
    if (res.skipped.length) parts.push(t("跳过 {n} 个", { n: res.skipped.length }));
    ElMessage.success(t("原目录存档处理完成：{summary}", { summary: parts.join(t("，")) }));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("导入原目录存档失败"));
  } finally {
    importingLocal.value = false;
  }
}

let loadedAdminGameId: number | null = null;
let loadedAdminStorageSignature = "";
watch(
  () => props.detail,
  (d) => {
    if (!d.is_admin) return;
    const gameId = d.game?.id ?? props.id;
    const storageSig = [
      d.game?.storage_kind || "",
      d.game?.root_path || "",
      d.game?.web_root || "",
      d.game?.s3_bucket || "",
      d.game?.s3_prefix || "",
      d.game?.web_prefix || "",
      String(d.game?.storage_backend_id ?? 0),
    ].join("\x00");
    if (loadedAdminGameId !== gameId) {
      loadedAdminGameId = gameId;
      loadedAdminStorageSignature = storageSig;
      setDetailEvents(d.events);
      void loadCompat();
      void loadAccess();
      void loadSources();
      void loadCacheStatus();
      return;
    }
    // Parent refreshes happen after saves/reviews/gallery/uploads/pack/source
    // changes. Do not refetch admin diagnostics or access lists unless the
    // game's storage location actually changed.
    if (storageSig !== loadedAdminStorageSignature) {
      loadedAdminStorageSignature = storageSig;
      void loadSources();
      void loadCacheStatus();
    }
  },
  { immediate: true }
);
</script>

<template>
  <section v-if="detail.is_admin" class="panel admin-panel">
    <div class="section-head compact">
      <div>
        <h2>{{ t("管理员信息") }}</h2>
        <p>{{ t("游戏以只读方式原地挂载，下面的目录中的任何文件都不会被修改。") }}</p>
      </div>
      <div class="section-actions">
        <el-button
          type="primary"
          plain
          :loading="importingLocal"
          :disabled="detail.root_exists === false || isS3 || isSmb || isRemote || isArchive"
          :title="isS3 || isSmb || isRemote || isArchive ? t('已切换到远程存储或压缩包后不能再从本地原目录导入存档') : ''"
          @click="importLocalSaves"
        >
          <el-icon><FolderOpened /></el-icon>
          <span>{{ t("导入原目录存档") }}</span>
        </el-button>
        <el-button
          v-if="!isPack"
          type="primary"
          plain
          :loading="packStarting"
          :disabled="packActive || detail.root_exists === false"
          @click="startPack"
        >
          <el-icon><Files /></el-icon>
          <span>{{ t("转换为压缩包") }}</span>
        </el-button>
        <el-button
          v-if="isPack"
          type="primary"
          plain
          :loading="packStarting"
          :disabled="packActive || packSourceOptions.length === 0"
          :title="packSourceOptions.length === 0 ? t('没有可用于重新生成压缩包的存储源，请先在下方添加存储源') : ''"
          @click="startPack"
        >
          <el-icon><Files /></el-icon>
          <span>{{ t("重新生成压缩包") }}</span>
        </el-button>
        <el-button
          v-if="!isS3 && !isSmb && !isRemote && !packOnRemote"
          type="primary"
          plain
          :loading="uploadStarting"
          :disabled="uploadActive || !canUpload"
          @click="startUpload"
        >
          <el-icon><Upload /></el-icon>
          <span>{{ t("上传到对象存储") }}</span>
        </el-button>
        <el-button
          v-if="isOnPrimary"
          type="primary"
          plain
          :loading="replacingContent"
          :disabled="packActive || uploadActive"
          @click="pickReplaceContent"
        >
          <el-icon><Upload /></el-icon>
          <span>{{ t("替换游戏内容") }}</span>
        </el-button>
        <input
          ref="replaceInput"
          type="file"
          accept=".zip,.7z,.tar,.tar.gz,.tgz,.tar.zst,.tzst,.tar.bz2,.tbz2"
          style="display: none"
          @change="onReplaceArchiveSelected"
        />
        <el-button type="primary" plain @click="openDownload">
          <el-icon><Download /></el-icon>
          <span>{{ t("下载游戏") }}</span>
        </el-button>
        <el-button :loading="storageChecking" @click="checkStorage">{{ t("检查存储可用性") }}</el-button>
      </div>
    </div>
    <div class="pack-options">
      <span>{{ t("压缩模式") }}</span>
      <el-select v-model="packCompress" size="small" :disabled="packActive">
        <el-option value="auto" :label="t('自动')" />
        <el-option value="none" :label="t('不压缩')" />
        <el-option value="all" :label="t('全部压缩')" />
      </el-select>
      <span>{{ t("分块大小 (KiB)") }}</span>
      <el-input-number v-model="packChunkKB" :min="0" :max="4096" size="small" :disabled="packActive" />
      <span>{{ t("压缩级别") }}</span>
      <el-input-number v-model="packLevel" :min="0" :max="22" size="small" :disabled="packActive" />
      <span>{{ t("字典级别") }}</span>
      <el-input-number v-model="packDictLevel" :min="0" :max="22" size="small" :disabled="packActive" />
      <span>{{ t("最大压缩文件 (MiB)") }}</span>
      <el-input-number v-model="packMaxCompressMB" :min="0" :max="65536" size="small" :disabled="packActive" />
      <template v-if="isPack">
        <span>{{ t("重新打包来源") }}</span>
        <el-select v-model="packSourceId" size="small" :disabled="packActive || packSourceOptions.length === 0" style="min-width: 240px">
          <el-option v-for="s in packSourceOptions" :key="s.id" :label="packSourceOptionLabel(s)" :value="s.id" />
        </el-select>
        <span v-if="packSourceOptions.length === 0" class="pack-source-empty">{{ t("请先在下方添加存储源，再重新生成压缩包") }}</span>
      </template>
      <template v-else>
        <span>{{ t("目标存储") }}</span>
        <strong class="pack-target">{{ packTargetText }}</strong>
      </template>
    </div>
    <div v-if="canUpload && !isS3 && !isSmb && !isRemote && !packOnRemote" class="pack-options storage-target-options">
      <span>{{ t("上传到") }}</span>
      <el-select v-model="uploadBackendId" size="small" :disabled="uploadActive" style="min-width: 220px">
        <el-option v-for="b in uploadBackends" :key="b.id" :label="b.label" :value="b.id" />
      </el-select>
    </div>
    <dl class="kv">
      <div>
        <dt>{{ t("存储类型") }}</dt>
        <dd>
          <span class="storage-pill" :class="{ s3: isS3, pack: isArchive, smb: isSmbLocal, remote: isRemote }">{{ storageKindLabel }}</span>
        </dd>
      </div>
      <div>
        <dt>
          {{
            isS3 || packOnS3
              ? t("对象存储地址")
              : isSmb || packOnSMB
                ? t("SMB 地址")
                : isRemote || packOnRemoteNode
                  ? t("远程存储地址")
                  : isArchive
                    ? t("压缩包路径")
                    : t("原始目录")
          }}
        </dt>
        <dd class="mono">{{ detail.game.root_path }}</dd>
      </div>
      <div>
        <dt>{{ t("Web 根目录") }}</dt>
        <dd class="mono">{{ detail.game.web_root }}/</dd>
      </div>
      <div>
        <dt>{{ t("游戏 Key") }}</dt>
        <dd class="mono">{{ detail.game.key }}</dd>
      </div>
      <div>
        <dt>{{ t("单文件上限") }}</dt>
        <dd>{{ Math.round(detail.max_save_bytes / 1024 / 1024) }} MB</dd>
      </div>
    </dl>
    <div class="source-section">
      <div class="source-head">
        <div>
          <h3 class="source-title">{{ t("存储源") }}</h3>
          <p class="source-sub">
            {{ t("这个游戏可以保留多个存储源，并选择其中一个作为当前读取位置；切换不会影响云端存档。") }}
          </p>
        </div>
        <el-button size="small" type="primary" plain :loading="sourcesLoading" @click="openAddSource">
          {{ t("添加存储源") }}
        </el-button>
      </div>
      <div v-if="sources.length" class="source-list">
        <div v-for="s in sources" :key="s.id" class="source-row" :class="{ active: s.active }">
          <div class="source-main">
            <div class="source-line">
              <span
                class="storage-pill"
                :class="{
                  s3: s.storage_kind === 's3',
                  pack: ['pack', 'tar', 'zip', '7z'].includes(s.storage_kind),
                  smb: s.storage_kind === 'smb',
                  remote: s.storage_kind === 'remote',
                }"
                >{{ sourceKindLabel(s.storage_kind) }}</span
              >
              <span v-if="s.label" class="source-label">{{ s.label }}</span>
              <span v-if="s.backend_name" class="source-backend">{{ s.backend_name }}</span>
              <span v-if="s.active" class="source-active">{{ t("当前使用") }}</span>
            </div>
            <div class="source-path mono">{{ s.root_path }}</div>
            <div class="source-web mono">{{ t("Web 根目录") }}: {{ s.web_root }}/</div>
          </div>
          <div class="source-actions">
            <el-button size="small" :disabled="s.active || sourceSaving" @click="selectSource(s)">{{ t("设为当前") }}</el-button>
            <el-button
              size="small"
              type="danger"
              plain
              :disabled="s.active || sourceSaving"
              :title="s.active ? t('当前正在使用的存储源不能删除') : ''"
              @click="deleteSource(s)"
            >
              {{ t("删除") }}
            </el-button>
          </div>
        </div>
      </div>
      <p v-else class="storage-switch-note">{{ t("正在读取存储源…") }}</p>
    </div>
    <div v-if="cacheStatus?.eligible" class="source-section cache-inline-section">
      <div class="source-head">
        <div>
          <h3 class="source-title">{{ t("本地缓存") }}</h3>
          <p class="source-sub">
            {{ t("主存储为 SMB 或对象存储时可以缓存到本地，降低延迟并在主存储不可访问时继续游玩。") }}
          </p>
        </div>
        <div class="source-actions">
          <el-button v-if="!cacheStatus.cached" size="small" type="primary" plain :loading="cacheBusy" @click="pinGameCache">{{
            t("手动缓存到本地")
          }}</el-button>
          <template v-else>
            <el-button size="small" :loading="cacheBusy" @click="pinGameCache">{{
              cacheStatus.pinned ? t("刷新手动缓存") : t("手动指定并固定到本地")
            }}</el-button>
            <el-button size="small" type="danger" plain :disabled="cacheBusy" @click="removeGameCache">{{ t("移除本地缓存") }}</el-button>
          </template>
        </div>
      </div>
      <div class="cache-inline-status">
        <span v-if="cacheStatus.cached" class="cache-inline-pill" :class="{ pinned: cacheStatus.pinned }">{{
          cacheStatus.pinned ? t("手动指定") : t("自动缓存")
        }}</span>
        <span v-if="cacheStatus.cached">{{
          t("已缓存 {n} 个文件（{size}）", { n: cacheStatus.files || 0, size: formatBytes(cacheStatus.bytes || 0) })
        }}</span>
        <span v-else>{{ t("尚未缓存到本地") }}</span>
      </div>
    </div>
    <p v-if="storageCheck" class="storage-check-line" :class="{ ok: storageCheck.ok }">
      {{
        storageCheck.ok
          ? t("存储资源检查通过：首页与核心脚本均存在。")
          : t("存储资源检查未通过：{error}", { error: storageCheck.error || t("未知错误") })
      }}
    </p>
    <p v-else-if="detail.storage_error" class="storage-check-line">
      {{ t("存储状态：{error}", { error: t(detail.storage_error) }) }}
    </p>
    <p v-if="isS3" class="storage-switch-note">
      {{ t("该游戏当前从对象存储读取文件资源；本地原目录已保留但不再被读取，云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="isSmb" class="storage-switch-note">
      {{ t("该游戏当前从 SMB 共享读取文件资源；云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="isRemote" class="storage-switch-note">
      {{ t("该游戏当前从远程存储节点读取文件资源；云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="packOnS3" class="storage-switch-note">
      {{ t("该游戏当前从对象存储中的单个压缩包按需读取文件资源；云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="packOnSMB" class="storage-switch-note">
      {{ t("该游戏当前从 SMB 共享中的单个压缩包按需读取文件资源；云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="packOnRemoteNode" class="storage-switch-note">
      {{ t("该游戏当前从远程存储节点中的单个压缩包按需读取文件资源；云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="isPack" class="storage-switch-note">
      {{ t("该游戏当前从本地 .rmopk 压缩包读取文件资源；原目录已保留但不再被读取，云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="isTar" class="storage-switch-note">
      {{ t("该游戏当前从本地 .tar 压缩包读取文件资源；云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="isZipOr7z" class="storage-switch-note">
      {{ t("该游戏当前从本地 .zip / .7z 压缩包读取文件资源；云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="!canUpload" class="storage-switch-note">
      {{ t("对象存储未配置，无法上传或登记 S3 游戏；本地游戏不受影响。") }}
    </p>
    <div v-if="packJob" class="storage-upload-card" :class="packJob.status">
      <div class="upload-head">
        <span class="upload-title"
          >{{ packJob.rebuild ? t("重新生成压缩包") : t("转换为压缩包") }} · {{ packStatusLabel(packJob.status) }}</span
        >
        <span class="upload-target mono">{{ packJob.output_path }}</span>
        <el-button v-if="packActive" size="small" :loading="packCanceling" @click="cancelPack">{{ t("取消任务") }}</el-button>
      </div>
      <el-progress
        :aria-label="t('转换进度')"
        :percentage="packDone ? 100 : 0"
        :indeterminate="packActive"
        :duration="2"
        :status="packDone ? 'success' : packFailed || packCanceled ? 'exception' : undefined"
        :stroke-width="10"
      />
      <div class="upload-stats">
        <span>{{ t("已处理 {n} 个文件", { n: packJob.processed_files }) }}</span>
        <span>{{ formatBytes(packJob.processed_bytes) }}</span>
        <span v-if="packDone">{{ t("包体 {size}", { size: formatBytes(packJob.stored_bytes) }) }}</span>
      </div>
      <p v-if="packDone" class="upload-note">
        {{
          t("已完成 {files} 个文件，原始 {orig} → 包体 {pack}", {
            files: packJob.total_files,
            orig: formatBytes(packJob.total_bytes),
            pack: formatBytes(packJob.stored_bytes),
          })
        }}
      </p>
      <p v-if="(packFailed || packCanceled) && packJob.error" class="upload-error">{{ packJob.error }}</p>
    </div>
    <div v-if="uploadJob" class="storage-upload-card" :class="uploadJob.status">
      <div class="upload-head">
        <span class="upload-title"
          >{{ uploadJob.backend_kind === "smb" ? t("SMB 上传") : t("对象存储上传") }} · {{ uploadStatusLabel(uploadJob.status) }}</span
        >
        <span class="upload-target mono">{{ uploadJob.target_url }}</span>
        <el-button v-if="uploadActive" size="small" :loading="uploadCanceling" @click="cancelUpload">{{ t("取消上传任务") }}</el-button>
      </div>
      <el-progress
        :aria-label="t('上传进度')"
        :percentage="uploadPercent"
        :status="uploadJob.status === 'done' ? 'success' : uploadJob.status === 'failed' || uploadCanceled ? 'exception' : undefined"
        :stroke-width="10"
      />
      <div class="upload-stats">
        <span>{{ t("已处理 {done} / {total} 个文件", { done: uploadJob.processed_files, total: uploadJob.total_files }) }}</span>
        <span>{{ formatBytes(uploadJob.processed_bytes) }} / {{ formatBytes(uploadJob.total_bytes) }}</span>
        <span>{{ t("新上传 {u}，跳过 {s}", { u: uploadJob.uploaded_files, s: uploadJob.skipped_files }) }}</span>
      </div>
      <p v-if="uploadJob.status === 'verifying'" class="upload-note">{{ t("正在核对上传文件数量、大小和核心文件…") }}</p>
      <p v-if="(uploadJob.status === 'failed' || uploadCanceled) && uploadJob.error" class="upload-error">{{ uploadJob.error }}</p>
    </div>
    <div class="access-card">
      <div class="access-head">
        <div>
          <h3 class="access-title">{{ t("访问权限") }}</h3>
          <p class="access-sub">
            {{ t("控制哪些玩家或用户分组可以在游戏库看到并启动这个游戏；玩家直接授权或属于任一授权分组即可访问，管理员始终可见。") }}
          </p>
        </div>
        <el-radio-group v-model="accessMode" size="small" :disabled="accessLoading || accessSaving">
          <el-radio-button value="public">{{ t("所有玩家") }}</el-radio-button>
          <el-radio-button value="restricted">{{ t("指定玩家") }}</el-radio-button>
        </el-radio-group>
      </div>
      <div v-if="accessMode === 'restricted'" class="access-body">
        <el-select
          v-model="accessUserIds"
          multiple
          filterable
          collapse-tags
          collapse-tags-tooltip
          :loading="accessLoading"
          :placeholder="t('选择可访问的玩家')"
          style="flex: 1; min-width: 220px"
        >
          <el-option
            v-for="u in assignableUsers"
            :key="u.id"
            :label="`${u.username}${u.disabled ? ' · ' + t('已禁用') : ''}`"
            :value="u.id"
          />
        </el-select>
        <el-select
          v-model="accessGroupIds"
          multiple
          filterable
          collapse-tags
          collapse-tags-tooltip
          :loading="accessLoading"
          :placeholder="t('选择可访问的分组')"
          style="flex: 1; min-width: 220px"
        >
          <el-option
            v-for="g in assignableGroups"
            :key="g.id"
            :label="`${g.name}（${t('{n} 人', { n: g.member_ids.length })}）`"
            :value="g.id"
          />
        </el-select>
        <router-link to="/admin/groups" target="_blank" class="access-manage-link">{{ t("管理分组") }}</router-link>
      </div>
      <p v-else class="access-sub access-public-note">{{ t("当前所有玩家都可以看到并游玩该游戏。") }}</p>
      <div class="access-foot">
        <span class="access-hint">{{ t("修改后该游戏正在进行的运行会话会失效，需要重新从游戏库启动。") }}</span>
        <el-button type="primary" size="small" plain :loading="accessSaving" :disabled="!accessDirty || accessLoading" @click="saveAccess">
          {{ t("保存访问权限") }}
        </el-button>
      </div>
    </div>
    <div class="compat-card">
      <div class="compat-head">
        <div>
          <h3 class="events-title">{{ t("兼容性诊断") }}</h3>
          <p class="compat-sub">{{ t("汇总游戏内插件请求但运行时尚未实现的 Node 模块；出现较多时说明该游戏插件可能需要额外兼容。") }}</p>
        </div>
        <el-button size="small" :loading="compatLoading" @click="loadCompat">{{ t("刷新") }}</el-button>
      </div>
      <div v-if="compatProfile" class="compat-profile">
        <el-tag :type="compatLevelType(compatProfile.level)" size="small" effect="dark">{{ compatLevelLabel(compatProfile.level) }}</el-tag>
        <span v-if="compatProfile.unsupported_modules.length" class="compat-profile-item">
          {{ t("不支持：{list}", { list: compatProfile.unsupported_modules.join("、") }) }}
        </span>
        <span v-if="compatProfile.partial_modules.length" class="compat-profile-item">
          {{ t("部分支持：{list}", { list: compatProfile.partial_modules.join("、") }) }}
        </span>
        <span v-if="compatProfile.external_modules.length" class="compat-profile-item">
          {{ t("外部依赖：{list}", { list: compatProfile.external_modules.join("、") }) }}
        </span>
      </div>
      <ul v-if="compatProfile?.recommendations?.length" class="compat-advice">
        <li v-for="code in compatProfile.recommendations" :key="code">{{ compatRecommendationLabel(code) }}</li>
      </ul>
      <div v-if="compatModules.length" class="compat-mods">
        <el-tag v-for="m in compatModules" :key="m.module" type="warning" effect="plain"> {{ m.module }} × {{ m.count }} </el-tag>
      </div>
      <div v-else class="compat-ok">{{ t("暂未发现缺失模块") }}</div>
      <div class="compat-static">
        <p class="compat-sub">{{ t("静态扫描插件脚本中的 Node / 外部模块依赖（不包含运行期日志）：") }}</p>
        <div v-if="compatWarnings.length">
          <div class="compat-mods">
            <el-tag
              v-for="m in compatWarnings"
              :key="m.module"
              :type="m.support === 'unsupported' ? 'danger' : 'warning'"
              effect="plain"
              :title="m.files && m.files.length ? m.files.join('\n') : ''"
            >
              {{ m.module }} × {{ m.count }} · {{ staticSupportLabel(m.support) }}
            </el-tag>
          </div>
          <p class="compat-sub">{{ t("静态扫描发现 {n} 个需要关注的依赖（悬停标签查看涉及文件）", { n: compatWarnings.length }) }}</p>
        </div>
        <div v-else class="compat-ok">{{ t("静态扫描未发现需要关注的 Node 模块依赖") }}</div>
      </div>
      <div class="compat-toggle">
        <el-checkbox v-if="compatHasEmbeddedCheat" v-model="compatDisableCheat">{{ t("为此游戏禁用内置作弊 UI") }}</el-checkbox>
        <el-checkbox v-model="compatDisableSaves">{{ t("禁用该游戏的存档功能") }}</el-checkbox>
        <label class="compat-limit">
          <span>{{ t("单文件存档上限（MB，0 使用服务器默认）") }}</span>
          <el-input-number v-model="compatMaxSaveMB" :min="0" :max="16384" :step="1" size="small" controls-position="right" />
        </label>
        <label class="compat-limit">
          <span>{{ t("每用户存档配额（MB，0 使用用户配额）") }}</span>
          <el-input-number v-model="compatSaveQuotaMB" :min="0" :max="1048576" :step="1" size="small" controls-position="right" />
        </label>
        <label class="compat-limit">
          <span>{{ t("历史版本保留数（0 使用服务器默认）") }}</span>
          <el-input-number v-model="compatHistoryKeep" :min="0" :max="1000" :step="1" size="small" controls-position="right" />
        </label>
        <label class="compat-limit">
          <span>{{ t("每游戏手动快照上限（0 使用服务器默认）") }}</span>
          <el-input-number v-model="compatSnapshotLimit" :min="0" :max="1000" :step="1" size="small" controls-position="right" />
        </label>
        <el-button size="small" type="primary" plain :loading="compatSaving" @click="saveCompatConfig">{{ t("保存运行配置") }}</el-button>
        <el-input
          v-model="compatContentFiles"
          type="textarea"
          :rows="2"
          size="small"
          class="compat-content-files"
          :placeholder="t('额外内容检查文件（每行一个，相对游戏根目录），例如 www/data/Map001.json')"
        />
        <label class="compat-limit">
          <span>{{ t("开放开始时间（留空不限制）") }}</span>
          <el-date-picker v-model="compatAvailableFrom" type="datetime" size="small" value-format="x" :placeholder="t('不限')" />
        </label>
        <label class="compat-limit">
          <span>{{ t("开放结束时间（留空不限制）") }}</span>
          <el-date-picker v-model="compatAvailableUntil" type="datetime" size="small" value-format="x" :placeholder="t('不限')" />
        </label>
        <el-input
          v-model="compatDefaultPrefs"
          type="textarea"
          :rows="3"
          size="small"
          class="compat-content-files"
          :placeholder="t('游戏级默认运行偏好 JSON 对象，例如设置 touch、layout、touchScale；留空清除')"
        />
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
        <el-button size="small" type="danger" plain :disabled="!events.length || eventsLoading" @click="clearEvents">{{
          t("清空")
        }}</el-button>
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

    <el-dialog v-model="downloadVisible" :title="t('下载游戏')" width="min(520px, 94vw)" append-to-body>
      <el-form label-position="top">
        <el-form-item :label="t('下载格式')">
          <el-radio-group v-model="downloadFormat">
            <el-radio-button value="zip">{{ t("标准 ZIP 压缩包") }}</el-radio-button>
            <el-radio-button value="rmopk">{{ t("自定义 .rmopk 压缩包") }}</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <p class="download-hint">
          {{
            downloadFormat === "zip"
              ? t("按运行时文件清单流式打包为 ZIP 下载（跳过 save/、cheat-settings/、隐藏项与 node_modules），不会修改原文件。")
              : t("按下方选项重新打包为自定义 .rmopk 单文件包下载，不会修改原文件。")
          }}
        </p>
        <template v-if="isArchive">
          <el-checkbox v-model="downloadRawArchive">{{ t("直接下载原始压缩包（不重新打包）") }}</el-checkbox>
          <p v-if="downloadRawArchive" class="download-hint">
            {{ t("将直接流式发送当前压缩包/归档文件，忽略格式、压缩模式、分块大小、压缩级别、字典级别与最大压缩文件大小选项。") }}
          </p>
        </template>
        <template v-if="downloadFormat === 'rmopk' && !(isArchive && downloadRawArchive)">
          <div class="download-pack-grid">
            <el-form-item :label="t('压缩模式')">
              <el-select v-model="downloadCompress" style="width: 100%">
                <el-option value="auto" :label="t('自动')" />
                <el-option value="none" :label="t('不压缩')" />
                <el-option value="all" :label="t('全部压缩')" />
              </el-select>
            </el-form-item>
            <el-form-item :label="t('分块大小 (KiB)')">
              <el-input-number v-model="downloadChunkKB" :min="0" :max="4096" style="width: 100%" />
            </el-form-item>
            <el-form-item :label="t('压缩级别')">
              <el-input-number v-model="downloadLevel" :min="0" :max="22" style="width: 100%" />
            </el-form-item>
            <el-form-item :label="t('字典级别')">
              <el-input-number v-model="downloadDictLevel" :min="0" :max="22" style="width: 100%" />
            </el-form-item>
            <el-form-item :label="t('最大压缩文件 (MiB)')">
              <el-input-number v-model="downloadMaxCompressMB" :min="0" :max="65536" style="width: 100%" />
            </el-form-item>
          </div>
        </template>
      </el-form>
      <template #footer>
        <el-button @click="downloadVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" @click="startDownload">
          <el-icon><Download /></el-icon>
          <span>{{ t("开始下载") }}</span>
        </el-button>
      </template>
    </el-dialog>
    <el-dialog v-model="addSourceVisible" :title="t('添加存储源')" width="580px" append-to-body>
      <el-form label-position="top">
        <el-form-item :label="t('存储源类型')">
          <el-select v-model="addSourceKind" style="width: 100%">
            <el-option value="local" :label="t('本地目录')" />
            <el-option value="s3" :label="t('对象存储目录')" />
            <el-option value="smb" :label="t('SMB 共享目录')" />
            <el-option value="remote" :label="t('远程存储节点')" />
            <el-option value="pack" :label="t('.rmopk 压缩包')" />
            <el-option value="tar" :label="t('.tar 压缩包')" />
            <el-option value="zip" :label="t('.zip 压缩包')" />
            <el-option value="7z" :label="t('.7z 压缩包')" />
          </el-select>
        </el-form-item>
        <el-form-item v-if="addSourceBackendOptions.length > 1 || addSourceKind !== 'local'" :label="t('存储后端')">
          <el-select v-model="addSourceBackendId" style="width: 100%">
            <el-option v-for="o in addSourceBackendOptions" :key="`${o.kind}:${o.id}`" :label="o.label" :value="o.id" />
          </el-select>
        </el-form-item>
        <el-form-item :label="t('存储源路径')">
          <div class="source-path-row">
            <el-input v-model="addSourcePath" :placeholder="addSourcePlaceholder" clearable @keyup.enter="submitAddSource" />
            <el-button v-if="canBrowseAddSource" @click="openSourceBrowser">{{ t("浏览目录") }}</el-button>
          </div>
          <p class="source-form-hint">{{ addSourcePathHint }}</p>
        </el-form-item>
        <el-form-item :label="t('备注名称（可选）')">
          <el-input v-model="addSourceLabel" maxlength="60" clearable :placeholder="t('例如：NAS 备份、压缩包版本')" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="addSourceVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="sourceSaving" @click="submitAddSource">{{ t("添加") }}</el-button>
      </template>
    </el-dialog>
    <StorageBrowserDialog
      v-model="sourceBrowserVisible"
      :source="addSourceKind === 's3' ? 's3' : addSourceKind === 'smb' ? 'smb' : addSourceKind === 'remote' ? 'remote' : 'local'"
      :backend-id="sourceBrowserBackendId"
      :initial-path="sourceBrowserInitialPath"
      @select="onSourceBrowserSelect"
    />
  </section>
</template>

<style scoped>
.admin-panel {
  padding: 22px 24px 24px;
  margin-bottom: 18px;
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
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
.storage-pill {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: 99px;
  border: 1px solid var(--line-strong);
  background: var(--surface-3);
  color: var(--muted);
  font-size: 11.5px;
  font-weight: 600;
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
.storage-switch-note {
  margin: 12px 0 0;
  color: var(--faint);
  font-size: 12px;
  line-height: 1.6;
}
.storage-check-line {
  margin: 10px 0 0;
  color: var(--danger-text);
  font-size: 12.5px;
  line-height: 1.6;
}
.storage-check-line.ok {
  color: var(--success);
}
.source-section {
  margin-top: 18px;
  padding-top: 16px;
  border-top: 1px solid var(--line);
}
.source-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 10px;
}
.source-title {
  margin: 0;
  font-size: 14px;
}
.source-sub {
  margin: 5px 0 0;
  color: var(--faint);
  font-size: 12px;
  line-height: 1.6;
}
.source-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.source-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid var(--line);
  background: var(--surface-1);
}
.source-row.active {
  border-color: var(--accent-border);
  background: var(--accent-tint);
}
.source-main {
  min-width: 0;
  flex: 1;
}
.source-line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.source-label {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text);
}
.source-backend {
  font-size: 11.5px;
  color: var(--muted);
}
.source-active {
  font-size: 11px;
  font-weight: 600;
  color: var(--success);
}
.source-path {
  margin-top: 5px;
  font-size: 12px;
  color: var(--muted-strong);
  word-break: break-all;
}
.source-web {
  margin-top: 2px;
  font-size: 11.5px;
  color: var(--faint);
  word-break: break-all;
}
.source-actions {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}
.source-path-row {
  display: flex;
  gap: 8px;
  width: 100%;
}
.source-form-hint {
  margin: 6px 0 0;
  color: var(--faint);
  font-size: 12px;
  line-height: 1.55;
}
.cache-inline-status {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 10px;
  color: var(--muted);
  font-size: 12.5px;
}
.cache-inline-pill {
  font-size: 11px;
  font-weight: 600;
  padding: 1px 7px;
  border-radius: 99px;
  border: 1px solid var(--line-strong);
  background: var(--surface-3);
  color: var(--muted);
}
.cache-inline-pill.pinned {
  color: var(--success);
  border-color: var(--success-border);
  background: var(--success-soft);
}
.storage-upload-card {
  margin-top: 14px;
  padding: 14px 16px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: var(--surface-1);
}
.upload-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 10px;
}
.upload-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
.upload-target {
  color: var(--faint);
  font-size: 11.5px;
  word-break: break-all;
}
.upload-stats {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 16px;
  margin-top: 10px;
  color: var(--muted);
  font-size: 12px;
  line-height: 1.6;
}
.upload-note {
  margin: 8px 0 0;
  color: var(--muted);
  font-size: 12px;
}
.upload-error {
  margin: 8px 0 0;
  color: var(--danger-text);
  font-size: 12.5px;
  line-height: 1.6;
}
.events-title {
  margin: 20px 0 9px;
  font-size: 14px;
  color: var(--muted);
  font-weight: 600;
}
.access-card {
  margin-top: 16px;
  padding: 14px 16px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: var(--surface-1);
}
.access-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.access-title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--muted);
}
.access-sub {
  margin: 4px 0 0;
  color: var(--faint);
  font-size: 12px;
  line-height: 1.55;
}
.access-body {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  margin-top: 12px;
}
.access-public-note {
  margin-top: 10px;
}
.access-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  margin-top: 12px;
}
.access-hint {
  color: var(--faint);
  font-size: 11.5px;
  line-height: 1.5;
}
.access-manage-link {
  color: var(--accent);
  font-size: 12px;
  font-weight: 600;
  white-space: nowrap;
}
.access-manage-link:hover {
  text-decoration: underline;
}
.compat-card {
  margin-top: 16px;
  padding: 14px 16px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: var(--surface-1);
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
.compat-limit {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
  color: var(--muted);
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
  background: var(--surface-2);
  font-size: 12px;
  line-height: 1.55;
}
.event-level {
  font-weight: 700;
  color: var(--danger-text);
}
.event-row.warn .event-level {
  color: var(--rating);
}
.event-row.info .event-level {
  color: var(--tag-text);
}
.event-msg {
  color: var(--muted-strong);
  word-break: break-word;
}
.event-time {
  color: var(--faint);
  white-space: nowrap;
  font-size: 11px;
}
.pack-options {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin: 8px 0 12px;
  color: var(--muted);
  font-size: 13px;
}
.pack-source-empty {
  color: #8e95ad;
  font-size: 12px;
}
.pack-target {
  color: var(--text);
  font-weight: 600;
}
.download-hint {
  margin: 0 0 12px;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.65;
}
.download-pack-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 0 12px;
}
@media (max-width: 620px) {
  .download-pack-grid {
    grid-template-columns: 1fr;
  }
}
@media (max-width: 700px) {
  .admin-panel {
    padding: 18px 16px;
  }
  .kv {
    grid-template-columns: 1fr;
  }
  .event-row {
    grid-template-columns: 42px 1fr;
  }
  .event-time {
    display: none;
  }
}

.compat-profile {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 12px;
  margin: 8px 0;
  font-size: 12.5px;
}
.compat-profile-item {
  color: var(--muted);
}
.compat-advice {
  margin: 6px 0 10px;
  padding-left: 18px;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.7;
}
</style>
