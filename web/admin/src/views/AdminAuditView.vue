<script setup lang="ts">
import { onMounted, ref } from "vue";
import { ElMessage } from "element-plus";
import { Refresh, Document } from "@element-plus/icons-vue";
import { api } from "../api";
import type { AuditLog } from "../types";
import { t, locale } from "../i18n";

const PAGE = 100;
const logs = ref<AuditLog[]>([]);
const loading = ref(true);
const loadingMore = ref(false);
const hasMore = ref(false);
const error = ref("");

const actionLabels: Record<string, string> = {
  setup: "初始化管理员",
  login: "登录",
  login_failed: "登录失败",
  logout: "退出登录",
  register: "自助注册",
  password_change: "修改密码",
  session_revoke: "撤销登录设备",
  user_create: "创建用户",
  user_update: "修改用户",
  user_delete: "删除用户",
  user_force_logout: "强制下线",
  game_register: "登记游戏",
  game_delete: "移除游戏",
  game_refresh: "刷新游戏信息",
  game_cover_update: "更新游戏封面",
  game_cover_delete: "移除游戏封面",
  import_local_saves: "导入原目录存档",
  backup_download: "下载数据库备份",
  save_import: "导入存档",
  save_export: "导出存档",
  save_delete: "删除存档",
  save_restore: "恢复历史版本",
  snapshot_create: "创建快照",
  snapshot_restore: "回滚快照",
  snapshot_delete: "删除快照",
  admin_save_delete: "管理员删除存档",
  admin_save_restore: "管理员恢复存档",
  admin_snapshot_delete: "管理员删除快照",
  admin_snapshot_restore: "管理员回滚快照",
};

function actionLabel(action: string): string {
  return actionLabels[action] || action;
}

function actionType(action: string): "success" | "warning" | "danger" | "info" {
  if (["login_failed", "user_delete", "user_force_logout", "game_delete", "save_delete", "snapshot_delete"].includes(action)) return "danger";
  if (["password_change", "user_update", "session_revoke", "snapshot_restore", "save_restore", "import_local_saves"].includes(action)) return "warning";
  if (["setup", "login", "register", "user_create", "game_register"].includes(action)) return "success";
  return "info";
}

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

function formatTime(ts: number): string {
  if (!ts) return "-";
  return new Date(ts * 1000).toLocaleString(locale.value === "en" ? "en-US" : "zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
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
        <el-button :loading="loading" circle :title="t('刷新')" @click="load()"><el-icon><Refresh /></el-icon></el-button>
      </div>
    </div>

    <div v-if="error" class="panel error-panel">
      <span>{{ error }}</span>
      <el-button size="small" @click="load()">{{ t("重试") }}</el-button>
    </div>

    <section v-else class="panel audit-panel">
      <el-table v-if="logs.length" :data="logs" style="width: 100%">
        <el-table-column :label="t('时间')" width="180">
          <template #default="{ row }"><span class="audit-time">{{ formatTime(row.created_at) }}</span></template>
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
          <template #default="{ row }"><span class="audit-ip">{{ row.ip || "—" }}</span></template>
        </el-table-column>
      </el-table>
      <div v-else-if="loading" class="audit-empty">{{ t("正在读取…") }}</div>
      <div v-else class="empty-box small">
        <el-icon :size="34" style="color: var(--faint)"><Document /></el-icon>
        <div class="big">{{ t("暂无审计记录") }}</div>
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
  color: #ffb4b4;
}
.load-more {
  display: flex;
  justify-content: center;
  padding: 16px 0 4px;
}
</style>
