<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ArrowLeft, Refresh, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { GameCollection } from "../types";
import { t } from "../i18n";
import { formatDateTime } from "../format";
import { gameStatusLabel, gameStatusTagType } from "../game_status";

const route = useRoute();
const router = useRouter();
const id = Number(route.params.id);
const collection = ref<GameCollection | null>(null);
const loading = ref(true);
const error = ref("");

async function load() {
  loading.value = true;
  error.value = "";
  try {
    const res = await api<{ collection: GameCollection }>(`/collections/${id}`);
    collection.value = res.collection;
  } catch (e: any) {
    error.value = e?.message || t("读取游戏清单失败");
  } finally {
    loading.value = false;
  }
}

const games = computed(() => collection.value?.games || []);
const initial = computed(() => (collection.value?.name || "?").slice(0, 1).toUpperCase());

onMounted(() => void load());
</script>

<template>
  <div class="page collection-page">
    <div class="page-head">
      <div>
        <button type="button" class="back-link" @click="router.back()">
          <el-icon><ArrowLeft /></el-icon>
          <span>{{ t("返回") }}</span>
        </button>
        <p class="eyebrow">COLLECTION</p>
        <h1>{{ collection?.name || t("游戏清单") }}</h1>
        <p v-if="collection" class="sub">
          <router-link v-if="collection.username" :to="`/users/${collection.user_id}`" class="owner-link"
            >@{{ collection.username }}</router-link
          >
          · {{ t("{n} 个游戏", { n: games.length }) }} · {{ collection.is_public ? t("公开") : t("私有") }} ·
          {{ t("更新于 {time}", { time: formatDateTime(collection.updated_at) }) }}
        </p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()">
          <el-icon><Refresh /></el-icon>
        </el-button>
      </div>
    </div>

    <div v-if="error && !collection" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取游戏清单失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>
    <div v-else-if="loading && !collection" class="panel state-box">
      <el-icon class="is-loading" :size="28"><Refresh /></el-icon>
      <div class="muted">{{ t("正在读取…") }}</div>
    </div>
    <template v-else-if="collection">
      <section v-if="collection.description" class="panel collection-desc">{{ collection.description }}</section>
      <div v-if="!games.length" class="panel state-box">
        <span class="state-icon muted" aria-hidden="true">{{ initial }}</span>
        <div class="state-title">{{ t("清单中还没有可见的游戏") }}</div>
      </div>
      <div v-else class="collection-grid">
        <router-link v-for="g in games" :key="g.id" :to="`/games/${g.id}`" class="collection-game panel">
          <div class="collection-cover" :class="`v${g.id % 5}`">
            <img v-if="g.has_icon" :src="`/api/v1/games/${g.id}/icon`" :alt="g.name" loading="lazy" />
            <span v-else aria-hidden="true">{{ g.name.slice(0, 1).toUpperCase() }}</span>
          </div>
          <div class="collection-game-main">
            <strong>{{ g.name }}</strong>
            <div class="collection-game-meta">
              <span class="engine-chip">{{ g.engine.toUpperCase() }}</span>
              <span v-if="g.status" class="status-chip" :class="gameStatusTagType(g.status)">{{ gameStatusLabel(g.status) }}</span>
              <span v-if="!g.enabled">{{ t("已停用") }}</span>
            </div>
          </div>
        </router-link>
      </div>
    </template>
  </div>
</template>

<style scoped>
.back-link {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-bottom: 8px;
  border: none;
  background: none;
  color: var(--muted);
  cursor: pointer;
  font-family: inherit;
  font-size: 13px;
  padding: 0;
}
.back-link:hover {
  color: var(--text);
}
.owner-link {
  color: var(--accent-2);
}
.collection-desc {
  padding: 16px 18px;
  margin-bottom: 16px;
  color: var(--muted);
  white-space: pre-line;
  line-height: 1.7;
}
.collection-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(230px, 1fr));
  gap: 14px;
}
.collection-game {
  display: flex;
  gap: 12px;
  align-items: center;
  padding: 12px;
  transition: border-color 0.15s ease;
}
.collection-game:hover {
  border-color: var(--accent-border);
}
.collection-cover {
  flex: none;
  width: 56px;
  height: 74px;
  border-radius: 10px;
  overflow: hidden;
  display: grid;
  place-items: center;
  font-weight: 800;
  color: #fff;
  background: var(--cover-v0);
}
.collection-cover.v1 {
  background: var(--cover-v1);
}
.collection-cover.v2 {
  background: var(--cover-v2);
}
.collection-cover.v3 {
  background: var(--cover-v3);
}
.collection-cover.v4 {
  background: var(--cover-v4);
}
.collection-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}
.collection-game-main {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.collection-game-main strong {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.collection-game-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
  color: var(--faint);
  font-size: 12px;
}
</style>
