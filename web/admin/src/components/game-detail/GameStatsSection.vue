<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { api } from "../../api";
import type { GameDetail } from "../../types";
import { t } from "../../i18n";
import { formatBytes, formatDuration } from "../../format";

interface Stats {
  game_id: number;
  players: number;
  favorites: number;
  play_count: number;
  playtime_seconds: number;
  save_count: number;
  save_bytes: number;
  revision_count: number;
  revision_bytes: number;
  snapshot_count: number;
  snapshot_bytes: number;
  rating_avg: number;
  rating_count: number;
  rating_distribution?: number[];
  content_versions: number;
  storage_entries: number;
  storage_bytes: number;
  health: { status: string; message?: string; checked_at: number } | null;
  daily_playtime: { day: string; seconds: number }[];
}

const props = defineProps<{ id: number; detail: GameDetail }>();
const stats = ref<Stats | null>(null);
const loading = ref(false);
const error = ref("");

const maxDaily = computed(() => Math.max(1, ...(stats.value?.daily_playtime || []).map((d) => d.seconds)));

async function load() {
  if (!props.detail.is_admin) return;
  loading.value = true;
  error.value = "";
  try {
    stats.value = await api<Stats>(`/admin/games/${props.id}/stats`);
  } catch (e: any) {
    error.value = e?.message || t("读取游戏统计失败");
  } finally {
    loading.value = false;
  }
}

onMounted(() => void load());
watch(
  () => props.id,
  () => void load()
);
watch(
  () => props.detail.is_admin,
  (isAdmin) => {
    if (isAdmin) void load();
  }
);
</script>

<template>
  <section v-if="detail.is_admin" class="panel stats-panel">
    <div class="stats-head">
      <h3>{{ t("游戏统计") }}</h3>
      <el-button size="small" :loading="loading" @click="load">{{ t("刷新") }}</el-button>
    </div>
    <div v-if="error" class="stats-error">{{ error }}</div>
    <div v-else-if="loading && !stats" class="stats-muted">{{ t("正在读取…") }}</div>
    <template v-else-if="stats">
      <div class="stats-grid">
        <div class="stat-box">
          <span>{{ t("游玩时长") }}</span><strong>{{ formatDuration(stats.playtime_seconds) }}</strong>
        </div>
        <div class="stat-box">
          <span>{{ t("启动次数") }}</span><strong>{{ stats.play_count }}</strong>
        </div>
        <div class="stat-box">
          <span>{{ t("活跃玩家") }}</span><strong>{{ stats.players }} · {{ t("收藏 {n}", { n: stats.favorites }) }}</strong>
        </div>
        <div class="stat-box">
          <span>{{ t("存档") }}</span>
          <strong>{{ t("{n} 个", { n: stats.save_count }) }} · {{ formatBytes(stats.save_bytes) }}</strong>
        </div>
        <div class="stat-box">
          <span>{{ t("历史版本") }}</span>
          <strong>{{ t("{n} 个", { n: stats.revision_count }) }} · {{ formatBytes(stats.revision_bytes) }}</strong>
        </div>
        <div class="stat-box">
          <span>{{ t("快照") }}</span>
          <strong>{{ t("{n} 个", { n: stats.snapshot_count }) }} · {{ formatBytes(stats.snapshot_bytes) }}</strong>
        </div>
        <div class="stat-box">
          <span>{{ t("评分") }}</span>
          <strong>{{ stats.rating_count ? `${stats.rating_avg.toFixed(1)} (${stats.rating_count})` : t("暂无评分") }}</strong>
        </div>
        <div class="stat-box">
          <span>{{ t("内容版本 / 健康") }}</span>
          <strong>
            {{ stats.content_versions }} ·
            {{ stats.health ? (stats.health.status === "ok" ? t("正常") : t("异常")) : t("未检查") }}
          </strong>
        </div>
      </div>
      <div v-if="stats.rating_distribution && stats.rating_distribution.some((n) => n > 0)" class="rating-dist">
        <span class="trend-label">{{ t("评分分布") }}</span>
        <div v-for="(count, i) in stats.rating_distribution" :key="i" class="rating-row">
          <span>{{ 5 - i }}★</span>
          <div class="rating-track">
            <div class="rating-fill" :style="{ width: `${Math.round((count / Math.max(1, stats.rating_count)) * 100)}%` }" />
          </div>
          <span>{{ count }}</span>
        </div>
      </div>
      <div v-if="stats.daily_playtime.length" class="trend">
        <span class="trend-label">{{ t("近 30 天游玩时长") }}</span>
        <div class="trend-bars">
          <div
            v-for="d in stats.daily_playtime"
            :key="d.day"
            class="trend-bar"
            :style="{ height: `${Math.max(4, Math.round((d.seconds / maxDaily) * 100))}%` }"
            :title="`${d.day}: ${formatDuration(d.seconds)}`"
          />
        </div>
      </div>
    </template>
  </section>
</template>

<style scoped>
.stats-panel {
  padding: 20px 24px;
  margin-bottom: 18px;
}
.stats-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 10px;
}
.stats-head h3 {
  margin: 0;
  font-size: 15px;
}
.stats-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(170px, 1fr));
  gap: 10px;
}
.stat-box {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid var(--line);
  background: var(--surface-2);
}
.stat-box span {
  color: var(--muted);
  font-size: 12px;
}
.stat-box strong {
  font-size: 14px;
  color: var(--text);
}
.stats-error {
  color: var(--danger-text);
  font-size: 12.5px;
}
.stats-muted {
  color: var(--muted);
  font-size: 12.5px;
}
.trend,
.rating-dist {
  margin-top: 14px;
}
.rating-row {
  display: grid;
  grid-template-columns: 28px 1fr 32px;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--muted);
  margin-top: 3px;
}
.rating-track {
  height: 6px;
  border-radius: 3px;
  background: var(--surface-4);
  overflow: hidden;
}
.rating-fill {
  height: 100%;
  background: var(--tag-text, #7c8cff);
}
.trend-label {
  display: block;
  color: var(--muted);
  font-size: 12px;
  margin-bottom: 6px;
}
.trend-bars {
  display: flex;
  align-items: flex-end;
  gap: 4px;
  height: 64px;
}
.trend-bar {
  flex: 1;
  min-width: 4px;
  max-width: 18px;
  border-radius: 3px 3px 0 0;
  background: var(--tag-text, #7c8cff);
  opacity: 0.85;
}
@media (max-width: 620px) {
  .stats-panel {
    padding: 16px;
  }
}
</style>
