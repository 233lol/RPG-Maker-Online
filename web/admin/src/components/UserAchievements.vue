<script setup lang="ts">
import { computed } from "vue";
import type { AchievementProgress } from "../types";
import { t } from "../i18n";
import { formatDateTime, formatDuration } from "../format";
import { achievementDescription, achievementTitle } from "../game_status";

const props = defineProps<{
  achievements: AchievementProgress[];
  loading?: boolean;
}>();

const unlockedCount = computed(() => props.achievements.filter((a) => a.unlocked).length);

function progressLabel(a: AchievementProgress): string {
  const current = Math.min(a.progress, a.target);
  if (a.unit === "seconds") {
    return `${formatDuration(current)} / ${formatDuration(a.target)}`;
  }
  if (a.unit === "days") {
    return t("{n} / {target} 天", { n: current, target: a.target });
  }
  return `${current} / ${a.target}`;
}

function percent(a: AchievementProgress): number {
  if (!a.target) return 0;
  return Math.min(100, Math.round((a.progress / a.target) * 100));
}
</script>

<template>
  <section class="panel achievements-panel">
    <div class="achievements-head">
      <div>
        <h2>{{ t("个人成就") }}</h2>
        <p class="sub">{{ t("根据游玩时长、通关、收藏、评价与快照自动解锁，并记录首次解锁时间。") }}</p>
      </div>
      <span v-if="!loading" class="achievement-count">{{
        t("已解锁 {n} / {total}", { n: unlockedCount, total: achievements.length })
      }}</span>
    </div>
    <div v-if="loading && !achievements.length" class="achievement-empty">{{ t("正在读取…") }}</div>
    <div v-else-if="!achievements.length" class="achievement-empty">{{ t("暂无成就数据") }}</div>
    <div v-else class="achievement-grid">
      <article
        v-for="a in achievements"
        :key="a.id"
        class="achievement-card"
        :class="{ unlocked: a.unlocked }"
        :aria-label="`${achievementTitle(a.id)}：${achievementDescription(a.id)}`"
      >
        <div class="achievement-top">
          <span class="achievement-badge" aria-hidden="true">{{ a.unlocked ? "★" : "☆" }}</span>
          <div class="achievement-name">
            <strong>{{ achievementTitle(a.id) }}</strong>
            <span>{{ achievementDescription(a.id) }}</span>
          </div>
        </div>
        <div
          class="achievement-bar"
          role="progressbar"
          :aria-valuenow="percent(a)"
          aria-valuemin="0"
          aria-valuemax="100"
          :aria-label="t('成就进度')"
        >
          <span :style="{ width: `${percent(a)}%` }"></span>
        </div>
        <div class="achievement-foot">
          <span>{{ progressLabel(a) }}</span>
          <span v-if="a.unlocked && a.unlocked_at">{{ t("解锁于 {time}", { time: formatDateTime(a.unlocked_at) }) }}</span>
          <span v-else-if="a.unlocked">{{ t("已解锁") }}</span>
          <span v-else>{{ t("未解锁") }}</span>
        </div>
      </article>
    </div>
  </section>
</template>

<style scoped>
.achievements-panel {
  padding: 18px 20px;
  margin-top: 18px;
}
.achievements-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.achievements-head h2 {
  margin: 0;
  font-size: 17px;
}
.achievement-count {
  flex: none;
  padding: 3px 10px;
  border-radius: 99px;
  font-size: 12px;
  font-weight: 600;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
}
.achievement-empty {
  padding: 20px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
.achievement-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 12px;
}
.achievement-card {
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
  opacity: 0.78;
}
.achievement-card.unlocked {
  opacity: 1;
  border-color: var(--success-border);
  background: var(--success-soft);
}
.achievement-top {
  display: flex;
  align-items: flex-start;
  gap: 10px;
}
.achievement-badge {
  flex: none;
  font-size: 20px;
  line-height: 1.1;
  color: var(--rating);
}
.achievement-card:not(.unlocked) .achievement-badge {
  color: var(--faint);
}
.achievement-name {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.achievement-name strong {
  font-size: 13.5px;
}
.achievement-name span {
  font-size: 12px;
  color: var(--muted);
  line-height: 1.45;
}
.achievement-bar {
  height: 5px;
  margin: 10px 0 7px;
  border-radius: 99px;
  background: var(--line);
  overflow: hidden;
}
.achievement-bar span {
  display: block;
  height: 100%;
  border-radius: 99px;
  background: var(--accent-2);
}
.achievement-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 11.5px;
  color: var(--muted);
  font-variant-numeric: tabular-nums;
}
</style>
