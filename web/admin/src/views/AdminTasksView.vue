<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from "vue";
import { ElMessage } from "element-plus";
import { documentHidden } from "../admin_poll";
import { Files, Monitor, Operation, Refresh, Search, Timer, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { AdminTask, AdminTasksResponse } from "../types";
import { t } from "../i18n";
import { formatDateTime } from "../format";

const loading = ref(true);
const error = ref("");
const tasks = ref<AdminTask[]>([]);
const counts = ref<AdminTasksResponse["counts"]>({ total: 0, running: 0, failed: 0, scan: 0, health: 0, pack: 0, upload: 0, metadata: 0 });
const kindFilter = ref("all");
const statusFilter = ref("all");
const cancelingId = ref("");
let pollTimer: ReturnType<typeof setTimeout> | null = null;
let pollActive = false;
let pollInFlight = false;
let pollAttempt = 0;

function hasRunningTasks(): boolean {
  return tasks.value.some((task) => task.status === "running");
}

function stopPolling() {
  if (pollTimer !== null) {
    clearTimeout(pollTimer);
    pollTimer = null;
  }
}

function schedulePolling() {
  if (!pollActive || pollInFlight || pollTimer !== null || !hasRunningTasks() || documentHidden()) {
    if (!hasRunningTasks()) pollAttempt = 0;
    return;
  }
  const delay = Math.min(10000, 2500 + pollAttempt * 1000);
  pollTimer = setTimeout(() => {
    pollTimer = null;
    void pollOnce();
  }, delay);
}

async function pollOnce() {
  if (!pollActive || pollInFlight || documentHidden()) return;
  pollInFlight = true;
  try {
    await load(true);
  } finally {
    pollInFlight = false;
  }
  if (!pollActive) return;
  if (hasRunningTasks()) {
    pollAttempt++;
    schedulePolling();
  } else {
    pollAttempt = 0;
  }
}

function onVisibilityChange() {
  if (!pollActive) return;
  if (documentHidden()) {
    stopPolling();
  } else if (hasRunningTasks()) {
    pollAttempt = 0;
    if (!pollInFlight) void pollOnce();
  }
}

async function load(silent = false) {
  if (!silent) loading.value = true;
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
  if (!pollActive || pollInFlight) return;
  if (hasRunningTasks()) schedulePolling();
  else {
    pollAttempt = 0;
    stopPolling();
  }
}

function kindLabel(kind: string): string {
  if (kind === "scan") return t("扫描任务");
  if (kind === "health") return t("健康检查");
  if (kind === "pack") return t("压缩包转换");
  if (kind === "upload") return t("压缩包上传");
  if (kind === "metadata") return t("元数据刷新");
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
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("取消任务失败"));
  } finally {
    cancelingId.value = "";
  }
}

onMounted(() => {
  document.addEventListener("visibilitychange", onVisibilityChange);
  void load().then(() => {
    pollActive = true;
    if (hasRunningTasks()) schedulePolling();
  });
});
onBeforeUnmount(() => {
  pollActive = false;
  stopPolling();
  document.removeEventListener("visibilitychange", onVisibilityChange);
});
</script>

<template>
  <div class="page tasks-page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · TASKS</p>
        <h1>{{ t("后台任务中心") }}</h1>
        <p class="sub">{{ t("统一查看扫描、健康检查、压缩包上传与转换任务，并可取消正在运行的任务。") }}</p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()">
          <el-icon><Refresh /></el-icon>
        </el-button>
      </div>
    </div>

    <div v-if="error && !tasks.length" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取后台任务失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <template v-else>
      <section class="stat-grid" :aria-label="t('后台任务中心')">
        <div class="panel stat-card">
          <span class="stat-icon"
            ><el-icon><Operation /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ counts.total }}</div>
            <div class="stat-label">{{ t("全部任务") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon amber"
            ><el-icon><Timer /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ counts.running }}</div>
            <div class="stat-label">{{ t("进行中") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon danger"
            ><el-icon><Warning /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ counts.failed }}</div>
            <div class="stat-label">{{ t("失败") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon green"
            ><el-icon><Search /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ counts.scan }}</div>
            <div class="stat-label">{{ t("扫描任务") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon purple"
            ><el-icon><Monitor /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ counts.health }}</div>
            <div class="stat-label">{{ t("健康检查") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon green"
            ><el-icon><Files /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ counts.pack + counts.upload }}</div>
            <div class="stat-label">{{ t("压缩包") }}</div>
          </div>
        </div>
      </section>

      <div v-if="error" class="panel refresh-error" role="alert">
        <span>{{ t("刷新失败：{error}", { error }) }}</span>
        <el-button size="small" type="primary" plain @click="load()">{{ t("重试") }}</el-button>
      </div>

      <section class="panel tasks-panel">
        <div class="task-toolbar">
          <label class="task-filter">
            <span>{{ t("类型") }}</span>
            <el-select v-model="kindFilter" :aria-label="t('类型')" style="width: 170px" @change="load()">
              <el-option value="all" :label="t('全部类型')" />
              <el-option value="scan" :label="t('扫描任务')" />
              <el-option value="health" :label="t('健康检查')" />
              <el-option value="pack" :label="t('压缩包转换')" />
              <el-option value="upload" :label="t('压缩包上传')" />
            </el-select>
          </label>
          <label class="task-filter">
            <span>{{ t("状态") }}</span>
            <el-select v-model="statusFilter" :aria-label="t('状态')" style="width: 150px" @change="load()">
              <el-option value="all" :label="t('全部状态')" />
              <el-option value="running" :label="t('进行中')" />
              <el-option value="done" :label="t('已完成')" />
              <el-option value="failed" :label="t('失败')" />
              <el-option value="canceled" :label="t('已取消')" />
            </el-select>
          </label>
        </div>

        <el-table v-if="tasks.length" v-loading="loading" :data="tasks" style="width: 100%">
          <el-table-column :label="t('类型')" width="120">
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
          <el-table-column :label="t('进度')" width="120">
            <template #default="{ row }">
              <span>{{ progressText(row) }}</span>
              <span v-if="row.failed" class="task-failed"> · {{ t("失败 {n}", { n: row.failed }) }}</span>
            </template>
          </el-table-column>
          <el-table-column :label="t('开始时间')" width="170">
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
        <div v-else-if="loading" class="state-box compact">
          <el-icon class="is-loading" :size="24"><Refresh /></el-icon>
          <div class="muted">{{ t("正在读取…") }}</div>
        </div>
        <div v-else class="state-box compact">
          <span class="state-icon"
            ><el-icon><Operation /></el-icon
          ></span>
          <div class="state-title">{{ t("还没有后台任务记录") }}</div>
          <p class="state-desc">{{ t("在后台执行扫描、健康检查或压缩包转换后，可在这里查看进度与结果。") }}</p>
        </div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.stat-grid {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 14px;
  margin-bottom: 16px;
}
.stat-card {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 15px 16px;
  min-width: 0;
}
.stat-icon {
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  flex: none;
  border-radius: 12px;
  font-size: 18px;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
}
.stat-icon.green {
  color: var(--success-text);
  background: var(--success-soft);
  border-color: var(--success-border);
}
.stat-icon.amber {
  color: var(--rating);
  background: var(--warn-soft);
  border-color: var(--warn-border);
}
.stat-icon.purple {
  color: var(--purple);
  background: var(--purple-soft);
  border-color: var(--purple-border);
}
.stat-icon.danger {
  color: var(--danger);
  background: var(--danger-soft);
  border-color: var(--danger-border);
}
.stat-body {
  min-width: 0;
}
.stat-value {
  font-size: 21px;
  font-weight: 700;
  color: var(--text);
  line-height: 1.25;
  font-variant-numeric: tabular-nums;
}
.stat-label {
  margin-top: 3px;
  color: var(--muted);
  font-size: 12px;
}
.refresh-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 12px 16px;
  margin-bottom: 14px;
  color: var(--danger-text);
  font-size: 13px;
}
.tasks-panel {
  padding: 12px 18px 18px;
}
.task-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px 18px;
  padding: 4px 0 14px;
  margin-bottom: 4px;
  border-bottom: 1px solid var(--line);
}
.task-filter {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--muted);
  font-size: 12.5px;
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
@media (max-width: 1120px) {
  .stat-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
@media (max-width: 600px) {
  .stat-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .tasks-panel {
    padding: 10px 12px 14px;
  }
  .task-filter {
    flex: 1 1 100%;
  }
  .task-filter :deep(.el-select) {
    flex: 1;
    width: auto !important;
  }
}
</style>
