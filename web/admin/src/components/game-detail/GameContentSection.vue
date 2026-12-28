<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { api } from "../../api";
import type { GameContentBackup, GameContentCheck, GameContentListResponse, GameContentVersion, GameDetail } from "../../types";
import { t } from "../../i18n";
import { formatBytes, formatDateTime } from "../../format";

const props = defineProps<{ id: number; detail: GameDetail }>();
const emit = defineEmits<{ (e: "changed"): void }>();

const versions = ref<GameContentVersion[]>([]);
const backups = ref<GameContentBackup[]>([]);
const compare = ref<{ fromLabel: string; toLabel: string; entries: { path: string; status: string }[] } | null>(null);
const compareFromId = ref<number | null>(null);
const compareToId = ref<number | null>(null);
const versionActionId = ref<number | null>(null);
const backupActionId = ref<number | null>(null);

function versionLabel(v: GameContentVersion): string {
  return `${v.version || "—"} · #${v.id} · ${formatDateTime(v.created_at)}`;
}

function buildContentDiff(oldFiles: GameContentVersion["files"], newFiles: GameContentVersion["files"]) {
  const oldMap = new Map((oldFiles || []).map((f) => [f.path, f.sha256]));
  const newMap = new Map((newFiles || []).map((f) => [f.path, f.sha256]));
  const paths = new Set<string>([...oldMap.keys(), ...newMap.keys()]);
  const entries: { path: string; status: string }[] = [];
  for (const p of [...paths].sort()) {
    const oldHash = oldMap.get(p);
    const newHash = newMap.get(p);
    if (oldHash === undefined) entries.push({ path: p, status: "added" });
    else if (newHash === undefined) entries.push({ path: p, status: "removed" });
    else if (oldHash !== newHash) entries.push({ path: p, status: "changed" });
  }
  return entries;
}

function compareVersions(fromId: number | null, toId: number | null) {
  const oldV = versions.value.find((v) => v.id === fromId);
  const newV = versions.value.find((v) => v.id === toId);
  if (!oldV || !newV) return;
  if (oldV.id === newV.id) {
    ElMessage.warning(t("请选择两个不同的版本"));
    return;
  }
  compare.value = {
    fromLabel: versionLabel(oldV),
    toLabel: versionLabel(newV),
    entries: buildContentDiff(oldV.files, newV.files),
  };
}

function compareWithLatest(v: GameContentVersion) {
  const latest = versions.value[0];
  if (!latest) return;
  compareFromId.value = v.id;
  compareToId.value = latest.id;
  compareVersions(v.id, latest.id);
}

async function editVersionNote(v: GameContentVersion) {
  let note: string;
  try {
    const res = await ElMessageBox.prompt(t("输入版本备注（最多 500 字），留空可清除备注。"), t("编辑版本备注"), {
      inputValue: v.note || "",
      confirmButtonText: t("保存"),
      cancelButtonText: t("取消"),
    });
    note = String(res.value || "").trim();
  } catch {
    return;
  }
  versionActionId.value = v.id;
  try {
    await api(`/admin/games/${props.id}/content/versions/${v.id}`, { method: "PATCH", body: { note } });
    ElMessage.success(t("已保存版本备注"));
    await load();
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存失败"));
  } finally {
    versionActionId.value = null;
  }
}

async function toggleVersionLock(v: GameContentVersion) {
  versionActionId.value = v.id;
  try {
    await api(`/admin/games/${props.id}/content/versions/${v.id}`, { method: "PATCH", body: { locked: !v.locked } });
    ElMessage.success(v.locked ? t("已解锁内容版本") : t("已锁定内容版本"));
    await load();
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存失败"));
  } finally {
    versionActionId.value = null;
  }
}

async function deleteVersion(v: GameContentVersion) {
  if (v.locked) return;
  try {
    await ElMessageBox.confirm(t("确定删除内容版本“{v}”吗？删除后不可恢复。", { v: versionLabel(v) }), t("删除内容版本"), {
      type: "warning",
      confirmButtonText: t("删除"),
      cancelButtonText: t("取消"),
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  versionActionId.value = v.id;
  try {
    await api(`/admin/games/${props.id}/content/versions/${v.id}`, { method: "DELETE" });
    ElMessage.success(t("已删除内容版本"));
    compare.value = null;
    await load();
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除失败"));
  } finally {
    versionActionId.value = null;
  }
}

async function deleteBackup(b: GameContentBackup) {
  try {
    await ElMessageBox.confirm(
      t("确定删除 {time} 的压缩包备份吗？删除后无法再回滚到该备份。", { time: formatDateTime(b.created_at) }),
      t("删除内容备份"),
      { type: "warning", confirmButtonText: t("删除"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  backupActionId.value = b.id;
  try {
    await api(`/admin/games/${props.id}/content/backups/${b.id}`, { method: "DELETE" });
    ElMessage.success(t("已删除内容备份"));
    await load();
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除失败"));
  } finally {
    backupActionId.value = null;
  }
}
const rollingBackId = ref<number | null>(null);
const gameVersion = ref("");
const loading = ref(true);
const checking = ref(false);
const applying = ref(false);
const error = ref("");
const checkResult = ref<GameContentCheck | null>(null);

const changedDiff = computed(() => (checkResult.value?.diff || []).filter((d) => d.status !== "unchanged"));

function diffLabel(status: string): string {
  if (status === "added") return t("新增");
  if (status === "removed") return t("移除");
  if (status === "changed") return t("已修改");
  return status;
}

function reasonLabel(reason: string): string {
  if (reason === "baseline") return t("基线");
  if (reason === "update") return t("更新");
  return reason;
}

function shortFingerprint(fp: string): string {
  return fp ? fp.slice(0, 12) : "";
}

async function load() {
  if (!props.detail.is_admin) return;
  loading.value = true;
  error.value = "";
  try {
    const res = await api<GameContentListResponse>(`/admin/games/${props.id}/content`);
    versions.value = res.versions || [];
    backups.value = res.backups || [];
    gameVersion.value = res.game_version || "";
    if (!versions.value.some((v) => v.id === compareFromId.value) || !versions.value.some((v) => v.id === compareToId.value)) {
      compareFromId.value = versions.value.length >= 2 ? versions.value[1].id : (versions.value[0]?.id ?? null);
      compareToId.value = versions.value[0]?.id ?? null;
    }
  } catch (e: any) {
    error.value = e?.message || t("读取内容版本失败");
  } finally {
    loading.value = false;
  }
}

async function check() {
  if (checking.value) return;
  checking.value = true;
  try {
    const res = await api<GameContentCheck>(`/admin/games/${props.id}/content/check`, { method: "POST" });
    checkResult.value = res;
    if (res.status === "baseline") {
      ElMessage.success(t("已记录当前内容为基线版本"));
      await load();
    } else if (res.status === "changed") {
      ElMessage.warning(t("检测到源内容有变化，共 {n} 项变更", { n: changedDiff.value.length }));
    } else {
      ElMessage.success(t("源内容与已记录版本一致"));
    }
  } catch (e: any) {
    ElMessage.error(e?.message || t("检查更新失败"));
  } finally {
    checking.value = false;
  }
}

let previousGameVersion = "";

async function apply() {
  if (applying.value) return;
  applying.value = true;
  try {
    previousGameVersion = gameVersion.value;
    const res = await api<GameContentCheck>(`/admin/games/${props.id}/content/apply`, { method: "POST" });
    checkResult.value = res;
    await load();
    if (res.status === "baseline") {
      ElMessage.success(t("已记录当前内容为基线版本"));
    } else if (res.status === "recorded") {
      ElMessage.success(t("已记录新内容版本"));
    } else {
      ElMessage.success(t("已是最新记录"));
    }
    if (res.status === "recorded" || res.game_version !== previousGameVersion) emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("记录版本失败"));
  } finally {
    applying.value = false;
  }
}

async function rollback(b: GameContentBackup) {
  try {
    await ElMessageBox.confirm(
      t("确定回滚到 {time} 的压缩包备份吗？当前内容会被替换并删除，游戏存储路径会切换到回滚后的压缩包。", {
        time: formatDateTime(b.created_at),
      }),
      t("回滚游戏内容"),
      { type: "warning", confirmButtonText: t("回滚"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  rollingBackId.value = b.id;
  try {
    await api(`/admin/games/${props.id}/content/rollback`, { method: "POST", body: { backup_id: b.id } });
    ElMessage.success(t("已回滚到所选压缩包备份"));
    checkResult.value = null;
    await load();
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("回滚失败"));
  } finally {
    rollingBackId.value = null;
  }
}

onMounted(() => {
  void load();
});
watch(
  () => props.id,
  () => {
    checkResult.value = null;
    void load();
  }
);
watch(
  () => props.detail.is_admin,
  (isAdmin) => {
    if (isAdmin) void load();
  }
);
</script>

<template>
  <section v-if="detail.is_admin" class="panel content-panel">
    <div class="content-head">
      <div>
        <h3>{{ t("内容版本") }}</h3>
        <p class="content-desc">
          {{ t("记录关键文件的指纹，用于检测游戏源内容是否更新并保留版本历史。") }}
          <span v-if="gameVersion">
            · {{ t("游戏版本") }} <code>{{ gameVersion }}</code>
          </span>
        </p>
      </div>
      <div class="content-actions">
        <el-button :loading="checking" @click="check">{{ t("检查更新") }}</el-button>
        <el-button type="primary" :loading="applying" @click="apply">{{ t("记录新版本") }}</el-button>
      </div>
    </div>

    <el-alert
      v-if="checkResult && checkResult.changed && changedDiff.length"
      type="warning"
      :closable="false"
      show-icon
      class="diff-alert"
      :title="t('以下为与最近记录版本的差异：')"
    >
      <ul class="diff-list">
        <li v-for="d in changedDiff" :key="d.path">
          <el-tag size="small" :type="d.status === 'added' ? 'success' : d.status === 'removed' ? 'danger' : 'warning'" effect="plain">{{
            diffLabel(d.status)
          }}</el-tag>
          <span class="mono">{{ d.path }}</span>
        </li>
      </ul>
    </el-alert>

    <el-table v-if="versions.length" :data="versions" size="small" style="width: 100%">
      <el-table-column :label="t('版本')" min-width="180">
        <template #default="{ row }">
          <span class="version-value">{{ row.version || "—" }}</span>
          <el-tag size="small" :type="row.reason === 'update' ? 'success' : 'info'" effect="plain" class="reason-tag">{{
            reasonLabel(row.reason)
          }}</el-tag>
          <el-tag v-if="row.locked" size="small" type="warning" effect="plain" class="reason-tag">{{ t("已锁定") }}</el-tag>
          <div v-if="row.note" class="version-note">{{ row.note }}</div>
        </template>
      </el-table-column>
      <el-table-column :label="t('指纹')" min-width="130">
        <template #default="{ row }"
          ><span class="mono">{{ shortFingerprint(row.fingerprint) }}</span></template
        >
      </el-table-column>
      <el-table-column :label="t('关键文件')" width="130">
        <template #default="{ row }">{{ t("{n} 个", { n: row.file_count }) }} · {{ formatBytes(row.total_bytes) }}</template>
      </el-table-column>
      <el-table-column :label="t('记录时间')" width="170">
        <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
      </el-table-column>
      <el-table-column :label="t('操作')" width="260">
        <template #default="{ row, $index }">
          <el-button v-if="$index > 0" link type="primary" @click="compareWithLatest(row)">{{ t("与最新对比") }}</el-button>
          <el-button link type="primary" :loading="versionActionId === row.id" @click="editVersionNote(row)">{{ t("备注") }}</el-button>
          <el-button link type="warning" :loading="versionActionId === row.id" @click="toggleVersionLock(row)">{{
            row.locked ? t("解锁") : t("锁定")
          }}</el-button>
          <el-button link type="danger" :disabled="row.locked" :loading="versionActionId === row.id" @click="deleteVersion(row)">{{
            t("删除")
          }}</el-button>
        </template>
      </el-table-column>
    </el-table>
    <div v-if="versions.length >= 2" class="compare-picker">
      <span class="content-desc">{{ t("任意两版本对比") }}</span>
      <select v-model="compareFromId" class="compare-select" :aria-label="t('基准版本')">
        <option v-for="v in versions" :key="v.id" :value="v.id">{{ versionLabel(v) }}</option>
      </select>
      <span>→</span>
      <select v-model="compareToId" class="compare-select" :aria-label="t('目标版本')">
        <option v-for="v in versions" :key="v.id" :value="v.id">{{ versionLabel(v) }}</option>
      </select>
      <el-button size="small" @click="compareVersions(compareFromId, compareToId)">{{ t("对比所选版本") }}</el-button>
    </div>
    <div v-if="compare" class="compare-block">
      <div class="compare-head">
        <strong>{{ t("版本 {from} → {to} 的差异", { from: compare.fromLabel, to: compare.toLabel }) }}</strong>
        <el-button link type="primary" @click="compare = null">{{ t("关闭") }}</el-button>
      </div>
      <div v-if="!compare.entries.length" class="content-desc">{{ t("关键文件完全一致") }}</div>
      <ul v-else class="diff-list">
        <li v-for="d in compare.entries" :key="d.path">
          <el-tag size="small" :type="d.status === 'added' ? 'success' : d.status === 'removed' ? 'danger' : 'warning'" effect="plain">{{
            diffLabel(d.status)
          }}</el-tag>
          <span class="mono">{{ d.path }}</span>
        </li>
      </ul>
    </div>
    <div v-if="error" class="content-state error">{{ error }}</div>
    <div v-else-if="loading" class="content-state">{{ t("正在读取…") }}</div>
    <div v-else-if="!versions.length" class="content-state">{{ t("还没有记录过内容版本，点击“检查更新”创建基线。") }}</div>

    <div v-if="backups.length" class="backup-block">
      <h4>{{ t("压缩包备份") }}</h4>
      <p class="content-desc">{{ t("替换压缩包内容前自动保存的旧压缩包，可用于回滚。") }}</p>
      <el-table :data="backups" size="small" style="width: 100%">
        <el-table-column :label="t('备份时间')" width="170">
          <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
        </el-table-column>
        <el-table-column :label="t('来源版本')" min-width="140">
          <template #default="{ row }">
            <div>{{ row.source_version || "—" }}</div>
            <div v-if="row.source_fingerprint" class="mono content-desc">{{ shortFingerprint(row.source_fingerprint) }}</div>
          </template>
        </el-table-column>
        <el-table-column :label="t('大小')" width="100">
          <template #default="{ row }">{{ formatBytes(row.size) }}</template>
        </el-table-column>
        <el-table-column :label="t('操作')" width="180">
          <template #default="{ row }">
            <el-button link type="primary" :loading="rollingBackId === row.id" @click="rollback(row)">{{ t("回滚到该备份") }}</el-button>
            <el-button link type="danger" :loading="backupActionId === row.id" @click="deleteBackup(row)">{{ t("删除") }}</el-button>
          </template>
        </el-table-column>
      </el-table>
    </div>
  </section>
</template>

<style scoped>
.content-panel {
  padding: 20px 24px;
  margin-bottom: 18px;
}
.content-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.content-head h3 {
  margin: 0;
  font-size: 15px;
}
.content-desc {
  margin: 5px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
}
.content-desc code {
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--surface-4);
  font-family: ui-monospace, Consolas, monospace;
  color: var(--muted-strong);
}
.content-actions {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
.diff-alert {
  margin-bottom: 12px;
}
.diff-list {
  margin: 6px 0 0;
  padding-left: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
}
.diff-list .mono {
  margin-left: 6px;
  word-break: break-all;
}
.version-value {
  font-weight: 600;
}
.reason-tag {
  margin-left: 6px;
}
.version-note {
  margin-top: 4px;
  color: var(--muted);
  font-size: 11.5px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}
.compare-picker {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 10px;
  font-size: 12px;
}
.compare-select {
  max-width: 220px;
  height: 28px;
  border-radius: 7px;
  border: 1px solid var(--line);
  background: var(--surface-input, var(--surface-2));
  color: var(--text);
  font-size: 12px;
  padding: 0 6px;
}
.content-state {
  padding: 14px 0;
  color: var(--muted);
  font-size: 12.5px;
}
.content-state.error {
  color: var(--danger-text);
}
.compare-block {
  margin-top: 10px;
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid var(--line);
  background: var(--surface-2);
}
.compare-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 6px;
  font-size: 12.5px;
}
.backup-block {
  margin-top: 16px;
}
.backup-block h4 {
  margin: 0;
  font-size: 13.5px;
}
@media (max-width: 620px) {
  .content-panel {
    padding: 16px;
  }
}
</style>
