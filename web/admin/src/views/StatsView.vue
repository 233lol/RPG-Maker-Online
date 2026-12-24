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

async function load() {
  loading.value = true;
  error.value = "";
  try {
    if (scope.value === "all" && isAdmin.value) {
      globalReport.value = await api<PlaytimeReport>(`/admin/stats/playtime?days=${days.value}`);
    } else {
      scope.value = "me";
      report.value = await api<PlaytimeReport>(`/stats/playtime?days=${days.value}`);
    }
  } catch (e: any) {
    error.value = e?.message || t("读取游玩统计失败");
  } finally {
    loading.value = false;
  }
}

const current = computed<PlaytimeReport | null>(() => (scope.value === "all" && isAdmin.value ? globalReport.value : report.value));
const maxDaily = computed(() => Math.max(1, ...(current.value?.daily || []).map((d) => d.seconds)));
const avgDaily = computed(() => {
  const c = current.value;
  if (!c || !c.days) return 0;
  const sum = c.daily.reduce((acc, d) => acc + d.seconds, 0);
  return Math.round(sum / c.days);
});

function barHeight(sec: number): string {
  if (sec <= 0) return "0%";
  return `${Math.max(4, Math.round((sec / maxDaily.value) * 100))}%`;
}

function showLabel(i: number, len: number): boolean {
  const step = len <= 7 ? 1 : len <= 14 ? 2 : len <= 31 ? 5 : 14;
  return i % step === 0 || i === len - 1;
}

watch([days, scope], () => void load());
onMounted(() => void load());
</script>

<template>
  <div class="page stats-page">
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

    <div v-if="error" class="panel state-box state-error" role="alert">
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
        </div>
        <div class="bar-chart">
          <div v-for="(d, i) in current?.daily || []" :key="d.day" class="bar-col" :title="`${d.day} · ${formatDuration(d.seconds)}`">
            <div class="bar-track">
              <div class="bar-fill" :style="{ height: barHeight(d.seconds) }"></div>
            </div>
            <span class="bar-label">{{ showLabel(i, (current?.daily || []).length) ? d.day.slice(5) : "" }}</span>
          </div>
        </div>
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
  color: #aab7ff;
  background: rgba(127, 143, 255, 0.14);
  border: 1px solid rgba(127, 143, 255, 0.22);
  flex: none;
}
.stat-icon.green {
  color: #7ef0d2;
  background: rgba(95, 227, 192, 0.12);
  border-color: rgba(95, 227, 192, 0.22);
}
.stat-icon.purple {
  color: #d5b3ff;
  background: rgba(186, 140, 255, 0.13);
  border-color: rgba(186, 140, 255, 0.22);
}
.stat-icon.amber {
  color: #ffd18a;
  background: rgba(255, 182, 92, 0.12);
  border-color: rgba(255, 182, 92, 0.22);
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
.bar-chart {
  display: flex;
  align-items: stretch;
  gap: 4px;
  height: 190px;
  padding: 8px 2px 0;
  overflow-x: auto;
}
.bar-col {
  flex: 1 0 10px;
  min-width: 10px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  height: 100%;
}
.bar-track {
  flex: 1;
  width: 100%;
  max-width: 26px;
  display: flex;
  align-items: flex-end;
  border-radius: 6px;
  background: rgba(255, 255, 255, 0.035);
  overflow: hidden;
}
.bar-fill {
  width: 100%;
  border-radius: 6px 6px 0 0;
  background: linear-gradient(180deg, #8fa2ff, #5fe3c0);
  transition: height 0.25s ease;
}
.bar-label {
  height: 14px;
  font-size: 10px;
  color: var(--faint);
  white-space: nowrap;
}
.empty-inline {
  padding: 26px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
.game-link {
  color: #aab7ff;
}
.engine-pill {
  display: inline-block;
  padding: 2px 7px;
  border-radius: 6px;
  font-size: 11px;
  font-weight: 700;
  background: rgba(127, 143, 255, 0.14);
  color: #aab7ff;
}
.engine-pill.mz {
  background: rgba(95, 227, 192, 0.12);
  color: #7ef0d2;
}
@media (max-width: 960px) {
  .stat-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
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
