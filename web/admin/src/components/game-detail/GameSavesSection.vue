<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Clock, Delete, Download, Files, Refresh, Upload, Warning } from "@element-plus/icons-vue";
import { api } from "../../api";
import { usePagination } from "../../pagination";
import type { GameDetail, Revision, SaveMeta } from "../../types";
import { t } from "../../i18n";
import { formatBytes, formatDateTime } from "../../format";
import { reasonLabel, saveSummary, slotLabel } from "../../save_labels";
import SaveInspectDialog from "./SaveInspectDialog.vue";

const props = defineProps<{ id: number; detail: GameDetail; page?: number; pageSize?: number }>();
const emit = defineEmits<{
  (e: "changed"): void;
  (e: "compare", payload: { title: string; url: string }): void;
  (e: "update:page", page: number): void;
  (e: "update:page-size", pageSize: number): void;
}>();

const fileInput = ref<HTMLInputElement | null>(null);
const importing = ref(false);
const deletingId = ref<number | null>(null);
const batchSaving = ref(false);
const selectedSaveIds = ref<number[]>([]);
const saveTable = ref<{ clearSelection: () => void } | null>(null);

const activeSaves = computed(() => (props.detail.saves || []).filter((s) => !s.deleted));
const activeSaveCount = computed(() => props.detail.saves_active_count ?? activeSaves.value.length);
const savesSource = computed(() => props.detail.saves || []);
const local = usePagination(savesSource, 50);
const serverPaged = computed(() => props.detail.saves_paged === true && typeof props.page === "number");
const savePage = computed({
  get: () => (serverPaged.value ? props.page! : local.page.value),
  set: (v: number) => {
    if (serverPaged.value) emit("update:page", v);
    else local.page.value = v;
  },
});
const savePageSize = computed({
  get: () => (serverPaged.value ? (props.pageSize ?? props.detail.saves_page_size ?? 50) : local.pageSize.value),
  set: (v: number) => {
    if (serverPaged.value) emit("update:page-size", v);
    else local.pageSize.value = v;
  },
});
const saveTotal = computed(() => (serverPaged.value ? (props.detail.saves_total ?? savesSource.value.length) : local.total.value));
const pagedSaves = computed(() => (serverPaged.value ? savesSource.value : local.paged.value));

function pickFiles() {
  fileInput.value?.click();
}

async function onFilesSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  input.value = "";
  if (!files.length) return;
  const fd = new FormData();
  for (const file of files) fd.append("files", file, file.name);
  importing.value = true;
  try {
    const res = await api<{ imported: { name: string }[]; skipped?: string[] }>(`/games/${props.id}/saves`, { method: "POST", body: fd });
    const skipped = res.skipped?.length || 0;
    ElMessage.success(
      skipped
        ? t("已导入 {n} 个存档文件，跳过 {s} 个非存档文件", { n: res.imported.length, s: skipped })
        : t("已导入 {n} 个存档文件", { n: res.imported.length })
    );
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("导入失败"));
  } finally {
    importing.value = false;
  }
}

function downloadSave(s: SaveMeta) {
  const a = document.createElement("a");
  a.href = `/api/v1/games/${props.id}/saves/${s.id}/download`;
  a.download = s.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
}

function exportAll() {
  const a = document.createElement("a");
  a.href = `/api/v1/games/${props.id}/saves/export`;
  a.download = "";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

function onSaveSelectionChange(rows: SaveMeta[]) {
  selectedSaveIds.value = rows.filter((r) => !r.deleted).map((r) => r.id);
}

function exportSelectedSaves() {
  if (!selectedSaveIds.value.length) {
    ElMessage.warning(t("请先勾选要导出的存档"));
    return;
  }
  const a = document.createElement("a");
  a.href = `/api/v1/games/${props.id}/saves/export?ids=${selectedSaveIds.value.join(",")}`;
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
      { type: "warning", confirmButtonText: t("删除"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  batchSaving.value = true;
  try {
    const res = await api<{ deleted: string[]; skipped: number[] }>(`/games/${props.id}/saves/batch-delete`, {
      method: "POST",
      body: { ids: selectedSaveIds.value },
    });
    ElMessage.success(t("已删除 {n} 个存档", { n: res.deleted.length }));
    selectedSaveIds.value = [];
    saveTable.value?.clearSelection();
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量删除失败"));
  } finally {
    batchSaving.value = false;
  }
}

async function deleteSave(s: SaveMeta) {
  try {
    await ElMessageBox.confirm(
      t("确定删除云端存档 “{name}” 吗？删除后游戏内的读档列表可能需要等 global 存档刷新，历史版本仍可在恢复窗口中找到。", { name: s.name }),
      t("删除存档"),
      { type: "warning", confirmButtonText: t("删除"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  deletingId.value = s.id;
  try {
    await api(`/games/${props.id}/saves/${s.id}`, { method: "DELETE" });
    ElMessage.success(t("已删除存档，历史记录仍保留"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除失败"));
  } finally {
    deletingId.value = null;
  }
}

const inspectVisible = ref(false);
const inspectSave = ref<SaveMeta | null>(null);

function openInspect(s: SaveMeta) {
  inspectSave.value = s;
  inspectVisible.value = true;
}

const historyVisible = ref(false);
const historyLoading = ref(false);
const historyFile = ref<SaveMeta | null>(null);
const revisions = ref<Revision[]>([]);
const historyError = ref("");
let historySeq = 0;

function resetHistory() {
  historySeq++;
  historyVisible.value = false;
  historyLoading.value = false;
  historyFile.value = null;
  revisions.value = [];
  historyError.value = "";
}

const gameIdentity = computed(() => `${props.id}:${props.detail.game?.id ?? 0}`);
watch(gameIdentity, (next, prev) => {
  if (next === prev) return;
  selectedSaveIds.value = [];
  savePage.value = 1;
  saveTable.value?.clearSelection();
  resetHistory();
});

async function openHistory(s: SaveMeta) {
  const seq = ++historySeq;
  const gameId = props.id;
  historyFile.value = s;
  revisions.value = [];
  historyError.value = "";
  historyVisible.value = true;
  historyLoading.value = true;
  try {
    const res = await api<{ revisions: Revision[] }>(`/games/${gameId}/saves/${s.id}/revisions`);
    if (seq !== historySeq || gameId !== props.id) return;
    revisions.value = res.revisions;
  } catch (e: any) {
    if (seq !== historySeq || gameId !== props.id) return;
    historyError.value = e?.message || t("读取历史版本失败");
    ElMessage.error(historyError.value);
  } finally {
    if (seq === historySeq) historyLoading.value = false;
  }
}

function downloadRevision(rev: Revision) {
  if (!historyFile.value) return;
  const a = document.createElement("a");
  a.href = `/api/v1/games/${props.id}/saves/${historyFile.value.id}/revisions/${rev.version}/download`;
  a.download = historyFile.value.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
}

function compareRevision(rev: Revision) {
  if (!historyFile.value) return;
  const idx = revisions.value.findIndex((r) => r.version === rev.version);
  const older = revisions.value[idx + 1];
  if (!older) {
    ElMessage.warning(t("没有更早的版本可以对比"));
    return;
  }
  emit("compare", {
    title: `${historyFile.value.name} · v${older.version} → v${rev.version}`,
    url: `/games/${props.id}/saves/${historyFile.value.id}/diff?from=${older.version}&to=${rev.version}`,
  });
}

async function restoreRevision(rev: Revision) {
  if (!historyFile.value) return;
  try {
    await ElMessageBox.confirm(
      t(
        "确定将 “{name}” 恢复到版本 v{version} 吗？当前内容会作为新版本保留在历史记录中，正在运行的游戏需要重新启动后才能读到恢复后的内容。",
        { name: historyFile.value.name, version: rev.version }
      ),
      t("恢复历史版本"),
      { type: "warning", confirmButtonText: t("恢复此版本"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  try {
    await api(`/games/${props.id}/saves/${historyFile.value.id}/restore`, { method: "POST", body: { version: rev.version } });
    ElMessage.success(t("已恢复到 v{version}", { version: rev.version }));
    historyVisible.value = false;
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("恢复失败"));
  }
}
</script>

<template>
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
        <el-button :disabled="!activeSaveCount" @click="exportAll">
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
        <el-button circle :title="t('刷新')" :aria-label="t('刷新')" @click="emit('changed')">
          <el-icon><Refresh /></el-icon>
        </el-button>
      </div>
    </div>

    <div class="caveat">
      <el-icon><Warning /></el-icon>
      <span>
        {{ t("提示：")
        }}{{
          t(
            "游戏内读档列表由 global 存档维护。单独删除或恢复某个槽位后，若游戏内列表没有立即变化，属于引擎的元数据缓存现象；整批导入 / 导出一致性更好。"
          )
        }}{{ t("覆盖存档会保留历史版本") }}（{{ detail.history_keep }}）。<template v-if="detail.history_file_max_bytes">{{
          t("单文件历史版本总大小上限：{size}。", { size: formatBytes(detail.history_file_max_bytes) })
        }}</template>
      </span>
    </div>

    <el-table
      ref="saveTable"
      v-if="detail.saves.length"
      :data="pagedSaves"
      row-key="id"
      style="width: 100%"
      @selection-change="onSaveSelectionChange"
    >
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
        <template #default="{ row }"
          ><span class="mono">v{{ row.version }}</span></template
        >
      </el-table-column>
      <el-table-column :label="t('更新时间')" width="175">
        <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
      </el-table-column>
      <el-table-column :label="t('操作')" width="310" fixed="right">
        <template #default="{ row }">
          <el-button link type="primary" :disabled="row.deleted" @click="openInspect(row)">
            {{ t("查看/编辑") }}
          </el-button>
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

    <SaveInspectDialog v-if="inspectSave" v-model="inspectVisible" :id="id" :save="inspectSave" @changed="emit('changed')" />

    <el-dialog v-model="historyVisible" :title="`${t('历史版本')} · ${historyFile?.name || ''}`" width="min(760px, 94vw)" append-to-body>
      <div v-loading="historyLoading" class="history-body">
        <p class="history-tip">{{ t("恢复历史版本会把该版本内容写回当前存档，并生成一个新的版本号；原当前内容不会被丢弃。") }}</p>
        <div v-if="historyError && !historyLoading" class="history-error" role="alert">
          <span>{{ historyError }}</span>
          <el-button size="small" :disabled="!historyFile" @click="historyFile && openHistory(historyFile)">{{ t("重试") }}</el-button>
        </div>
        <el-table v-else-if="revisions.length" :data="revisions" max-height="420">
          <el-table-column :label="t('版本')" width="82">
            <template #default="{ row }"
              ><span class="mono">v{{ row.version }}</span></template
            >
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
                >{{ t("对比") }}</el-button
              >
              <el-button link type="warning" @click="restoreRevision(row)">{{ t("恢复此版本") }}</el-button>
            </template>
          </el-table-column>
        </el-table>
        <div v-else-if="!historyLoading" class="empty-box small">
          <p>{{ t("暂无历史版本") }}</p>
        </div>
      </div>
    </el-dialog>
  </section>
</template>

<style scoped>
.saves-panel {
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
  background: var(--warn-soft);
  border: 1px solid var(--warn-border);
  color: var(--warn-text);
  font-size: 12.5px;
  line-height: 1.65;
}
.caveat .el-icon {
  margin-top: 3px;
  flex: none;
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
  color: var(--text-strong);
}
.save-summary {
  margin-top: 3px;
  color: var(--muted-strong);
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
  color: var(--danger-text);
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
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
.history-body {
  min-height: 120px;
}
.history-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 24px 4px;
  color: var(--danger-text);
  font-size: 13px;
}
.history-tip {
  margin: 0 0 13px;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.65;
}
@media (max-width: 700px) {
  .saves-panel {
    padding: 18px 16px;
  }
}
</style>
