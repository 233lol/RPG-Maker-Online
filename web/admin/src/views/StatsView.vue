<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { Refresh, Clock, VideoPlay, TrendCharts, Trophy, Warning } from "@element-plus/icons-vue";
import { api, auth } from "../api";
import type { PlaytimeReport } from "../types";
import { t } from "../i18n";
import { formatDateTime, formatDuration } from "../format";

const days = ref(30);
const loading = ref(true);
const error = ref("");
const report = ref<PlaytimeReport | null>(null);
const globalReport = ref<PlaytimeReport | null>(null);
const scope = ref<"me" | "all">("me");
const isAdmin = computed(() => auth.user?.role === "admin");
let loadSeq = 0;

async function load() {
  const seq = ++loadSeq;
  const requestDays = days.value;
  const requestScope = scope.value;
  loading.value = true;
  error.value = "";
  try {
    if (requestScope === "all" && isAdmin.value) {
      const res = await api<PlaytimeReport>(`/admin/stats/playtime?days=${requestDays}`);
      if (seq !== loadSeq) return;
      globalReport.value = res;
    } else {
      if (scope.value !== "me") scope.value = "me";
      const res = await api<PlaytimeReport>(`/stats/playtime?days=${requestDays}`);
      if (seq !== loadSeq) return;
      report.value = res;
    }
  } catch (e: any) {
    if (seq !== loadSeq) return;
    error.value = e?.message || t("读取游玩统计失败");
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

const current = computed<PlaytimeReport | null>(() => (scope.value === "all" && isAdmin.value ? globalReport.value : report.value));
const showStale = computed(() => loading.value && !!current.value);
const maxDaily = computed(() => Math.max(1, ...(current.value?.daily || []).map((d) => d.seconds)));
const avgDaily = computed(() => {
  const c = current.value;
  if (!c || !c.days) return 0;
  const sum = c.daily.reduce((acc, d) => acc + d.seconds, 0);
  return Math.round(sum / c.days);
});
const todayKey = computed(() => {
  const now = new Date();
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
});
const peakDay = computed(() => {
  const daily = current.value?.daily || [];
  let day = "";
  let max = 0;
  for (const d of daily) {
    if (d.seconds > max) {
      max = d.seconds;
      day = d.day;
    }
  }
  return day;
});
const yTicks = computed(() => {
  const max = maxDaily.value;
  return [
    { value: max, pct: 100 },
    { value: Math.round(max / 2), pct: 50 },
    { value: 0, pct: 0 },
  ];
});

function barHeight(sec: number): string {
  if (sec <= 0) return "0%";
  return `${Math.max(4, Math.round((sec / maxDaily.value) * 100))}%`;
}

function showLabel(i: number, len: number): boolean {
  const step = len <= 7 ? 1 : len <= 14 ? 2 : len <= 31 ? 5 : 14;
  return i % step === 0 || i === len - 1;
}

const achievements = computed(() => report.value?.achievements || []);
const achievementsLoading = computed(() => loading.value && scope.value === "me");

watch([days, scope], () => void load());
onMounted(() => void load());
</script>

<template>
  <div class="page stats-page" :class="{ refreshing: showStale }">
    <div class="page-head">
      <div>
        <p class="eyebrow">STATS</p>
        <h1>{{ t("游玩统计") }}</h1>
        <p class="sub">{{ t("统计游戏内活跃游玩时长（页面可见时按 30 秒心跳累计），支持按天、按游戏和全站维度查看。") }}</p>
      </div>
      <div class="head-actions">
        <el-select v-model="days" size="default" style="width: 130px">
          <el-option :value="7" :label="t('最近 7 天')" />
          <el-option :value="14" :label="t('最近 14 天')" />
          <el-option :value="30" :label="t('最近 30 天')" />
          <el-option :value="90" :label="t('最近 90 天')" />
        </el-select>
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()"
          ><el-icon><Refresh /></el-icon
        ></el-button>
      </div>
    </div>

    <div v-if="isAdmin" class="seg scope-seg">
      <button :class="{ active: scope === 'me' }" :aria-pressed="scope === 'me'" @click="scope = 'me'">{{ t("我的统计") }}</button>
      <button :class="{ active: scope === 'all' }" :aria-pressed="scope === 'all'" @click="scope = 'all'">{{ t("全站统计") }}</button>
    </div>

    <div v-if="error && !current" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取游玩统计失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-else-if="loading && !current" class="panel state-box">
      <el-icon class="is-loading" :size="26"><Refresh /></el-icon>
      <div class="muted">{{ t("正在读取…") }}</div>
    </div>

    <template v-else>
      <div v-if="error" class="panel refresh-error" role="alert">
        <span>{{ t("刷新失败：{error}", { error }) }}</span>
        <el-button size="small" type="primary" plain @click="load()">{{ t("重试") }}</el-button>
      </div>
      <div v-if="showStale" class="refresh-status" role="status">
        <el-icon class="is-loading"><Refresh /></el-icon>
        <span>{{ t("正在刷新…") }}</span>
      </div>
      <section class="stat-grid">
        <div class="panel stat-card">
          <span class="stat-icon"
            ><el-icon><Clock /></el-icon
          ></span>
          <div>
            <div class="stat-value">{{ formatDuration(current?.total_seconds || 0) }}</div>
            <div class="stat-label">{{ t("累计游玩时长") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon green"
            ><el-icon><TrendCharts /></el-icon
          ></span>
          <div>
            <div class="stat-value">{{ formatDuration(current?.today_seconds || 0) }}</div>
            <div class="stat-label">{{ t("今日游玩") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon purple"
            ><el-icon><VideoPlay /></el-icon
          ></span>
          <div>
            <div class="stat-value">{{ formatDuration(avgDaily) }}</div>
            <div class="stat-label">{{ t("周期日均") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon amber"
            ><el-icon><Trophy /></el-icon
          ></span>
          <div>
            <div class="stat-value">{{ current?.games.length || 0 }}</div>
            <div class="stat-label">{{ t("有记录的游戏数") }}</div>
          </div>
        </div>
      </section>

      <section class="panel chart-panel">
        <div class="section-head">
          <div>
            <h2>{{ t("每日游玩时长") }}</h2>
            <p>{{ t("最近 {n} 天，按服务器本地日期汇总", { n: current?.days || days }) }}</p>
          </div>
          <span class="chart-hint">{{ t("悬停或聚焦柱状图查看数值") }}</span>
        </div>
        <div v-if="(current?.daily || []).length" class="chart-wrap">
          <div class="chart-axis" aria-hidden="true">
            <span v-for="tick in yTicks" :key="tick.pct" :style="{ bottom: `${tick.pct}%` }">{{ formatDuration(tick.value) }}</span>
          </div>
          <div class="bar-chart" role="group" :aria-label="t('每日游玩时长')">
            <div class="chart-grid" aria-hidden="true">
              <span v-for="tick in yTicks" :key="tick.pct" :style="{ bottom: `${tick.pct}%` }"></span>
            </div>
            <div
              v-for="(d, i) in current?.daily || []"
              :key="d.day"
              class="bar-col"
              :class="{ today: d.day === todayKey, peak: d.day === peakDay && d.seconds > 0 }"
              tabindex="0"
              role="img"
              :aria-label="`${d.day}: ${formatDuration(d.seconds)}`"
            >
              <span class="bar-tip" aria-hidden="true">{{ d.day }} · {{ formatDuration(d.seconds) }}</span>
              <div class="bar-track">
                <div class="bar-fill" :style="{ height: barHeight(d.seconds) }"></div>
              </div>
              <span class="bar-label">{{ showLabel(i, (current?.daily || []).length) ? d.day.slice(5) : "" }}</span>
            </div>
          </div>
        </div>
        <div v-else class="empty-inline">{{ t("暂无游玩记录") }}</div>
      </section>

      <section class="panel table-panel">
        <div class="section-head">
          <div>
            <h2>{{ scope === "all" && isAdmin ? t("全站游戏排行") : t("各游戏游玩时长") }}</h2>
            <p>{{ t("按累计时长从高到低排序") }}</p>
          </div>
        </div>
        <el-table v-if="current?.games.length" :data="current.games" style="width: 100%">
          <el-table-column :label="t('游戏')" min-width="220">
            <template #default="{ row }">
              <router-link v-if="scope !== 'all'" :to="`/games/${row.game_id}`" class="game-link">{{ row.name }}</router-link>
              <span v-else>{{ row.name }}</span>
            </template>
          </el-table-column>
          <el-table-column :label="t('引擎')" width="90">
            <template #default="{ row }"
              ><span class="engine-pill" :class="row.engine">{{ row.engine.toUpperCase() }}</span></template
            >
          </el-table-column>
          <el-table-column :label="t('累计游玩时长')" width="160">
            <template #default="{ row }">{{ formatDuration(row.seconds) }}</template>
          </el-table-column>
          <el-table-column :label="t('启动次数')" width="110">
            <template #default="{ row }">{{ row.play_count }}</template>
          </el-table-column>
          <el-table-column :label="t('最近游玩')" width="190">
            <template #default="{ row }">{{ formatDateTime(row.last_played_at) }}</template>
          </el-table-column>
        </el-table>
        <div v-else-if="loading" class="state-box compact">
          <el-icon class="is-loading" :size="24"><Refresh /></el-icon>
          <div class="muted">{{ t("正在读取…") }}</div>
        </div>
        <div v-else class="state-box compact">
          <span class="state-icon"
            ><el-icon><TrendCharts /></el-icon
          ></span>
          <div class="state-title">{{ t("暂无游玩记录") }}</div>
          <p class="state-desc">{{ t("启动任意游戏后会自动开始统计。") }}</p>
        </div>
      </section>

      <section v-if="scope === 'all' && isAdmin && current?.users?.length" class="panel table-panel">
        <div class="section-head">
          <div>
            <h2>{{ t("玩家游玩排行") }}</h2>
            <p>{{ t("按累计时长从高到低排序") }}</p>
          </div>
        </div>
        <el-table :data="current.users" style="width: 100%">
          <el-table-column :label="t('用户')" min-width="180">
            <template #default="{ row }">{{ row.username }}</template>
          </el-table-column>
          <el-table-column :label="t('累计游玩时长')" width="180">
            <template #default="{ row }">{{ formatDuration(row.seconds) }}</template>
          </el-table-column>
          <el-table-column :label="t('启动次数')" width="120">
            <template #default="{ row }">{{ row.play_count }}</template>
          </el-table-column>
        </el-table>
      </section>
    </template>
  </div>

    <UserAchievements v-if="scope === 'me'" :achievements="achievements" :loading="achievementsLoading" />
  </template>

<style scoped>
.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.scope-seg {
  margin-bottom: 16px;
}
.refresh-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 16px;
  margin-bottom: 14px;
  color: var(--danger-text);
  font-size: 13px;
}
.refresh-status {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin-bottom: 10px;
  color: var(--muted);
  font-size: 12px;
}
.stats-page.refreshing .stat-grid,
.stats-page.refreshing .chart-panel,
.stats-page.refreshing .table-panel {
  opacity: 0.62;
}
.stat-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 14px;
  margin-bottom: 18px;
}
.stat-card {
  display: flex;
  align-items: center;
  gap: 13px;
  padding: 18px;
}
.stat-icon {
  width: 42px;
  height: 42px;
  border-radius: 13px;
  display: grid;
  place-items: center;
  font-size: 20px;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
  flex: none;
}
.stat-icon.green {
  color: var(--success-text);
  background: var(--success-soft);
  border-color: var(--success-border);
}
.stat-icon.purple {
  color: var(--purple);
  background: var(--purple-soft);
  border-color: var(--purple-border);
}
.stat-icon.amber {
  color: var(--rating);
  background: var(--warn-soft);
  border-color: var(--warn-border);
}
.stat-value {
  font-size: 21px;
  font-weight: 700;
  color: var(--text);
  line-height: 1.25;
}
.stat-label {
  margin-top: 3px;
  color: var(--muted);
  font-size: 12px;
}
.chart-panel,
.table-panel {
  padding: 18px 20px;
  margin-bottom: 18px;
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.section-head h2 {
  margin: 0;
  font-size: 16px;
}
.section-head p {
  margin: 4px 0 0;
  color: var(--muted);
  font-size: 12px;
}
.chart-hint {
  color: var(--faint);
  font-size: 11.5px;
  white-space: nowrap;
}
.chart-wrap {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}
.chart-axis {
  position: relative;
  flex: none;
  width: 58px;
  height: 170px;
  margin-top: 28px;
  margin-bottom: 20px;
}
.chart-axis span {
  position: absolute;
  right: 0;
  transform: translateY(50%);
  color: var(--faint);
  font-size: 10px;
  line-height: 1;
  white-space: nowrap;
}
.bar-chart {
  position: relative;
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: stretch;
  gap: 4px;
  height: 218px;
  padding: 28px 2px 0;
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: thin;
}
.chart-grid {
  position: absolute;
  top: 28px;
  right: 0;
  bottom: 20px;
  left: 0;
  pointer-events: none;
}
.chart-grid span {
  position: absolute;
  left: 0;
  right: 0;
  border-top: 1px dashed var(--line);
}
.bar-col {
  position: relative;
  z-index: 1;
  flex: 1 0 10px;
  min-width: 10px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  height: 100%;
  outline-offset: 3px;
  border-radius: 6px;
}
.bar-track {
  flex: 1;
  width: 100%;
  max-width: 26px;
  display: flex;
  align-items: flex-end;
  border-radius: 6px;
  background: var(--surface-2);
  overflow: hidden;
}
.bar-fill {
  width: 100%;
  border-radius: 6px 6px 0 0;
  background: var(--chart-bar);
  transition: height 0.25s ease;
}
.bar-col.today .bar-fill {
  background: linear-gradient(180deg, #78e6c8, #2bbf9e);
}
.bar-col.peak .bar-label {
  color: var(--rating);
  font-weight: 700;
}
.bar-col.today .bar-label {
  color: var(--accent);
  font-weight: 700;
}
.bar-label {
  height: 14px;
  font-size: 10px;
  color: var(--faint);
  white-space: nowrap;
}
.bar-tip {
  position: absolute;
  left: 50%;
  bottom: calc(100% + 4px);
  z-index: 3;
  padding: 3px 7px;
  border-radius: 6px;
  border: 1px solid var(--line-strong);
  background: var(--panel-solid);
  color: var(--text);
  font-size: 11px;
  line-height: 1.3;
  white-space: nowrap;
  pointer-events: none;
  opacity: 0;
  transform: translate(-50%, 3px);
  transition:
    opacity 0.12s ease,
    transform 0.12s ease;
  box-shadow: 0 6px 18px rgba(0, 0, 0, 0.24);
}
.bar-col:hover .bar-tip,
.bar-col:focus-visible .bar-tip {
  opacity: 1;
  transform: translate(-50%, 0);
}
.empty-inline {
  padding: 26px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
.game-link {
  color: var(--tag-text);
}
.engine-pill {
  display: inline-block;
  padding: 2px 7px;
  border-radius: 6px;
  font-size: 11px;
  font-weight: 700;
  background: var(--accent-soft);
  color: var(--tag-text);
}
.engine-pill.mz {
  background: var(--success-soft);
  color: var(--success-text);
}
@media (max-width: 960px) {
  .stat-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@media (max-width: 700px) {
  .chart-hint {
    display: none;
  }
  .chart-axis {
    width: 46px;
  }
  .chart-axis span {
    font-size: 9px;
  }
}
@media (max-width: 480px) {
  .stat-grid {
    grid-template-columns: 1fr;
  }
  .stat-card {
    padding: 14px;
  }
  .stat-value {
    font-size: 17px;
  }
}
</style>
