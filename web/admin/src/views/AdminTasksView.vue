<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from "vue";
import { ElMessage } from "element-plus";
import { Refresh } from "@element-plus/icons-vue";
import { api } from "../api";
import type { AdminTask, AdminTasksResponse } from "../types";
import { t } from "../i18n";
import { formatDateTime } from "../format";

const loading = ref(true);
const error = ref("");
const tasks = ref<AdminTask[]>([]);
const counts = ref<AdminTasksResponse["counts"]>({ total: 0, running: 0, failed: 0, scan: 0, health: 0, pack: 0, upload: 0 });
const kindFilter = ref("all");
const statusFilter = ref("all");
const cancelingId = ref("");
let pollTimer: ReturnType<typeof setInterval> | null = null;

async function load() {
  error.value = "";
  try {
    const params = new URLSearchParams();
    if (kindFilter.value !== "all") params.set("kind", kindFilter.value);
    if (statusFilter.value !== "all") params.set("status", statusFilter.value);
    const qs = params.toString();
    const res = await api<AdminTasksResponse>(`/admin/tasks${qs ? `?${qs}` : ""}`);
    tasks.value = res.tasks || [];
    if (res.counts) counts.value = res.counts;
  } catch (e: any) {
    error.value = e?.message || t("读取后台任务失败");
  } finally {
    loading.value = false;
  }
}

function kindLabel(kind: string): string {
  if (kind === "scan") return t("扫描任务");
  if (kind === "health") return t("健康检查");
  if (kind === "pack") return t("压缩包转换");
  if (kind === "upload") return t("压缩包上传");
  return kind;
}

function statusLabel(status: string): string {
  if (status === "running") return t("进行中");
  if (status === "done") return t("已完成");
  if (status === "failed") return t("失败");
  if (status === "canceled") return t("已取消");
  return status;
}

function statusType(status: string): "success" | "danger" | "warning" | "info" {
  if (status === "done") return "success";
  if (status === "failed") return "danger";
  if (status === "running") return "warning";
  return "info";
}

function progressText(task: AdminTask): string {
  if (task.total && task.total > 0) return `${task.processed || 0} / ${task.total}`;
  if (task.processed) return String(task.processed);
  return "—";
}

function durationText(task: AdminTask): string {
  if (!task.started_at) return "—";
  const end = task.finished_at || Math.floor(Date.now() / 1000);
  const secs = Math.max(0, end - task.started_at);
  if (secs < 60) return `${secs}s`;
  return `${Math.floor(secs / 60)}m ${secs % 60}s`;
}

async function cancelTask(task: AdminTask) {
  cancelingId.value = task.id;
  try {
    await api(`/admin/tasks/${encodeURIComponent(task.id)}`, { method: "DELETE" });
    ElMessage.success(t("已请求取消任务"));
    await load();
  } catch (e: any) {
    ElMessage.error(e?.message || t("取消任务失败"));
  } finally {
    cancelingId.value = "";
  }
}

function startPolling() {
  stopPolling();
  pollTimer = setInterval(() => {
    if (tasks.value.some((task) => task.status === "running")) void load();
  }, 2500);
}

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
}

onMounted(() => {
  void load().then(startPolling);
});
onBeforeUnmount(stopPolling);
</script>

<template>
  <div class="page tasks-page">
    <div class="section-head">
      <div>
        <h1>{{ t("后台任务中心") }}</h1>
        <p>{{ t("统一查看扫描、健康检查、压缩包上传与转换任务，并可取消正在运行的任务。") }}</p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" @click="load()">
          <el-icon><Refresh /></el-icon>
          <span>{{ t("刷新") }}</span>
        </el-button>
      </div>
    </div>

    <div class="task-summary">
      <div class="task-stat">
        <span>{{ t("全部任务") }}</span><strong>{{ counts.total }}</strong>
      </div>
      <div class="task-stat running">
        <span>{{ t("进行中") }}</span><strong>{{ counts.running }}</strong>
      </div>
      <div class="task-stat failed">
        <span>{{ t("失败") }}</span><strong>{{ counts.failed }}</strong>
      </div>
      <div class="task-stat">
        <span>{{ t("扫描任务") }}</span><strong>{{ counts.scan }}</strong>
      </div>
      <div class="task-stat">
        <span>{{ t("健康检查") }}</span><strong>{{ counts.health }}</strong>
      </div>
      <div class="task-stat">
        <span>{{ t("压缩包") }}</span><strong>{{ counts.pack + counts.upload }}</strong>
      </div>
    </div>

    <div class="task-filters">
      <label>
        <span>{{ t("类型") }}</span>
        <select v-model="kindFilter" @change="load()">
          <option value="all">{{ t("全部类型") }}</option>
          <option value="scan">{{ t("扫描任务") }}</option>
          <option value="health">{{ t("健康检查") }}</option>
          <option value="pack">{{ t("压缩包转换") }}</option>
          <option value="upload">{{ t("压缩包上传") }}</option>
        </select>
      </label>
      <label>
        <span>{{ t("状态") }}</span>
        <select v-model="statusFilter" @change="load()">
          <option value="all">{{ t("全部状态") }}</option>
          <option value="running">{{ t("进行中") }}</option>
          <option value="done">{{ t("已完成") }}</option>
          <option value="failed">{{ t("失败") }}</option>
          <option value="canceled">{{ t("已取消") }}</option>
        </select>
      </label>
    </div>

    <div v-if="error" class="task-error" role="alert">{{ error }}</div>
    <el-table v-loading="loading" :data="tasks" size="small" style="width: 100%">
      <el-table-column :label="t('类型')" width="110">
        <template #default="{ row }">{{ kindLabel(row.kind) }}</template>
      </el-table-column>
      <el-table-column :label="t('任务')" min-width="220">
        <template #default="{ row }">
          <div class="task-title">{{ row.title || "—" }}</div>
          <div v-if="row.error" class="task-row-error">{{ row.error }}</div>
        </template>
      </el-table-column>
      <el-table-column :label="t('状态')" width="100">
        <template #default="{ row }">
          <el-tag size="small" :type="statusType(row.status)" effect="plain">{{ statusLabel(row.status) }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column :label="t('进度')" width="110">
        <template #default="{ row }">
          <span>{{ progressText(row) }}</span>
          <span v-if="row.failed" class="task-failed"> · {{ t("失败 {n}", { n: row.failed }) }}</span>
        </template>
      </el-table-column>
      <el-table-column :label="t('开始时间')" width="160">
        <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
      </el-table-column>
      <el-table-column :label="t('耗时')" width="90">
        <template #default="{ row }">{{ durationText(row) }}</template>
      </el-table-column>
      <el-table-column :label="t('操作')" width="100">
        <template #default="{ row }">
          <el-button
            v-if="row.cancellable && row.status === 'running'"
            link
            type="danger"
            :loading="cancelingId === row.id"
            @click="cancelTask(row)"
            >{{ t("取消") }}</el-button
          >
          <span v-else class="muted">—</span>
        </template>
      </el-table-column>
    </el-table>
    <div v-if="!loading && !error && !tasks.length" class="task-empty">{{ t("还没有后台任务记录") }}</div>
  </div>
</template>

<style scoped>
.tasks-page {
  padding: 22px 24px;
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 16px;
}
.section-head h1 {
  margin: 0;
  font-size: 20px;
}
.section-head p {
  margin: 6px 0 0;
  color: var(--muted);
  font-size: 12.5px;
}
.task-summary {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
  gap: 10px;
  margin-bottom: 14px;
}
.task-stat {
  border: 1px solid var(--line);
  border-radius: 10px;
  padding: 10px 12px;
  background: var(--surface-2);
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.task-stat span {
  color: var(--muted);
  font-size: 12px;
}
.task-stat strong {
  font-size: 20px;
}
.task-stat.running strong {
  color: var(--warn-text);
}
.task-stat.failed strong {
  color: var(--danger-text);
}
.task-filters {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  margin-bottom: 12px;
  font-size: 12px;
  color: var(--muted);
}
.task-filters label {
  display: flex;
  align-items: center;
  gap: 6px;
}
.task-filters select {
  height: 30px;
  border-radius: 8px;
  border: 1px solid var(--line);
  background: var(--surface-input, var(--surface-2));
  color: var(--text);
  padding: 0 8px;
}
.task-title {
  font-weight: 600;
  word-break: break-all;
}
.task-row-error {
  margin-top: 3px;
  color: var(--danger-text);
  font-size: 11.5px;
  word-break: break-word;
}
.task-failed {
  color: var(--danger-text);
  font-size: 11.5px;
}
.task-error {
  color: var(--danger-text);
  padding: 14px 0;
}
.task-empty {
  padding: 24px 0;
  text-align: center;
  color: var(--muted);
}
.muted {
  color: var(--faint);
}
</style>
