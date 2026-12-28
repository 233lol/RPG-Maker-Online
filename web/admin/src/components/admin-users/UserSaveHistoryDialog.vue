<script setup lang="ts">
import { ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { api } from "../../api";
import type { Revision, SaveMeta } from "../../types";
import { t } from "../../i18n";
import { formatBytes, formatDateTime } from "../../format";

const props = defineProps<{ userId: number; gameId: number | null; file: SaveMeta | null; request: number }>();
const emit = defineEmits<{ restored: [] }>();
const visible = defineModel<boolean>({ required: true });

const loading = ref(false);
const revisions = ref<Revision[]>([]);
const error = ref("");
let loadSeq = 0;

watch(
  () => [visible.value, props.file, props.request] as const,
  ([open]) => {
    if (open && props.file && props.gameId !== null) {
      void loadHistory(props.file);
      return;
    }
    loadSeq++;
    loading.value = false;
    revisions.value = [];
    error.value = "";
  }
);

function basePath(): string {
  return `/admin/users/${props.userId}/games/${props.gameId}`;
}

async function loadHistory(file: SaveMeta) {
  const seq = ++loadSeq;
  const game = props.gameId;
  if (game === null) return;
  loading.value = true;
  error.value = "";
  revisions.value = [];
  try {
    const res = await api<{ revisions: Revision[] }>(`${basePath()}/saves/${file.id}/revisions`);
    if (seq !== loadSeq || game !== props.gameId) return;
    revisions.value = res.revisions;
  } catch (e: any) {
    if (seq !== loadSeq || game !== props.gameId) return;
    error.value = e?.message || t("读取历史版本失败");
    ElMessage.error(error.value);
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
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

function downloadRevision(rev: Revision) {
  if (!props.file) return;
  window.location.href = `/api/v1${basePath()}/saves/${props.file.id}/revisions/${rev.version}/download`;
}

async function restoreRevision(rev: Revision) {
  const file = props.file;
  if (!file) return;
  try {
    await ElMessageBox.confirm(
      t("确定将 “{name}” 恢复为 v{version} 吗？会生成一个新版本，当前内容仍保留在历史中。", {
        name: file.name,
        version: rev.version,
      }),
      t("恢复历史版本"),
      { type: "warning", confirmButtonText: t("恢复"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  try {
    await api(`${basePath()}/saves/${file.id}/restore`, { method: "POST", body: { version: rev.version } });
    ElMessage.success(t("已恢复历史版本"));
    await loadHistory(file);
    emit("restored");
  } catch (e: any) {
    ElMessage.error(e?.message || t("恢复失败"));
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="`${t('历史版本')} · ${file?.name || ''}`" width="min(760px, 94vw)" append-to-body>
    <div v-loading="loading" class="history-body">
      <p class="history-tip">{{ t("恢复历史版本会把该版本内容写回目标用户的当前存档，并生成一个新的版本号；当前内容不会被丢弃。") }}</p>
      <div v-if="error && !loading" class="history-error" role="alert">
        <span>{{ error }}</span>
        <el-button size="small" :disabled="!file" @click="file && loadHistory(file)">{{ t("重试") }}</el-button>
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
          <template #default="{ row }">{{ reasonLabel(row.reason) }}</template>
        </el-table-column>
        <el-table-column :label="t('操作')" min-width="150">
          <template #default="{ row }">
            <el-button link type="primary" @click="downloadRevision(row)">{{ t("下载") }}</el-button>
            <el-button link type="warning" @click="restoreRevision(row)">{{ t("恢复此版本") }}</el-button>
          </template>
        </el-table-column>
      </el-table>
      <div v-else-if="!loading" class="empty-inline">{{ t("暂无历史版本") }}</div>
    </div>
  </el-dialog>
</template>

<style scoped>
.history-body {
  min-height: 120px;
}
.history-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 18px 4px;
  color: var(--danger-text);
  font-size: 13px;
}
.history-tip {
  margin: 0 0 13px;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.65;
}
.mono {
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 12px;
}
.empty-inline {
  padding: 26px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
</style>
