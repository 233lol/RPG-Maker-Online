<script setup lang="ts">
import { onMounted, ref } from "vue";
import { ElMessage } from "element-plus";
import { Refresh, Document, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { AuditLog } from "../types";
import { t } from "../i18n";
import { formatDateTime } from "../format";
import { auditActionLabel, auditActionType } from "../labels";

const PAGE = 100;
const logs = ref<AuditLog[]>([]);
const loading = ref(true);
const loadingMore = ref(false);
const hasMore = ref(false);
const error = ref("");

const actionLabel = auditActionLabel;
const actionType = auditActionType;

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    const res = await api<{ logs: AuditLog[] }>(`/admin/audit?limit=${PAGE}`);
    logs.value = res.logs;
    hasMore.value = res.logs.length === PAGE;
  } catch (e: any) {
    error.value = e?.message || t("读取审计日志失败");
  } finally {
    loading.value = false;
  }
}

async function loadMore() {
  if (!logs.value.length || loadingMore.value) return;
  loadingMore.value = true;
  try {
    const before = logs.value[logs.value.length - 1].id;
    const res = await api<{ logs: AuditLog[] }>(`/admin/audit?limit=${PAGE}&before_id=${before}`);
    logs.value.push(...res.logs);
    hasMore.value = res.logs.length === PAGE;
  } catch (e: any) {
    ElMessage.error(e?.message || t("加载更多失败"));
  } finally {
    loadingMore.value = false;
  }
}

onMounted(() => void load());
</script>

<template>
  <div class="page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · AUDIT</p>
        <h1>{{ t("审计日志") }}</h1>
        <p class="sub">{{ t("记录登录、改密、管理员操作、存档导入导出、历史恢复与快照回滚等安全相关事件，最多保留最近 5000 条。") }}</p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()"
          ><el-icon><Refresh /></el-icon
        ></el-button>
      </div>
    </div>

    <div v-if="error && logs.length" class="panel state-box state-error compact" role="alert">
      <span class="state-desc">{{ error }}</span>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-if="error && !logs.length" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取审计日志失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <section v-else class="panel audit-panel">
      <el-table v-if="logs.length" :data="logs" style="width: 100%">
        <el-table-column :label="t('时间')" width="180">
          <template #default="{ row }"
            ><span class="audit-time">{{ formatDateTime(row.created_at, { seconds: true, fallback: "-" }) }}</span></template
          >
        </el-table-column>
        <el-table-column :label="t('操作')" width="170">
          <template #default="{ row }">
            <el-tag :type="actionType(row.action)" size="small" effect="plain">{{ t(actionLabel(row.action)) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('用户')" width="140" show-overflow-tooltip>
          <template #default="{ row }">{{ row.username || "—" }}</template>
        </el-table-column>
        <el-table-column :label="t('详情')" min-width="260" show-overflow-tooltip>
          <template #default="{ row }">{{ row.detail || "—" }}</template>
        </el-table-column>
        <el-table-column :label="t('来源 IP')" width="150">
          <template #default="{ row }"
            ><span class="audit-ip">{{ row.ip || "—" }}</span></template
          >
        </el-table-column>
      </el-table>
      <div v-else-if="loading" class="state-box compact">
        <el-icon class="is-loading" :size="24"><Refresh /></el-icon>
        <div class="muted">{{ t("正在读取…") }}</div>
      </div>
      <div v-else class="state-box compact">
        <span class="state-icon"
          ><el-icon><Document /></el-icon
        ></span>
        <div class="state-title">{{ t("暂无审计记录") }}</div>
      </div>
      <div v-if="hasMore" class="load-more">
        <el-button :loading="loadingMore" @click="loadMore">{{ t("加载更早的记录") }}</el-button>
      </div>
    </section>
  </div>
</template>

<style scoped>
.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.audit-panel {
  padding: 10px 18px 18px;
}
.audit-time,
.audit-ip {
  font-size: 12px;
  color: var(--muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.audit-empty {
  padding: 36px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
.error-panel {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 18px;
  color: var(--danger-text);
}
.load-more {
  display: flex;
  justify-content: center;
  padding: 16px 0 4px;
}
</style>
