<script setup lang="ts">
import { onMounted, ref } from "vue";
import { ElMessage } from "element-plus";
import { Refresh, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { CleanupSuggestion, StorageUsageReport } from "../types";
import { t } from "../i18n";
import { formatBytes, formatDateTime } from "../format";

const report = ref<StorageUsageReport | null>(null);
const loading = ref(true);
const error = ref("");
const cleaning = ref<string | null>(null);

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    report.value = await api<StorageUsageReport>("/admin/usage");
  } catch (e: any) {
    error.value = e?.message || t("读取存储用量失败");
  } finally {
    loading.value = false;
  }
}

function suggestionTitle(id: string) {
  switch (id) {
    case "orphan_blobs":
      return t("孤立存档块");
    case "expired_uploads":
      return t("过期的上传会话");
    case "trash_games":
      return t("回收站中的游戏");
    case "old_revisions":
      return t("30 天前的历史版本");
    case "old_auto_snapshots":
      return t("90 天前的自动快照");
    default:
      return id;
  }
}

function suggestionHint(id: string) {
  switch (id) {
    case "orphan_blobs":
      return t("不再被任何存档、历史版本或快照引用的内容块，可立即清理。");
    case "expired_uploads":
      return t("超过有效期的分片上传与压缩包上传临时会话。");
    case "trash_games":
      return t("已移入回收站但尚未彻底删除的游戏；可前往游戏管理清理或等待回收站保留期到期。");
    case "old_revisions":
      return t("较早的历史版本；可降低历史保留数或启用 -history-max-age-days 自动清理。");
    case "old_auto_snapshots":
      return t("较早的自动快照；可调整 -auto-snapshot-keep 或手动删除不需要的未锁定快照。");
    default:
      return "";
  }
}

function suggestionActionLabel(s: CleanupSuggestion) {
  if (s.action === "orphan_blobs") return t("清理孤立存档块");
  if (s.action === "expired_uploads") return t("清理过期上传");
  return "";
}

async function runCleanup(s: CleanupSuggestion) {
  if (!s.action || cleaning.value) return;
  cleaning.value = s.action;
  try {
    const res = await api<{ ok: boolean; freed_bytes?: number }>("/admin/usage/cleanup", {
      method: "POST",
      body: { action: s.action },
    });
    if (res.freed_bytes && res.freed_bytes > 0) {
      ElMessage.success(t("已清理，释放 {size}", { size: formatBytes(res.freed_bytes) }));
    } else {
      ElMessage.success(t("清理完成"));
    }
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("清理失败"));
  } finally {
    cleaning.value = null;
  }
}

onMounted(() => void load());
</script>

<template>
  <section class="panel usage-panel">
    <div class="usage-head">
      <div>
        <h2>{{ t("存储用量与清理建议") }}</h2>
        <p class="usage-sub">
          {{ t("按游戏、用户和内容类型统计逻辑占用，并提供可清理项目建议（孤立存档块、过期上传会话、回收站、旧历史版本与旧自动快照）。") }}
        </p>
      </div>
      <el-button :loading="loading" size="small" @click="load()">
        <el-icon><Refresh /></el-icon>
        <span>{{ t("刷新") }}</span>
      </el-button>
    </div>

    <div v-if="error && !report" class="usage-error" role="alert">
      <span>{{ error }}</span>
      <el-button size="small" @click="load()">{{ t("重试") }}</el-button>
    </div>
    <div v-else-if="loading && !report" class="usage-empty">{{ t("正在读取…") }}</div>
    <template v-else-if="report">
      <div class="usage-totals">
        <div class="usage-stat">
          <span>{{ t("有效存档占用") }}</span>
          <strong>{{ formatBytes(report.totals.save_bytes) }}</strong>
          <small>{{ t("{n} 个文件", { n: report.totals.save_count }) }}</small>
        </div>
        <div class="usage-stat">
          <span>{{ t("历史版本占用") }}</span>
          <strong>{{ formatBytes(report.totals.revision_bytes) }}</strong>
          <small>{{ t("{n} 个版本", { n: report.totals.revision_count }) }}</small>
        </div>
        <div class="usage-stat">
          <span>{{ t("存档快照占用") }}</span>
          <strong>{{ formatBytes(report.totals.snapshot_bytes) }}</strong>
          <small>{{ t("{n} 个快照", { n: report.totals.snapshot_count }) }}</small>
        </div>
        <div class="usage-stat">
          <span>{{ t("插件存储占用") }}</span>
          <strong>{{ formatBytes(report.totals.plugin_bytes) }}</strong>
          <small>{{ t("{n} 条记录", { n: report.totals.plugin_count }) }}</small>
        </div>
        <div class="usage-stat">
          <span>{{ t("封面与截图占用") }}</span>
          <strong>{{ formatBytes(report.totals.cover_bytes + report.totals.gallery_bytes) }}</strong>
          <small>{{ t("{c} 个封面 / {g} 张截图", { c: report.totals.cover_count, g: report.totals.gallery_count }) }}</small>
        </div>
        <div class="usage-stat">
          <span>{{ t("数据库文件占用") }}</span>
          <strong>{{ formatBytes(report.totals.database_bytes) }}</strong>
          <small>{{ t("去重内容块 {n} 份", { n: report.totals.blob_count }) }}</small>
        </div>
      </div>

      <div class="usage-suggestions">
        <h3>{{ t("清理建议") }}</h3>
        <div v-if="!report.suggestions.length" class="usage-ok">{{ t("暂无清理建议，存储空间状况良好。") }}</div>
        <div v-for="s in report.suggestions" :key="s.id" class="usage-suggestion">
          <div class="usage-suggestion-main">
            <strong
              >{{ suggestionTitle(s.id) }} <em>× {{ s.count }}</em></strong
            >
            <span>{{ formatBytes(s.bytes) }}</span>
            <p>{{ suggestionHint(s.id) }}</p>
          </div>
          <el-button v-if="s.action" size="small" type="warning" plain :loading="cleaning === s.action" @click="runCleanup(s)">
            {{ suggestionActionLabel(s) }}
          </el-button>
        </div>
      </div>

      <div class="usage-tables">
        <div class="usage-table-block">
          <h3>{{ t("按游戏占用") }}</h3>
          <el-table v-if="report.games.length" :data="report.games.slice(0, 15)" size="small" max-height="320">
            <el-table-column :label="t('游戏')" min-width="150" show-overflow-tooltip>
              <template #default="{ row }">{{ row.name }}</template>
            </el-table-column>
            <el-table-column :label="t('有效存档')" width="100">
              <template #default="{ row }">{{ formatBytes(row.save_bytes) }}</template>
            </el-table-column>
            <el-table-column :label="t('历史版本')" width="100">
              <template #default="{ row }">{{ formatBytes(row.revision_bytes) }}</template>
            </el-table-column>
            <el-table-column :label="t('存档快照')" width="100">
              <template #default="{ row }">{{ formatBytes(row.snapshot_bytes) }}</template>
            </el-table-column>
            <el-table-column :label="t('插件存储')" width="100">
              <template #default="{ row }">{{ formatBytes(row.plugin_bytes) }}</template>
            </el-table-column>
            <el-table-column :label="t('合计')" width="100">
              <template #default="{ row }"
                ><strong>{{ formatBytes(row.total_bytes) }}</strong></template
              >
            </el-table-column>
          </el-table>
          <div v-else class="usage-empty">{{ t("暂无游戏存储数据") }}</div>
        </div>
        <div class="usage-table-block">
          <h3>{{ t("按用户占用") }}</h3>
          <el-table v-if="report.users.length" :data="report.users.slice(0, 15)" size="small" max-height="320">
            <el-table-column :label="t('用户')" min-width="120" show-overflow-tooltip>
              <template #default="{ row }">{{ row.username }}</template>
            </el-table-column>
            <el-table-column :label="t('有效存档')" width="100">
              <template #default="{ row }">{{ formatBytes(row.save_bytes) }}</template>
            </el-table-column>
            <el-table-column :label="t('历史版本')" width="100">
              <template #default="{ row }">{{ formatBytes(row.revision_bytes) }}</template>
            </el-table-column>
            <el-table-column :label="t('存档快照')" width="100">
              <template #default="{ row }">{{ formatBytes(row.snapshot_bytes) }}</template>
            </el-table-column>
            <el-table-column :label="t('合计')" width="100">
              <template #default="{ row }"
                ><strong>{{ formatBytes(row.total_bytes) }}</strong></template
              >
            </el-table-column>
          </el-table>
          <div v-else class="usage-empty">{{ t("暂无用户存储数据") }}</div>
        </div>
      </div>
      <p class="usage-checked">
        <el-icon><Warning /></el-icon>
        {{ t("统计时间：{time}；逻辑字节按引用统计，实际数据库大小见上方数据库文件占用。", { time: formatDateTime(report.checked_at) }) }}
      </p>
    </template>
  </section>
</template>

<style scoped>
.usage-panel {
  padding: 18px 20px;
  margin-top: 18px;
}
.usage-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.usage-head h2 {
  margin: 0 0 4px;
  font-size: 17px;
}
.usage-sub {
  margin: 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.55;
}
.usage-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  color: var(--danger-text);
  padding: 12px 0;
}
.usage-empty {
  padding: 18px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
.usage-totals {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 10px;
  margin-bottom: 16px;
}
.usage-stat {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
}
.usage-stat span {
  color: var(--muted);
  font-size: 11.5px;
}
.usage-stat strong {
  font-size: 16px;
}
.usage-stat small {
  color: var(--faint);
  font-size: 11px;
}
.usage-suggestions h3,
.usage-table-block h3 {
  margin: 0 0 8px;
  font-size: 14px;
}
.usage-ok {
  padding: 10px 0;
  color: var(--success-text);
  font-size: 13px;
}
.usage-suggestion {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  margin-bottom: 8px;
  border: 1px solid var(--warn-border);
  border-radius: 10px;
  background: var(--warn-soft);
}
.usage-suggestion-main {
  min-width: 0;
  font-size: 12.5px;
}
.usage-suggestion-main strong {
  font-size: 13px;
}
.usage-suggestion-main em {
  font-style: normal;
  color: var(--muted);
}
.usage-suggestion-main span {
  margin-left: 8px;
  color: var(--muted);
}
.usage-suggestion-main p {
  margin: 4px 0 0;
  color: var(--muted);
  line-height: 1.5;
}
.usage-tables {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(360px, 1fr));
  gap: 16px;
}
.usage-checked {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 12px 0 0;
  color: var(--faint);
  font-size: 11.5px;
}
</style>
