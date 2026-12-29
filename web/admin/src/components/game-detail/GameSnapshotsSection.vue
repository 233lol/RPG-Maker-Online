<script setup lang="ts">
import { computed, reactive, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Camera, Delete, Download, Files, Refresh, RefreshLeft, Upload } from "@element-plus/icons-vue";
import { api } from "../../api";
import { usePagination } from "../../pagination";
import type { GameDetail, Snapshot } from "../../types";
import { t } from "../../i18n";
import { formatBytes, formatDateTime } from "../../format";

const props = defineProps<{ id: number; detail: GameDetail; page?: number; pageSize?: number }>();
const emit = defineEmits<{
  (e: "changed"): void;
  (e: "compare", payload: { title: string; url: string }): void;
  (e: "update:page", page: number): void;
  (e: "update:page-size", pageSize: number): void;
}>();

const snapshots = computed(() => props.detail.snapshots || []);
const activeSaves = computed(() => (props.detail.saves || []).filter((s) => !s.deleted));
const activeSaveCount = computed(() => props.detail.saves_active_count ?? activeSaves.value.length);
const activeSaveBytes = computed(() => props.detail.saves_active_bytes ?? activeSaves.value.reduce((sum, s) => sum + s.size, 0));
const local = usePagination(snapshots, 50);
const serverPaged = computed(() => props.detail.snapshots_paged === true && typeof props.page === "number");
const snapshotPage = computed({
  get: () => (serverPaged.value ? props.page! : local.page.value),
  set: (v: number) => {
    if (serverPaged.value) emit("update:page", v);
    else local.page.value = v;
  },
});
const snapshotPageSize = computed({
  get: () => (serverPaged.value ? (props.pageSize ?? props.detail.snapshots_page_size ?? 50) : local.pageSize.value),
  set: (v: number) => {
    if (serverPaged.value) emit("update:page-size", v);
    else local.pageSize.value = v;
  },
});
const snapshotTotal = computed(() => (serverPaged.value ? (props.detail.snapshots_total ?? snapshots.value.length) : local.total.value));
const pagedSnapshots = computed(() => (serverPaged.value ? snapshots.value : local.paged.value));

const dialogVisible = ref(false);
const saving = ref(false);
const form = reactive({ name: "", note: "" });
const busyId = ref<number | null>(null);
const restoringId = ref<number | null>(null);
const snapshotImportInput = ref<HTMLInputElement | null>(null);
const snapshotImporting = ref(false);

function openCreate() {
  form.name = "";
  form.note = "";
  dialogVisible.value = true;
}

function pickSnapshotImport() {
  snapshotImportInput.value?.click();
}

async function onSnapshotImportSelected(event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  snapshotImporting.value = true;
  try {
    const fd = new FormData();
    fd.append("file", file, file.name);
    const res = await api<{ snapshot: Snapshot }>(`/games/${props.id}/snapshots/import`, { method: "POST", body: fd });
    ElMessage.success(t("已导入快照：{name}", { name: res.snapshot.name }));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("导入快照失败"));
  } finally {
    snapshotImporting.value = false;
  }
}

async function createSnapshot() {
  saving.value = true;
  try {
    await api(`/games/${props.id}/snapshots`, {
      method: "POST",
      body: { name: form.name.trim(), note: form.note.trim() },
    });
    ElMessage.success(t("快照已创建"));
    dialogVisible.value = false;
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("创建快照失败"));
  } finally {
    saving.value = false;
  }
}

async function restoreSnapshot(s: Snapshot) {
  try {
    await ElMessageBox.confirm(
      t(
        "确定把云端存档整体回滚到快照“{name}”吗？快照中包含的 {n} 个文件会恢复为当时内容，快照之后新增的存档会被删除（历史版本仍保留）；正在运行的游戏需要重新启动。",
        { name: s.name, n: s.file_count }
      ),
      t("回滚存档快照"),
      { type: "warning", confirmButtonText: t("回滚到此快照"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  restoringId.value = s.id;
  try {
    const res = await api<{ restored: string[]; removed: string[] }>(`/games/${props.id}/snapshots/${s.id}/restore`, { method: "POST" });
    const parts = [t("恢复 {n} 个文件", { n: res.restored.length })];
    if (res.removed.length) parts.push(t("移除 {n} 个快照之后新增的文件", { n: res.removed.length }));
    ElMessage.success(t("已回滚快照：{summary}", { summary: parts.join(t("，")) }));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("回滚快照失败"));
  } finally {
    restoringId.value = null;
  }
}

const filesVisible = ref(false);
const filesSnapshot = ref<Snapshot | null>(null);
const snapshotFiles = ref<{ name: string; size: number; version: number }[]>([]);
const filesLoading = ref(false);
const fileBusy = ref("");

async function openSnapshotFiles(s: Snapshot) {
  filesSnapshot.value = s;
  snapshotFiles.value = [];
  filesVisible.value = true;
  filesLoading.value = true;
  try {
    const res = await api<{ files: { name: string; size: number; version: number }[] }>(
      `/games/${props.id}/snapshots/${s.id}/files`
    );
    snapshotFiles.value = res.files || [];
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取快照文件失败"));
  } finally {
    filesLoading.value = false;
  }
}

function downloadSnapshotFile(name: string) {
  if (!filesSnapshot.value) return;
  const a = document.createElement("a");
  a.href = `/api/v1/games/${props.id}/snapshots/${filesSnapshot.value.id}/file?name=${encodeURIComponent(name)}`;
  a.download = "";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

async function restoreSnapshotFile(file: { name: string; size: number; version: number }) {
  const s = filesSnapshot.value;
  if (!s) return;
  try {
    await ElMessageBox.confirm(
      t("确定把快照“{name}”中的 {file} 恢复为当前存档吗？将生成一个新版本，其他存档不受影响。", {
        name: s.name,
        file: file.name,
      }),
      t("恢复单个存档文件"),
      { type: "warning", confirmButtonText: t("恢复"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  fileBusy.value = file.name;
  try {
    const res = await api<{ restored: boolean; version: number }>(
      `/games/${props.id}/snapshots/${s.id}/restore-file`,
      { method: "POST", body: { name: file.name } }
    );
    if (res.restored) {
      ElMessage.success(t("已恢复存档文件：{name} (v{version})", { name: file.name, version: res.version }));
    } else {
      ElMessage.info(t("存档内容与快照一致"));
    }
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("恢复快照文件失败"));
  } finally {
    fileBusy.value = "";
  }
}

function downloadSnapshot(s: Snapshot) {
  const a = document.createElement("a");
  a.href = `/api/v1/games/${props.id}/snapshots/${s.id}/download`;
  a.download = "";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

async function deleteSnapshot(s: Snapshot) {
  const msg = s.locked
    ? t("快照“{name}”已锁定，确定强制删除吗？已回滚到该快照的存档内容不会受影响，但该快照将无法再次恢复。", { name: s.name })
    : t("确定删除快照“{name}”吗？已回滚到该快照的存档内容不会受影响，但该快照将无法再次恢复。", { name: s.name });
  try {
    await ElMessageBox.confirm(msg, s.locked ? t("删除已锁定快照") : t("删除快照"), {
      type: "warning",
      confirmButtonText: s.locked ? t("强制删除") : t("删除"),
      cancelButtonText: t("取消"),
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  busyId.value = s.id;
  try {
    await api(`/games/${props.id}/snapshots/${s.id}${s.locked ? "?force=1" : ""}`, { method: "DELETE" });
    ElMessage.success(t("快照已删除"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除快照失败"));
  } finally {
    busyId.value = null;
  }
}

const table = ref<{ clearSelection: () => void } | null>(null);
const selectedIds = ref<number[]>([]);
const selectedLockedCount = ref(0);
const batchSaving = ref(false);

function onSelectionChange(rows: Snapshot[]) {
  selectedIds.value = rows.map((r) => r.id);
  selectedLockedCount.value = rows.filter((r) => r.locked).length;
}

async function batchDelete() {
  if (!selectedIds.value.length) {
    ElMessage.warning(t("请先勾选要删除的快照"));
    return;
  }
  const locked = selectedLockedCount.value;
  const msg = locked
    ? t("选中的快照中有 {n} 个已锁定，将继续删除其余快照吗？已锁定的快照会被跳过。", { n: locked })
    : t("确定批量删除选中的 {n} 个快照吗？该操作无法撤销。", { n: selectedIds.value.length });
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
    const res = await api<{ deleted: number[]; locked: number[] }>(`/games/${props.id}/snapshots/batch-delete`, {
      method: "POST",
      body: { ids: selectedIds.value, force: false },
    });
    if (res.locked.length) {
      ElMessage.warning(t("已删除 {d} 个快照，跳过 {l} 个已锁定快照", { d: res.deleted.length, l: res.locked.length }));
    } else {
      ElMessage.success(t("已删除 {n} 个快照", { n: res.deleted.length }));
    }
    selectedIds.value = [];
    selectedLockedCount.value = 0;
    table.value?.clearSelection();
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量删除失败"));
  } finally {
    batchSaving.value = false;
  }
}

const editVisible = ref(false);
const editSaving = ref(false);
const editCache = reactive({ id: 0, name: "", note: "", locked: false });

function openEdit(s: Snapshot) {
  editCache.id = s.id;
  editCache.name = s.name;
  editCache.note = s.note || "";
  editCache.locked = s.locked;
  editVisible.value = true;
}

async function saveEdit() {
  if (!editCache.name.trim()) {
    ElMessage.warning(t("请输入快照名称"));
    return;
  }
  editSaving.value = true;
  try {
    await api(`/games/${props.id}/snapshots/${editCache.id}`, {
      method: "PATCH",
      body: { name: editCache.name.trim(), note: editCache.note.trim(), locked: editCache.locked },
    });
    ElMessage.success(t("快照已更新"));
    editVisible.value = false;
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存快照失败"));
  } finally {
    editSaving.value = false;
  }
}

async function toggleLock(s: Snapshot) {
  busyId.value = s.id;
  try {
    await api(`/games/${props.id}/snapshots/${s.id}`, { method: "PATCH", body: { locked: !s.locked } });
    ElMessage.success(s.locked ? t("已解锁快照") : t("已锁定快照"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    busyId.value = null;
  }
}

const compareVisible = ref(false);
const diffFrom = ref<number | null>(null);
const diffTo = ref<number | null>(null);

function startCompare() {
  if (!diffFrom.value || !diffTo.value) {
    ElMessage.warning(t("请选择两个快照"));
    return;
  }
  if (diffFrom.value === diffTo.value) {
    ElMessage.warning(t("请选择两个不同的快照"));
    return;
  }
  const fromSnap = snapshots.value.find((s) => s.id === diffFrom.value);
  const toSnap = snapshots.value.find((s) => s.id === diffTo.value);
  compareVisible.value = false;
  emit("compare", {
    title: `${fromSnap?.name || ""} → ${toSnap?.name || ""}`,
    url: `/games/${props.id}/snapshots/diff?from=${diffFrom.value}&to=${diffTo.value}`,
  });
}

function openCompare() {
  const list = snapshots.value;
  if (list.length < 2) {
    ElMessage.warning(t("至少需要两个快照才能对比"));
    return;
  }
  diffTo.value = list[0].id;
  diffFrom.value = list[1].id;
  compareVisible.value = true;
}

function compareWith(s: Snapshot) {
  const list = snapshots.value;
  const idx = list.findIndex((x) => x.id === s.id);
  if (idx < 0 || list.length < 2) return;
  const other = idx + 1 < list.length ? list[idx + 1] : list[idx - 1];
  if (other.created_at <= s.created_at) {
    diffFrom.value = other.id;
    diffTo.value = s.id;
  } else {
    diffFrom.value = s.id;
    diffTo.value = other.id;
  }
  compareVisible.value = true;
}
</script>

<template>
  <section class="panel snapshots-panel">
    <div class="section-head">
      <div>
        <h2>{{ t("存档快照") }}</h2>
        <p>
          {{
            t(
              "把当前全部云端存档冻结为一个时间点，可随时整包下载或回滚。快照独立保存，每个游戏最多 {n} 个；带“自动”标记的是系统定时创建的快照。",
              { n: detail.snapshot_limit }
            )
          }}
        </p>
        <p v-if="detail.auto_snapshot_max_bytes">
          {{
            t("自动快照总大小上限：{size}；超出时优先清理最旧的未锁定自动快照，始终保留最近一次自动快照。", {
              size: formatBytes(detail.auto_snapshot_max_bytes),
            })
          }}
        </p>
      </div>
      <div class="section-actions">
        <input
          ref="snapshotImportInput"
          type="file"
          accept=".zip,application/zip"
          class="hidden-input"
          @change="onSnapshotImportSelected"
        />
        <el-button :loading="snapshotImporting" :title="t('从导出的快照 zip 恢复为新的快照')" @click="pickSnapshotImport">
          <el-icon><Upload /></el-icon>
          <span>{{ t("导入快照") }}</span>
        </el-button>
        <el-button v-if="snapshots.length >= 2" plain @click="openCompare">
          <el-icon><Files /></el-icon>
          <span>{{ t("对比快照") }}</span>
        </el-button>
        <el-button v-if="selectedIds.length" type="danger" plain :loading="batchSaving" @click="batchDelete">
          <el-icon><Delete /></el-icon>
          <span>{{ t("删除所选") }} ({{ selectedIds.length }})</span>
        </el-button>
        <el-button type="primary" plain :disabled="!activeSaveCount" @click="openCreate">
          <el-icon><Camera /></el-icon>
          <span>{{ t("创建快照") }}</span>
        </el-button>
        <el-button circle :title="t('刷新')" :aria-label="t('刷新')" @click="emit('changed')">
          <el-icon><Refresh /></el-icon>
        </el-button>
      </div>
    </div>

    <el-table
      ref="table"
      v-if="snapshots.length"
      :data="pagedSnapshots"
      row-key="id"
      style="width: 100%"
      @selection-change="onSelectionChange"
    >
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
      <el-table-column :label="t('操作')" width="290" fixed="right">
        <template #default="{ row }">
          <el-button link type="primary" @click="openSnapshotFiles(row)">
            <el-icon><Files /></el-icon>{{ t("文件") }}
          </el-button>
          <el-button link type="warning" :loading="restoringId === row.id" @click="restoreSnapshot(row)">
            <el-icon><RefreshLeft /></el-icon>{{ t("回滚") }}
          </el-button>
          <el-button link type="primary" @click="downloadSnapshot(row)">
            <el-icon><Download /></el-icon>{{ t("下载") }}
          </el-button>
          <el-button v-if="snapshots.length >= 2" link type="primary" @click="compareWith(row)">
            <el-icon><Files /></el-icon>{{ t("对比") }}
          </el-button>
          <el-button link type="primary" @click="openEdit(row)">{{ t("编辑") }}</el-button>
          <el-button link :type="row.locked ? 'warning' : 'info'" @click="toggleLock(row)">
            {{ row.locked ? t("解锁") : t("锁定") }}
          </el-button>
          <el-button link type="danger" :loading="busyId === row.id" @click="deleteSnapshot(row)">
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

    <el-dialog v-model="filesVisible" :title="t('快照文件')" width="min(640px, 94vw)" append-to-body>
      <p class="history-tip">
        {{ t("查看快照中的存档文件，可单独下载或恢复到当前云端存档。") }}
        <template v-if="filesSnapshot"> · {{ filesSnapshot.name }}</template>
      </p>
      <div v-if="filesLoading" class="muted">{{ t("正在读取…") }}</div>
      <div v-else-if="!snapshotFiles.length" class="empty-box small">{{ t("快照中没有存档文件") }}</div>
      <el-table v-else :data="snapshotFiles" size="small" style="width: 100%">
        <el-table-column prop="name" :label="t('文件名')" min-width="200" show-overflow-tooltip />
        <el-table-column :label="t('大小')" width="100">
          <template #default="{ row }">{{ formatBytes(row.size) }}</template>
        </el-table-column>
        <el-table-column :label="t('操作')" width="170" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="downloadSnapshotFile(row.name)">{{ t("下载") }}</el-button>
            <el-button link type="warning" :loading="fileBusy === row.name" @click="restoreSnapshotFile(row)">
              {{ t("恢复") }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
      <template #footer>
        <el-button @click="filesVisible = false">{{ t("关闭") }}</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="compareVisible" :title="t('对比快照')" width="min(520px, 94vw)" append-to-body>
      <p class="history-tip">{{ t("选择两个快照，查看期间新增、移除或修改的存档文件及进度变化。") }}</p>
      <el-form label-width="72px">
        <el-form-item :label="t('较早快照')">
          <el-select v-model="diffFrom" style="width: 100%">
            <el-option v-for="s in snapshots" :key="s.id" :label="`${s.name} · ${formatDateTime(s.created_at)}`" :value="s.id" />
          </el-select>
        </el-form-item>
        <el-form-item :label="t('较新快照')">
          <el-select v-model="diffTo" style="width: 100%">
            <el-option v-for="s in snapshots" :key="s.id" :label="`${s.name} · ${formatDateTime(s.created_at)}`" :value="s.id" />
          </el-select>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="compareVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" @click="startCompare">{{ t("开始对比") }}</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="editVisible" :title="t('编辑快照')" width="min(520px, 94vw)" append-to-body>
      <el-form label-position="top">
        <el-form-item :label="t('快照名称')">
          <el-input v-model="editCache.name" maxlength="120" show-word-limit />
        </el-form-item>
        <el-form-item :label="t('备注')">
          <el-input v-model="editCache.note" type="textarea" :rows="3" maxlength="500" show-word-limit />
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="editCache.locked">{{ t("锁定此快照（自动清理与手动淘汰都会跳过它）") }}</el-checkbox>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="editVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="editSaving" @click="saveEdit">{{ t("保存") }}</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="dialogVisible" :title="t('创建存档快照')" width="min(520px, 94vw)" append-to-body>
      <el-form label-position="top" @submit.prevent>
        <el-form-item :label="t('快照名称（可选）')">
          <el-input v-model="form.name" maxlength="120" show-word-limit :placeholder="t('例如：第三章通关前（留空则按当前时间命名）')" />
        </el-form-item>
        <el-form-item :label="t('备注（可选）')">
          <el-input
            v-model="form.note"
            type="textarea"
            :rows="3"
            maxlength="500"
            show-word-limit
            :placeholder="t('记录这个时间点的进度或目的')"
          />
        </el-form-item>
      </el-form>
      <p class="history-tip">
        {{
          t("将冻结当前的 {n} 个云端存档文件（共 {s}）。快照不会随历史版本清理而丢失。", {
            n: activeSaveCount,
            s: formatBytes(activeSaveBytes),
          })
        }}
      </p>
      <template #footer>
        <el-button @click="dialogVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="saving" @click="createSnapshot">{{ t("创建快照") }}</el-button>
      </template>
    </el-dialog>
  </section>
</template>

<style scoped>
.hidden-input {
  display: none;
}

.snapshots-panel {
  padding: 22px 24px 24px;
  margin-bottom: 18px;
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
  margin-bottom: 14px;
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
.snap-name {
  font-size: 13.5px;
  font-weight: 700;
  color: var(--text-strong);
  word-break: break-word;
}
.snap-note {
  margin-top: 3px;
  color: var(--muted);
  font-size: 12px;
  line-height: 1.5;
  word-break: break-word;
}
.table-pager {
  display: flex;
  justify-content: flex-end;
  margin-top: 12px;
  max-width: 100%;
  overflow-x: auto;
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
.history-tip {
  margin: 0 0 13px;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.65;
}
@media (max-width: 700px) {
  .snapshots-panel {
    padding: 18px 16px;
  }
}
</style>
