<script setup lang="ts">
import { onMounted, ref } from "vue";
import { ElMessage } from "element-plus";
import { Refresh, Document, Connection } from "@element-plus/icons-vue";
import { api } from "../api";
import type { GameSummary, StreamCursor, StreamEvent } from "../types";
import { t } from "../i18n";
import { formatDateTime } from "../format";
import { auditActionLabel, auditActionType } from "../labels";

const PAGE = 80;
const events = ref<StreamEvent[]>([]);
const games = ref<GameSummary[]>([]);
const loading = ref(true);
const loadingMore = ref(false);
const hasMore = ref(false);
const nextCursor = ref<StreamCursor | null>(null);
const error = ref("");
const source = ref<"" | "audit" | "runtime">("");
const gameId = ref<number | "">("");
const query = ref("");

function buildQuery(cursor?: StreamCursor | null) {
  const params = new URLSearchParams();
  params.set("limit", String(PAGE));
  if (source.value) params.set("source", source.value);
  if (gameId.value !== "") params.set("game_id", String(gameId.value));
  if (query.value.trim()) params.set("q", query.value.trim());
  if (cursor) {
    params.set("before_at", String(cursor.created_at));
    params.set("before_source", cursor.source);
    params.set("before_id", String(cursor.id));
  }
  return params.toString();
}

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    const res = await api<{ events: StreamEvent[]; has_more: boolean; next: StreamCursor | null }>(`/admin/events/stream?${buildQuery()}`);
    events.value = res.events || [];
    hasMore.value = res.has_more;
    nextCursor.value = res.next;
  } catch (e: any) {
    error.value = e?.message || t("读取事件流失败");
  } finally {
    loading.value = false;
  }
}

async function loadMore() {
  if (!nextCursor.value || loadingMore.value) return;
  loadingMore.value = true;
  try {
    const res = await api<{ events: StreamEvent[]; has_more: boolean; next: StreamCursor | null }>(
      `/admin/events/stream?${buildQuery(nextCursor.value)}`
    );
    events.value.push(...(res.events || []));
    hasMore.value = res.has_more;
    nextCursor.value = res.next;
  } catch (e: any) {
    ElMessage.error(e?.message || t("加载更多失败"));
  } finally {
    loadingMore.value = false;
  }
}

async function loadGames() {
  try {
    const res = await api<{ games: GameSummary[] }>("/games");
    games.value = res.games || [];
  } catch {
    games.value = [];
  }
}

function sourceLabel(e: StreamEvent) {
  return e.source === "runtime" ? t("运行诊断") : t("系统操作");
}

function eventTypeLabel(e: StreamEvent) {
  return e.source === "runtime" ? e.type : t(auditActionLabel(e.type));
}

function eventTagType(e: StreamEvent): "success" | "warning" | "danger" | "info" {
  if (e.source === "runtime") {
    if (e.level === "error" || e.type === "error") return "danger";
    if (e.level === "warn" || e.type === "warn" || e.type === "warning") return "warning";
    return "info";
  }
  const kind = auditActionType(e.type);
  return kind === "success" ? "success" : kind === "warning" ? "warning" : kind === "danger" ? "danger" : "info";
}

onMounted(() => {
  void loadGames();
  void load();
});
</script>

<template>
  <div class="page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · EVENT STREAM</p>
        <h1>{{ t("事件流") }}</h1>
        <p class="sub">{{ t("按时间线合并管理操作审计与游戏运行诊断，可按来源、游戏与关键词筛选，方便排障和回溯。") }}</p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()"
          ><el-icon><Refresh /></el-icon
        ></el-button>
      </div>
    </div>

    <section class="panel stream-filters">
      <label class="filter-field">
        <span>{{ t("来源") }}</span>
        <el-select v-model="source" @change="load()">
          <el-option value="" :label="t('全部来源')" />
          <el-option value="audit" :label="t('系统操作')" />
          <el-option value="runtime" :label="t('运行诊断')" />
        </el-select>
      </label>
      <label class="filter-field">
        <span>{{ t("游戏") }}</span>
        <el-select v-model="gameId" clearable @change="load()">
          <el-option value="" :label="t('全部游戏')" />
          <el-option v-for="g in games" :key="g.id" :value="g.id" :label="g.name" />
        </el-select>
      </label>
      <label class="filter-field filter-search">
        <span>{{ t("关键词") }}</span>
        <el-input v-model="query" clearable :placeholder="t('搜索详情、用户或游戏')" @keyup.enter="load()" @clear="load()" />
      </label>
    </section>

    <div v-if="error && events.length" class="panel state-box state-error compact" role="alert">
      <span class="state-desc">{{ error }}</span>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-if="error && !events.length" class="panel state-box state-error" role="alert">
      <div class="state-title">{{ t("读取事件流失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <section v-else class="panel stream-panel">
      <el-table v-if="events.length" :data="events" style="width: 100%">
        <el-table-column :label="t('时间')" width="175">
          <template #default="{ row }"
            ><span class="stream-time">{{ formatDateTime(row.created_at, { seconds: true, fallback: "-" }) }}</span></template
          >
        </el-table-column>
        <el-table-column :label="t('来源')" width="105">
          <template #default="{ row }">
            <span class="stream-source" :class="row.source">{{ sourceLabel(row) }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('类型')" width="150">
          <template #default="{ row }">
            <el-tag :type="eventTagType(row)" size="small" effect="plain">{{ eventTypeLabel(row) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('用户')" width="120" show-overflow-tooltip>
          <template #default="{ row }">{{ row.username || "—" }}</template>
        </el-table-column>
        <el-table-column :label="t('游戏')" width="150" show-overflow-tooltip>
          <template #default="{ row }">{{ row.game_name || "—" }}</template>
        </el-table-column>
        <el-table-column :label="t('内容')" min-width="260" show-overflow-tooltip>
          <template #default="{ row }">{{ row.message || "—" }}</template>
        </el-table-column>
        <el-table-column :label="t('来源 IP')" width="130">
          <template #default="{ row }">
            <span class="stream-ip">{{ row.ip || "—" }}</span>
          </template>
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
        <div class="state-title">{{ t("暂无事件") }}</div>
        <p class="state-desc">{{ t("调整筛选条件或等待新的操作与运行诊断。") }}</p>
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
.stream-filters {
  display: flex;
  flex-wrap: wrap;
  align-items: end;
  gap: 12px 16px;
  padding: 14px 18px;
  margin-bottom: 14px;
}
.filter-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 150px;
  font-size: 12px;
  color: var(--muted);
}
.filter-field :deep(.el-select) {
  width: 100%;
}
.filter-search {
  flex: 1;
  min-width: 200px;
}
.stream-panel {
  padding: 10px 18px 18px;
}
.stream-time,
.stream-ip {
  font-size: 12px;
  color: var(--muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.stream-source {
  font-size: 12px;
  font-weight: 600;
}
.stream-source.audit {
  color: var(--accent-text, inherit);
}
.stream-source.runtime {
  color: var(--warning-text, #b88230);
}
.load-more {
  display: flex;
  justify-content: center;
  padding: 16px 0 4px;
}
</style>
