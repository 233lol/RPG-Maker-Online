<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Download, Refresh, RefreshLeft, Upload } from "@element-plus/icons-vue";
import { api } from "../../api";
import { t } from "../../i18n";
import { formatBytes, formatDateTime } from "../../format";

const props = defineProps<{ id: number }>();
const emit = defineEmits<{ (e: "changed"): void }>();

interface StorageEntry {
  key: string;
  value?: string;
  version: number;
  deleted?: boolean;
}
interface HistoryEntry {
  id: number;
  key: string;
  version: number;
  size: number;
  deleted: boolean;
  created_at: number;
}

const entries = ref<StorageEntry[]>([]);
const history = ref<HistoryEntry[]>([]);
const loading = ref(true);
const importing = ref(false);
const restoringId = ref<number | null>(null);
const importInput = ref<HTMLInputElement | null>(null);
const totalBytes = computed(() => entries.value.reduce((sum, e) => sum + (e.value ? new Blob([e.value]).size : 0), 0));

async function load() {
  loading.value = true;
  try {
    const [cur, hist] = await Promise.all([
      api<{ entries: StorageEntry[] }>(`/games/${props.id}/storage`),
      api<{ entries: HistoryEntry[] }>(`/games/${props.id}/storage/history?limit=100`),
    ]);
    entries.value = cur.entries || [];
    history.value = hist.entries || [];
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取插件存储失败"));
  } finally {
    loading.value = false;
  }
}

function exportStorage() {
  const a = document.createElement("a");
  a.href = `/api/v1/games/${props.id}/storage/export`;
  a.download = "";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

function pickImport() {
  importInput.value?.click();
}

async function onImportSelected(event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  if (file.size > 8 * 1024 * 1024) {
    ElMessage.error(t("导入文件过大"));
    return;
  }
  let parsed: any;
  try {
    parsed = JSON.parse(await file.text());
  } catch {
    ElMessage.error(t("导入文件格式错误"));
    return;
  }
  const list = Array.isArray(parsed?.entries) ? parsed.entries : Array.isArray(parsed) ? parsed : [];
  if (!list.length) {
    ElMessage.warning(t("导入文件中没有插件存储条目"));
    return;
  }
  try {
    await ElMessageBox.confirm(
      t("将导入 {n} 个插件存储条目并覆盖同名键，未出现在文件中的键保持不变。", { n: list.length }),
      t("导入插件存储"),
      { type: "warning", confirmButtonText: t("导入"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  importing.value = true;
  try {
    await api(`/games/${props.id}/storage/import`, {
      method: "POST",
      body: { entries: list.map((e: any) => ({ key: String(e?.key ?? ""), value: String(e?.value ?? "") })) },
    });
    ElMessage.success(t("插件存储已导入"));
    await load();
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("导入插件存储失败"));
  } finally {
    importing.value = false;
  }
}

async function restoreHistory(item: HistoryEntry) {
  try {
    await ElMessageBox.confirm(
      t("确定将键“{key}”恢复到历史版本 v{v} 吗？当前内容会作为新版本保存，不影响其他键。", {
        key: item.key,
        v: item.version,
      }),
      t("恢复插件存储历史"),
      { type: "warning", confirmButtonText: t("恢复"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  restoringId.value = item.id;
  try {
    await api(`/games/${props.id}/storage/history/${item.id}/restore`, { method: "POST" });
    ElMessage.success(t("已恢复插件存储历史版本"));
    await load();
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("恢复插件存储历史失败"));
  } finally {
    restoringId.value = null;
  }
}

onMounted(() => void load());
watch(
  () => props.id,
  () => void load()
);
</script>

<template>
  <section class="panel storage-section">
    <div class="section-head">
      <div>
        <h2>{{ t("插件存储") }}</h2>
        <p>
          {{
            t("插件写入 localStorage / IndexedDB 的云端数据；可导出为 JSON，或从导出文件导入、恢复任意历史版本。")
          }}
        </p>
        <p v-if="entries.length" class="storage-summary">
          {{ t("{n} 个键 · {size}", { n: entries.length, size: formatBytes(totalBytes) }) }}
        </p>
      </div>
      <div class="section-actions">
        <input ref="importInput" type="file" accept=".json,application/json" class="hidden-input" @change="onImportSelected" />
        <el-button :loading="importing" @click="pickImport">
          <el-icon><Upload /></el-icon>
          <span>{{ t("导入插件存储") }}</span>
        </el-button>
        <el-button :disabled="!entries.length" @click="exportStorage">
          <el-icon><Download /></el-icon>
          <span>{{ t("导出插件存储") }}</span>
        </el-button>
        <el-button circle :loading="loading" :title="t('刷新')" :aria-label="t('刷新')" @click="load()">
          <el-icon><Refresh /></el-icon>
        </el-button>
      </div>
    </div>

    <div v-if="entries.length" class="storage-table-wrap">
      <el-table :data="entries" size="small" max-height="240" style="width: 100%">
        <el-table-column prop="key" :label="t('键')" min-width="220" show-overflow-tooltip />
        <el-table-column prop="version" :label="t('版本')" width="80" />
      </el-table>
    </div>
    <div v-else-if="!loading" class="storage-empty">{{ t("该游戏还没有插件存储数据。") }}</div>

    <div class="history-head">
      <h3>{{ t("插件存储历史") }}</h3>
      <span class="history-count">{{ t("最近 {n} 条", { n: history.length }) }}</span>
    </div>
    <el-table v-if="history.length" :data="history" size="small" max-height="300" style="width: 100%">
      <el-table-column prop="key" :label="t('键')" min-width="220" show-overflow-tooltip />
      <el-table-column :label="t('版本')" width="80">
        <template #default="{ row }">v{{ row.version }}</template>
      </el-table-column>
      <el-table-column :label="t('大小')" width="100">
        <template #default="{ row }">{{ formatBytes(row.size) }}</template>
      </el-table-column>
      <el-table-column :label="t('更新时间')" width="170">
        <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
      </el-table-column>
      <el-table-column :label="t('操作')" width="110" fixed="right">
        <template #default="{ row }">
          <el-button link type="warning" :loading="restoringId === row.id" @click="restoreHistory(row)">
            <el-icon><RefreshLeft /></el-icon>{{ t("恢复") }}
          </el-button>
        </template>
      </el-table-column>
    </el-table>
    <div v-else-if="!loading" class="storage-empty">{{ t("还没有插件存储历史记录。") }}</div>
  </section>
</template>

<style scoped>
.storage-section {
  padding: 20px 22px;
  margin-bottom: 18px;
}
.storage-summary {
  color: var(--faint);
  font-size: 12px;
  margin-top: 4px;
}
.storage-table-wrap {
  margin-top: 12px;
}
.storage-empty {
  color: var(--muted);
  font-size: 13px;
  padding: 12px 0;
}
.history-head {
  display: flex;
  align-items: baseline;
  gap: 8px;
  margin: 18px 0 8px;
  padding-top: 14px;
  border-top: 1px solid var(--line);
}
.history-head h3 {
  margin: 0;
  font-size: 13.5px;
}
.history-count {
  color: var(--faint);
  font-size: 12px;
}
@media (max-width: 700px) {
  .storage-section {
    padding: 16px;
  }
}
</style>
