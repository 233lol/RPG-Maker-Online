<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Download, Files, FolderOpened, Upload } from "@element-plus/icons-vue";
import { api } from "../../api";
import type {
  AdminInfo,
  EventItem,
  GameDetail,
  PackJob,
  S3UploadJob,
  StorageBackendView,
  StorageCheck,
  User,
  UserGroup,
} from "../../types";
import { t } from "../../i18n";
import { formatBytes, formatDateTime } from "../../format";
import { levelLabel } from "../../save_labels";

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
const downloadVisible = ref(false);
const downloadFormat = ref<"zip" | "rmopk">("zip");
const downloadRawPack = ref(false);
const downloadCompress = ref<"auto" | "none" | "all">("auto");
const downloadChunkKB = ref(0);
const downloadLevel = ref(0);
const storageChecking = ref(false);
const storageCheck = ref<StorageCheck | null>(null);
let uploadTimer: number | undefined;
let packTimer: number | undefined;

const storageKind = computed(() => props.detail.game.storage_kind || "local");
const isS3 = computed(() => storageKind.value === "s3");
const isSmb = computed(() => storageKind.value === "smb");
const isPack = computed(() => storageKind.value === "pack");
const isTar = computed(() => storageKind.value === "tar");
const isZip = computed(() => storageKind.value === "zip");
const is7z = computed(() => storageKind.value === "7z");
const isZipOr7z = computed(() => isZip.value || is7z.value);
const isArchive = computed(() => isPack.value || isTar.value || isZipOr7z.value);
const isSmbLocal = computed(() => {
  const p = props.detail.game.root_path || "";
  return isSmb.value || (storageKind.value === "local" && /^[\\/]{2}/.test(p) && !/^[\\/]{2}[?.][\\/]/.test(p));
});
const packOnS3 = computed(() => isArchive.value && (props.detail.game.root_path || "").toLowerCase().startsWith("s3://"));
const packOnSMB = computed(() => isArchive.value && (props.detail.game.root_path || "").toLowerCase().startsWith("smb://"));
const packOnRemote = computed(() => packOnS3.value || packOnSMB.value);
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
    if (!b.enabled || b.kind === "local") continue;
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
  try {
    const res = await api<AdminInfo>("/admin/info");
    s3Configured.value = !!res.s3_configured;
    s3Bucket.value = res.s3_bucket || "";
    s3Prefix.value = res.s3_prefix || "";
    defaultStorageBackendId.value = res.default_storage_backend_id || 0;
  } catch {
    /* ignore */
  }
  try {
    const res = await api<{ backends: StorageBackendView[] }>("/admin/storage-backends");
    backends.value = res.backends || [];
  } catch {
    /* ignore */
  }
}

function stopUploadPolling() {
  if (uploadTimer !== undefined) {
    window.clearInterval(uploadTimer);
    uploadTimer = undefined;
  }
}

function startUploadPolling() {
  stopUploadPolling();
  uploadTimer = window.setInterval(() => void pollUploadJob(), 1000);
}

function stopPackPolling() {
  if (packTimer !== undefined) {
    window.clearInterval(packTimer);
    packTimer = undefined;
  }
}

function startPackPolling() {
  stopPackPolling();
  packTimer = window.setInterval(() => void pollPackJob(), 1000);
}

async function pollPackJob() {
  try {
    const res = await api<{ job: PackJob | null }>(`/admin/games/${props.id}/pack`);
    packJob.value = res.job;
  } catch {
    return;
  }
  const j = packJob.value;
  if (!j) {
    stopPackPolling();
    return;
  }
  if (j.status === "running") return;
  stopPackPolling();
  if (j.status === "done") {
    ElMessage.success(t("已转换为压缩包"));
    emit("changed");
  } else if (j.status === "failed") {
    ElMessage.error(j.error || t("转换为压缩包失败"));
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
  if (isS3.value) {
    return t("将把对象存储中的游戏目录打包为 .rmopk 单个对象并切换到压缩包读取；原对象目录会保留，打包和上传期间请勿关闭服务。");
  }
  if (isTar.value && packOnS3.value) {
    return t("将从对象存储中的 .tar 压缩包重新打包为 .rmopk 单个对象并切换到压缩包读取；原 .tar 对象会保留。");
  }
  if (isTar.value) {
    return t("将把本地 .tar 压缩包重新打包为 .rmopk 并切换到压缩包存储；原 .tar 文件会保留。");
  }
  if (isZipOr7z.value && packOnS3.value) {
    return t("将从对象存储中的 .zip / .7z 压缩包重新打包为 .rmopk 单个对象并切换到压缩包读取；原压缩包对象会保留。");
  }
  if (isZipOr7z.value) {
    return t("将把本地 .zip / .7z 压缩包重新打包为 .rmopk 并切换到压缩包存储；原压缩包文件会保留。");
  }
  return t(
    "将把本地游戏目录打包为 .rmopk 文件（跳过 save/、cheat-settings/ 与隐藏/节点模块）并切换到压缩包存储。原目录会完整保留但切换后不再读取；“导入原目录存档”会不可用。"
  );
});

async function startPack() {
  try {
    await ElMessageBox.confirm(packConfirmMessage.value, t("转换为压缩包"), {
      type: "warning",
      confirmButtonText: t("开始转换"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  packStarting.value = true;
  try {
    const res = await api<{ job: PackJob }>(`/admin/games/${props.id}/pack`, {
      method: "POST",
      body: { compress: packCompress.value, chunk_kb: packChunkKB.value, level: packLevel.value },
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

async function pollUploadJob() {
  try {
    const res = await api<{ job: S3UploadJob | null }>(`/admin/games/${props.id}/upload-s3`);
    uploadJob.value = res.job;
  } catch {
    return;
  }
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
          "将把本地游戏运行文件上传到 {target} 并切换到远程存储。本地原目录会完整保留；切换后“导入原目录存档”将不可用，如需导入桌面存档请先完成。",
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
  downloadRawPack.value = false;
  downloadCompress.value = "auto";
  downloadChunkKB.value = 0;
  downloadLevel.value = 0;
  downloadVisible.value = true;
}

function startDownload() {
  const params = new URLSearchParams();
  params.set("format", downloadFormat.value);
  if (downloadFormat.value === "rmopk") {
    if (isPack.value && downloadRawPack.value) {
      params.set("raw", "1");
    } else {
      params.set("compress", downloadCompress.value);
      params.set("chunk_kb", String(downloadChunkKB.value));
      params.set("level", String(downloadLevel.value));
    }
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

onMounted(() => {
  void loadStorageInfo();
  void loadUploadJob();
  void loadPackJob();
});
onUnmounted(() => {
  stopUploadPolling();
  stopPackPolling();
});

const events = ref<EventItem[]>([]);
const eventLevel = ref("all");
const eventsHasMore = ref(false);
const eventsLoading = ref(false);

const compatModules = ref<{ module: string; count: number; last_at: number }[]>([]);
const compatLoading = ref(false);
const compatSaving = ref(false);
const compatDisableCheat = ref(false);
const compatHasEmbeddedCheat = ref(false);

const accessMode = ref<"public" | "restricted">("public");
const accessUserIds = ref<number[]>([]);
const accessGroupIds = ref<number[]>([]);
const accessLoadedMode = ref<"public" | "restricted">("public");
const accessLoadedIds = ref<number[]>([]);
const accessLoadedGroupIds = ref<number[]>([]);
const accessUsers = ref<User[]>([]);
const accessGroups = ref<UserGroup[]>([]);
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

function normalizeIds(ids: number[]): number[] {
  return [...new Set(ids)].sort((a, b) => a - b);
}

function sameIds(a: number[], b: number[]): boolean {
  const left = normalizeIds(a);
  const right = normalizeIds(b);
  return left.length === right.length && left.every((id, index) => id === right[index]);
}

async function loadAccess() {
  accessLoading.value = true;
  try {
    const [access, userRes, groupRes] = await Promise.all([
      api<{ access_mode: string; user_ids: number[]; group_ids: number[] }>(`/admin/games/${props.id}/access`),
      api<{ users: User[] }>("/admin/users"),
      api<{ groups: UserGroup[] }>("/admin/groups"),
    ]);
    accessUsers.value = userRes.users || [];
    accessGroups.value = groupRes.groups || [];
    const mode = access.access_mode === "restricted" ? "restricted" : "public";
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
    ElMessage.error(e?.message || t("读取访问权限失败"));
  } finally {
    accessLoading.value = false;
  }
}

async function saveAccess() {
  accessSaving.value = true;
  try {
    const userIds = accessMode.value === "restricted" ? normalizeIds(accessUserIds.value) : [];
    const groupIds = accessMode.value === "restricted" ? normalizeIds(accessGroupIds.value) : [];
    const res = await api<{ access_mode: string; user_ids: number[]; group_ids: number[] }>(`/admin/games/${props.id}/access`, {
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
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存访问权限失败"));
  } finally {
    accessSaving.value = false;
  }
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

async function loadCompat() {
  compatLoading.value = true;
  try {
    const res = await api<{
      missing_modules: { module: string; count: number; last_at: number }[];
      runtime_config: { disable_cheat?: boolean };
      has_embedded_cheat?: boolean;
    }>(`/admin/games/${props.id}/compat`);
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
    await api(`/admin/games/${props.id}/compat`, {
      method: "PATCH",
      body: { disable_cheat: compatDisableCheat.value },
    });
    ElMessage.success(t("运行配置已保存"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存失败"));
  } finally {
    compatSaving.value = false;
  }
}

async function loadEvents(more = false) {
  eventsLoading.value = true;
  try {
    const level = eventLevel.value;
    const params = new URLSearchParams({ limit: "20" });
    if (level !== "all") params.set("level", level);
    if (more && events.value.length) params.set("before_id", String(events.value[events.value.length - 1].id));
    const res = await api<{ events: EventItem[] }>(`/admin/games/${props.id}/events?${params.toString()}`);
    const list = res.events || [];
    if (more) events.value = [...events.value, ...list];
    else events.value = list;
    eventsHasMore.value = list.length >= 20;
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取运行诊断失败"));
  } finally {
    eventsLoading.value = false;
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
    await api(`/admin/games/${props.id}/events`, { method: "DELETE" });
    events.value = [];
    eventsHasMore.value = false;
    ElMessage.success(t("运行诊断已清空"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("清空失败"));
  }
}

watch(
  () => props.detail,
  (d) => {
    if (!d.is_admin) return;
    events.value = d.events || [];
    eventsHasMore.value = (d.events?.length || 0) >= 20;
    eventLevel.value = "all";
    void loadCompat();
    void loadAccess();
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
          :disabled="detail.root_exists === false || isS3 || isSmb || isArchive"
          :title="isS3 || isSmb || isArchive ? t('已切换到对象存储或压缩包后不能再从本地原目录导入存档') : ''"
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
          v-if="!isS3 && !isSmb && !packOnRemote"
          type="primary"
          plain
          :loading="uploadStarting"
          :disabled="uploadActive || !canUpload"
          @click="startUpload"
        >
          <el-icon><Upload /></el-icon>
          <span>{{ t("上传到对象存储") }}</span>
        </el-button>
        <el-button type="primary" plain @click="openDownload">
          <el-icon><Download /></el-icon>
          <span>{{ t("下载游戏") }}</span>
        </el-button>
        <el-button :loading="storageChecking" @click="checkStorage">{{ t("检查存储可用性") }}</el-button>
      </div>
    </div>
    <div v-if="!isPack" class="pack-options">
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
      <span>{{ t("目标存储") }}</span>
      <strong class="pack-target">{{ packTargetText }}</strong>
    </div>
    <div v-if="canUpload && !isS3 && !isSmb && !packOnRemote" class="pack-options storage-target-options">
      <span>{{ t("上传到") }}</span>
      <el-select v-model="uploadBackendId" size="small" :disabled="uploadActive" style="min-width: 220px">
        <el-option v-for="b in uploadBackends" :key="b.id" :label="b.label" :value="b.id" />
      </el-select>
    </div>
    <dl class="kv">
      <div>
        <dt>{{ t("存储类型") }}</dt>
        <dd>
          <span class="storage-pill" :class="{ s3: isS3, pack: isArchive, smb: isSmbLocal }">{{ storageKindLabel }}</span>
        </dd>
      </div>
      <div>
        <dt>
          {{ isS3 || packOnS3 ? t("对象存储地址") : isSmb || packOnSMB ? t("SMB 地址") : isArchive ? t("压缩包路径") : t("原始目录") }}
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
    <p v-else-if="packOnS3" class="storage-switch-note">
      {{ t("该游戏当前从对象存储中的单个压缩包按需读取文件资源；云端存档仍保存在服务器数据库中。") }}
    </p>
    <p v-else-if="packOnSMB" class="storage-switch-note">
      {{ t("该游戏当前从 SMB 共享中的单个压缩包按需读取文件资源；云端存档仍保存在服务器数据库中。") }}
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
        <span class="upload-title">{{ t("转换为压缩包") }} · {{ packStatusLabel(packJob.status) }}</span>
        <span class="upload-target mono">{{ packJob.output_path }}</span>
        <el-button v-if="packActive" size="small" :loading="packCanceling" @click="cancelPack">{{ t("取消任务") }}</el-button>
      </div>
      <el-progress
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
      <div v-if="compatModules.length" class="compat-mods">
        <el-tag v-for="m in compatModules" :key="m.module" type="warning" effect="plain"> {{ m.module }} × {{ m.count }} </el-tag>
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
        <template v-if="downloadFormat === 'rmopk'">
          <template v-if="isPack">
            <el-checkbox v-model="downloadRawPack">{{ t("直接下载现有 .rmopk（不重新打包）") }}</el-checkbox>
            <p v-if="downloadRawPack" class="download-hint">
              {{ t("将直接流式发送当前 .rmopk 文件，忽略压缩模式、分块大小与压缩级别选项。") }}
            </p>
          </template>
          <div v-if="!downloadRawPack || !isPack" class="download-pack-grid">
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
.storage-pill.smb {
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
</style>
