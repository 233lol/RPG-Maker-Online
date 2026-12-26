<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage } from "element-plus";
import { Refresh, Search, Star, StarFilled, Setting, VideoPlay, Warning } from "@element-plus/icons-vue";
import { api, auth } from "../api";
import type { GameListResponse, GameSummary, LocalizedTag } from "../types";
import { locale, t } from "../i18n";
import { formatBytes, formatDuration, formatTimeAgo } from "../format";
import { libraryStateFromQuery, queryFromLibraryState, sameLibraryQuery, type LibraryFilter, type LibrarySort } from "../library_query";
import { gameLocalizedTags, localizedTagName, localizedTagSearchText, normalizeTagKey, parseTagFilterValue, tagAliases } from "../tags";

const route = useRoute();
const router = useRouter();
const initialQueryState = libraryStateFromQuery(route.query);

const games = ref<GameSummary[]>([]);
const loading = ref(true);
const error = ref("");
const search = ref(initialQueryState.search);
const filter = ref<LibraryFilter>(initialQueryState.filter);
const sort = ref<LibrarySort>(initialQueryState.sort);
const selectedTags = ref<string[]>(parseTagFilterValue(initialQueryState.tag));
const tagsExpanded = ref(false);
const TAG_COLLAPSED_LIMIT = 12;
const launchingId = ref<number | null>(null);
const failedIcons = ref<Record<number, boolean>>({});
let loadSeq = 0;

function currentQueryState() {
  return {
    search: search.value,
    filter: filter.value,
    sort: sort.value,
    tag: selectedTags.value.join(","),
  };
}

function applyQueryState() {
  const next = libraryStateFromQuery(route.query);
  if (next.search !== search.value) search.value = next.search;
  if (next.filter !== filter.value) filter.value = next.filter;
  if (next.sort !== sort.value) sort.value = next.sort;
  const nextTags = parseTagFilterValue(next.tag);
  if (nextTags.join(",") !== selectedTags.value.join(",")) selectedTags.value = nextTags;
}

watch([search, filter, sort, selectedTags], () => {
  const next = queryFromLibraryState(route.query, currentQueryState());
  if (!sameLibraryQuery(next, route.query)) void router.replace({ path: route.path, query: next });
});

watch(
  () => route.query,
  () => {
    if (route.name === "library") applyQueryState();
  }
);

async function load(silent = false) {
  const seq = ++loadSeq;
  if (!silent) loading.value = true;
  error.value = "";
  try {
    const res = await api<GameListResponse>("/games");
    if (seq !== loadSeq) return;
    games.value = res.games;
  } catch (e: any) {
    if (seq !== loadSeq) return;
    error.value = e?.message || t("读取游戏库失败");
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

onMounted(() => void load());

const refreshing = computed(() => loading.value && games.value.length > 0);

function gameHasSelectedTag(g: GameSummary, selected: string): boolean {
  return gameLocalizedTags(g).some((tag) => tagAliases(tag).has(selected));
}

const filtered = computed(() => {
  const q = search.value.trim().toLowerCase();
  const selected = selectedTags.value;
  let list = games.value.filter((g) => {
    if (filter.value === "favorite" && !g.favorite) return false;
    if (filter.value === "played" && !g.last_played_at) return false;
    if (selected.length && !selected.every((tag) => gameHasSelectedTag(g, tag))) return false;
    if (!q) return true;
    return [
      g.name,
      g.title,
      g.description,
      g.tags,
      localizedTagSearchText(gameLocalizedTags(g)),
      g.developer,
      g.publisher,
      g.engine,
      g.version,
    ]
      .join(" ")
      .toLowerCase()
      .includes(q);
  });
  list = [...list];
  const byName = (a: GameSummary, b: GameSummary) => a.name.localeCompare(b.name, "zh-Hans-CN");
  const byRecent = (a: GameSummary, b: GameSummary) => (b.last_played_at || 0) - (a.last_played_at || 0);
  switch (sort.value) {
    case "name":
      list.sort(byName);
      break;
    case "favorite":
      list.sort((a, b) => Number(b.favorite) - Number(a.favorite) || byRecent(a, b) || byName(a, b));
      break;
    case "saves":
      list.sort((a, b) => b.save_count - a.save_count || byName(a, b));
      break;
    case "rating":
      list.sort(
        (a, b) =>
          (b.rating_avg || 0) - (a.rating_avg || 0) || (b.rating_count || 0) - (a.rating_count || 0) || byRecent(a, b) || byName(a, b)
      );
      break;
    case "playtime":
      list.sort((a, b) => (b.playtime_seconds || 0) - (a.playtime_seconds || 0) || byRecent(a, b) || byName(a, b));
      break;
    default:
      list.sort((a, b) => byRecent(a, b) || Number(b.favorite) - Number(a.favorite) || byName(a, b));
  }
  return list;
});

interface TagOption {
  key: string;
  names: Record<string, string>;
  label: string;
  count: number;
}

const tagOptions = computed<TagOption[]>(() => {
  const groups = new Map<string, { names: Record<string, string>; games: Set<number> }>();
  for (const g of games.value) {
    for (const tag of gameLocalizedTags(g)) {
      const key = normalizeTagKey(tag.key) || normalizeTagKey(localizedTagName(tag, "zh"));
      if (!key) continue;
      let group = groups.get(key);
      if (!group) {
        group = { names: {}, games: new Set<number>() };
        groups.set(key, group);
      }
      group.games.add(g.id);
      for (const [lang, name] of Object.entries(tag.names || {})) {
        if (name && !group.names[lang]) group.names[lang] = name;
      }
    }
  }
  return [...groups.entries()]
    .map(([key, group]) => {
      const tag: LocalizedTag = { key, names: group.names };
      return { key, names: group.names, label: localizedTagName(tag, locale.value), count: group.games.size };
    })
    .sort((a, b) => b.count - a.count || a.label.localeCompare(b.label, "zh-Hans-CN"));
});

const visibleTagOptions = computed<TagOption[]>(() => {
  if (tagsExpanded.value || tagOptions.value.length <= TAG_COLLAPSED_LIMIT) return tagOptions.value;
  return tagOptions.value.filter((tag, index) => index < TAG_COLLAPSED_LIMIT || selectedTags.value.includes(tag.key));
});

function toggleTag(tag: string) {
  const key = normalizeTagKey(tag);
  if (!key) return;
  const next = selectedTags.value.includes(key) ? selectedTags.value.filter((item) => item !== key) : [...selectedTags.value, key];
  selectedTags.value = next;
}

function resetFilters() {
  search.value = "";
  filter.value = "all";
  selectedTags.value = [];
  tagsExpanded.value = false;
}

const favoriteCount = computed(() => games.value.filter((g) => g.favorite).length);
const playedCount = computed(() => games.value.filter((g) => g.last_played_at).length);
const continueGames = computed(() =>
  games.value
    .filter((g) => g.enabled && g.last_played_at)
    .sort((a, b) => (b.last_played_at || 0) - (a.last_played_at || 0))
    .slice(0, 3)
);

function gameTagList(g: GameSummary): LocalizedTag[] {
  return gameLocalizedTags(g).slice(0, 3);
}

async function toggleFavorite(g: GameSummary) {
  const prev = g.favorite;
  g.favorite = !prev;
  try {
    const res = await api<{ favorite: boolean }>(`/games/${g.id}/favorite`, { method: "POST" });
    g.favorite = res.favorite;
  } catch (e: any) {
    g.favorite = prev;
    ElMessage.error(e?.message || t("操作失败"));
  }
}

function onLaunch(g: GameSummary) {
  launchingId.value = g.id;
  // The form opens the game in a new tab; refresh shortly afterwards so the
  // "last played" state reflects the new session.
  window.setTimeout(() => {
    launchingId.value = null;
    void load(true);
  }, 1400);
}

function initialOf(g: GameSummary): string {
  const s = (g.name || "?").trim();
  return s ? s.slice(0, 1).toUpperCase() : "?";
}
</script>

<template>
  <div class="page library-page" :class="{ refreshing }">
    <div class="page-head">
      <div>
        <p class="eyebrow">LIBRARY</p>
        <h1>{{ t("我的游戏库") }}</h1>
        <p class="sub">
          {{ t("共 {n} 个游戏", { n: games.length }) }} · {{ favoriteCount }} {{ t("个收藏") }} · {{ playedCount }} {{ t("个玩过") }}
          <template v-if="auth.user?.role === 'admin'"> · {{ t("原始目录只读挂载，原文件不会被修改") }}</template>
        </p>
      </div>
      <div class="head-actions">
        <el-button v-if="auth.user?.role === 'admin'" @click="router.push('/admin/games')">
          <el-icon><Setting /></el-icon>
          <span>{{ t("管理游戏") }}</span>
        </el-button>
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()">
          <el-icon><Refresh /></el-icon>
        </el-button>
      </div>
    </div>

    <div class="toolbar panel">
      <el-input
        v-model="search"
        class="toolbar-search"
        size="large"
        clearable
        :aria-label="t('搜索游戏')"
        :placeholder="t('搜索游戏名称、标签或简介…')"
      >
        <template #prefix
          ><el-icon><Search /></el-icon
        ></template>
      </el-input>
      <div class="seg">
        <button :class="{ active: filter === 'all' }" :aria-pressed="filter === 'all'" @click="filter = 'all'">
          {{ t("全部") }} <em>{{ games.length }}</em>
        </button>
        <button :class="{ active: filter === 'favorite' }" :aria-pressed="filter === 'favorite'" @click="filter = 'favorite'">
          {{ t("收藏") }} <em>{{ favoriteCount }}</em>
        </button>
        <button :class="{ active: filter === 'played' }" :aria-pressed="filter === 'played'" @click="filter = 'played'">
          {{ t("玩过") }} <em>{{ playedCount }}</em>
        </button>
      </div>
      <el-select v-model="sort" class="sort-select" size="large" style="width: 150px" :aria-label="t('排序方式')">
        <el-option :label="t('最近游玩')" value="recent" />
        <el-option :label="t('收藏优先')" value="favorite" />
        <el-option :label="t('评分最高')" value="rating" />
        <el-option :label="t('游玩时长')" value="playtime" />
        <el-option :label="t('存档最多')" value="saves" />
        <el-option :label="t('按名称')" value="name" />
      </el-select>
      <div v-if="tagOptions.length" class="tag-filter" :class="{ expanded: tagsExpanded }">
        <span class="filter-label">{{ t("标签") }}</span>
        <div class="tag-chips">
          <button
            v-for="tag in visibleTagOptions"
            :key="tag.key"
            class="filter-chip"
            :class="{ active: selectedTags.includes(tag.key) }"
            :aria-pressed="selectedTags.includes(tag.key)"
            :title="t('按标签筛选，可多选')"
            @click="toggleTag(tag.key)"
          >
            {{ tag.label }} <em>{{ tag.count }}</em>
          </button>
          <button v-if="selectedTags.length" class="filter-clear" @click="selectedTags = []">{{ t("清除标签") }}</button>
          <button
            v-if="tagOptions.length > TAG_COLLAPSED_LIMIT"
            type="button"
            class="filter-toggle"
            :aria-expanded="tagsExpanded"
            @click="tagsExpanded = !tagsExpanded"
          >
            {{ tagsExpanded ? t("收起标签") : t("全部标签（{n}）", { n: tagOptions.length }) }}
          </button>
        </div>
      </div>
    </div>

    <section v-if="continueGames.length && games.length" class="continue-panel panel">
      <div class="continue-head">
        <span class="continue-title">{{ t("继续游玩") }}</span>
        <span class="continue-sub">{{ t("从上次的进度接着玩") }}</span>
      </div>
      <div class="continue-row">
        <article v-for="g in continueGames" :key="g.id" class="continue-card">
          <div class="continue-thumb" :class="`v${g.id % 5}`">
            <img
              v-if="g.has_icon && !failedIcons[g.id]"
              :src="`/api/v1/games/${g.id}/icon`"
              :alt="g.name"
              @error="failedIcons[g.id] = true"
            />
            <span v-else>{{ initialOf(g) }}</span>
          </div>
          <div class="continue-info">
            <div class="continue-name" :title="g.name">{{ g.name }}</div>
            <div class="continue-meta">
              <span>{{ formatTimeAgo(g.last_played_at) }}</span>
              <template v-if="g.playtime_seconds">
                <span class="dot">·</span>
                <span>{{ t("累计") }} {{ formatDuration(g.playtime_seconds) }}</span>
              </template>
            </div>
          </div>
          <div class="continue-actions">
            <form :action="`/launch/${g.id}`" method="post" target="_blank" class="launch-form" @submit="onLaunch(g)">
              <button type="submit" class="play-btn" :disabled="launchingId === g.id">
                <svg viewBox="0 0 24 24" width="15" height="15" aria-hidden="true">
                  <path d="M8 5.5v13l11-6.5-11-6.5Z" fill="currentColor" />
                </svg>
                <span>{{ launchingId === g.id ? t("正在启动…") : t("继续游戏") }}</span>
              </button>
            </form>
            <router-link :to="`/games/${g.id}`" class="manage-btn">{{ t("存档管理") }}</router-link>
          </div>
        </article>
      </div>
    </section>

    <div v-if="error && !games.length" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("游戏库加载失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-if="error && games.length" class="panel refresh-error" role="alert">
      <div class="refresh-error-text">
        <strong>{{ t("刷新失败：{error}", { error }) }}</strong>
        <small>{{ t("当前显示上次加载的结果") }}</small>
      </div>
      <el-button size="small" type="primary" plain @click="load()">{{ t("重试") }}</el-button>
    </div>
    <div v-if="refreshing" class="refresh-status" role="status">
      <el-icon class="is-loading"><Refresh /></el-icon>
      <span>{{ t("正在刷新…") }}</span>
    </div>

    <div v-if="loading && games.length === 0" class="game-grid" aria-hidden="true">
      <div v-for="i in 8" :key="i" class="game-card skeleton">
        <div class="cover shimmer"></div>
        <div class="card-body">
          <div class="line shimmer w70"></div>
          <div class="line shimmer w45"></div>
          <div class="line shimmer w90"></div>
        </div>
      </div>
    </div>

    <template v-else-if="games.length === 0 && !error">
      <div class="panel state-box">
        <span class="state-icon"
          ><el-icon><VideoPlay /></el-icon
        ></span>
        <div class="state-title">{{ t("游戏库还是空的") }}</div>
        <template v-if="auth.user?.role === 'admin'">
          <p class="state-desc">{{ t("前往“游戏管理”扫描服务器上的 RPG Maker MV / MZ 游戏目录，登记后即可在浏览器中运行。") }}</p>
          <div class="state-actions">
            <el-button type="primary" @click="router.push('/admin/games')">{{ t("去添加游戏") }}</el-button>
          </div>
        </template>
        <p v-else class="state-desc">{{ t("管理员还没有登记游戏，请稍后再来看看。") }}</p>
      </div>
    </template>

    <template v-else-if="games.length > 0 && filtered.length === 0">
      <div class="panel state-box">
        <span class="state-icon muted"
          ><el-icon><Search /></el-icon
        ></span>
        <div class="state-title">{{ t("没有找到匹配的游戏") }}</div>
        <p class="state-desc">{{ t("试试更换关键词，或切换筛选条件。") }}</p>
        <div class="state-actions">
          <el-button @click="resetFilters">{{ t("清除筛选") }}</el-button>
        </div>
      </div>
    </template>

    <div v-else-if="games.length > 0" class="game-grid">
      <article v-for="g in filtered" :key="g.id" class="game-card" :class="{ disabled: !g.enabled }">
        <div class="cover" :class="`v${g.id % 5}`">
          <img
            v-if="g.has_icon && !failedIcons[g.id]"
            class="cover-img"
            :src="`/api/v1/games/${g.id}/icon`"
            :alt="g.name"
            loading="lazy"
            @error="failedIcons[g.id] = true"
          />
          <div v-else class="cover-fallback">
            <span class="monogram">{{ initialOf(g) }}</span>
            <span class="cover-sub">{{ g.engine === "mv" ? "RPG Maker MV" : "RPG Maker MZ" }}</span>
          </div>
          <div class="cover-shade"></div>
          <span class="engine-badge cover-engine" :class="g.engine">{{ g.engine.toUpperCase() }}</span>
          <button
            type="button"
            class="fav-btn"
            :class="{ active: g.favorite }"
            :title="g.favorite ? t('取消收藏') : t('收藏')"
            :aria-label="g.favorite ? t('取消收藏') : t('收藏')"
            :aria-pressed="g.favorite"
            @click="toggleFavorite(g)"
          >
            <el-icon><StarFilled v-if="g.favorite" /><Star v-else /></el-icon>
          </button>
          <span v-if="!g.enabled" class="disabled-chip">{{ t("已停用") }}</span>
          <span v-if="g.last_played_at" class="played-chip">{{ formatTimeAgo(g.last_played_at) }}</span>
        </div>

        <div class="card-body">
          <h3 :title="g.name">{{ g.name }}</h3>
          <div v-if="g.developer || g.publisher" class="card-dev" :title="[g.developer, g.publisher].filter(Boolean).join(' / ')">
            {{ [g.developer, g.publisher].filter(Boolean).join(" / ") }}
          </div>
          <div class="meta-row">
            <template v-if="g.rating_count">
              <span class="rating-inline"
                ><el-icon><StarFilled /></el-icon> {{ (g.rating_avg || 0).toFixed(1) }} ({{ g.rating_count }})</span
              >
              <span class="dot">·</span>
            </template>
            <span
              ><el-icon><VideoPlay /></el-icon> {{ formatTimeAgo(g.last_played_at) }}</span
            >
            <template v-if="g.playtime_seconds">
              <span class="dot">·</span>
              <span>{{ t("累计") }} {{ formatDuration(g.playtime_seconds) }}</span>
            </template>
            <span class="dot">·</span>
            <span>{{ t("{n} 个存档", { n: g.save_count }) }}</span>
            <template v-if="g.save_bytes > 0">
              <span class="dot">·</span>
              <span>{{ formatBytes(g.save_bytes) }}</span>
            </template>
          </div>
          <p class="desc">{{ g.description || t("在浏览器中直接运行，存档自动保存到云端数据库。") }}</p>
          <div class="tag-row">
            <span v-if="g.version" class="tag-pill">v{{ g.version }}</span>
            <button
              v-for="tag in gameTagList(g)"
              :key="tag.key"
              type="button"
              class="tag-pill tag-button"
              :class="{ active: selectedTags.includes(normalizeTagKey(tag.key)) }"
              :title="t('按标签筛选')"
              :aria-pressed="selectedTags.includes(normalizeTagKey(tag.key))"
              @click="toggleTag(tag.key)"
            >
              {{ localizedTagName(tag, locale) }}
            </button>
          </div>
          <div class="card-actions">
            <form :action="`/launch/${g.id}`" method="post" target="_blank" class="launch-form" @submit="onLaunch(g)">
              <button type="submit" class="play-btn" :disabled="!g.enabled || launchingId === g.id">
                <svg viewBox="0 0 24 24" width="15" height="15" aria-hidden="true">
                  <path d="M8 5.5v13l11-6.5-11-6.5Z" fill="currentColor" />
                </svg>
                <span>{{ launchingId === g.id ? t("正在启动…") : t("开始游戏") }}</span>
              </button>
            </form>
            <router-link :to="`/games/${g.id}`" class="manage-btn">{{ t("存档管理") }}</router-link>
          </div>
        </div>
      </article>
    </div>
  </div>
</template>

<style scoped>
.continue-panel {
  padding: 14px 16px;
  margin-bottom: 18px;
  border-radius: 16px;
}
.continue-head {
  display: flex;
  align-items: baseline;
  gap: 8px;
  margin-bottom: 10px;
}
.continue-title {
  font-weight: 700;
  font-size: 14px;
}
.continue-sub {
  color: var(--faint);
  font-size: 12px;
}
.continue-row {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
}
.continue-card {
  display: flex;
  align-items: center;
  gap: 10px;
  flex: 1 1 320px;
  max-width: 480px;
  padding: 9px 12px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: var(--surface-1);
  min-width: 0;
}
.continue-thumb {
  position: relative;
  flex: 0 0 auto;
  width: 44px;
  height: 44px;
  border-radius: 10px;
  overflow: hidden;
  display: grid;
  place-items: center;
  background: linear-gradient(135deg, #3f4c9a, #232b57);
  color: #fff;
  font-weight: 800;
  font-size: 20px;
}
.continue-thumb.v0 {
  background: linear-gradient(135deg, #4b3f8f, #22274d);
}
.continue-thumb.v1 {
  background: linear-gradient(135deg, #215c5c, #182b3c);
}
.continue-thumb.v2 {
  background: linear-gradient(135deg, #7a4532, #2e2230);
}
.continue-thumb.v3 {
  background: linear-gradient(135deg, #3c4f86, #1c2546);
}
.continue-thumb.v4 {
  background: linear-gradient(135deg, #6b3466, #251d40);
}
.continue-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}
.continue-info {
  flex: 1;
  min-width: 0;
}
.continue-name {
  font-weight: 600;
  font-size: 13.5px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.continue-meta {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
  color: var(--faint);
  font-size: 11.5px;
  margin-top: 2px;
}
.continue-actions {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 6px;
}
.continue-actions .launch-form {
  flex: none;
  width: 100%;
}
.continue-actions .play-btn {
  flex: none;
  width: 100%;
  height: 36px;
  font-size: 13px;
  white-space: nowrap;
}
.continue-actions .manage-btn {
  display: none;
  width: 100%;
  height: 36px;
  padding: 0 10px;
  font-size: 12.5px;
}
@media (min-width: 640px) {
  .continue-actions {
    width: 112px;
    flex-direction: column;
    align-items: stretch;
  }
  .continue-actions .manage-btn {
    display: inline-flex;
  }
}
.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.toolbar {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  padding: 12px;
  margin-bottom: 22px;
  border-radius: 16px;
}
.toolbar-search {
  flex: 1;
  min-width: 220px;
}
.tag-filter {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  width: 100%;
  padding-top: 10px;
  margin-top: 2px;
  border-top: 1px solid var(--line);
}
.tag-chips {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  flex: 1;
  min-width: 0;
}
.tag-filter.expanded .tag-chips {
  max-height: 132px;
  overflow-y: auto;
  padding-right: 4px;
}
.filter-label {
  color: var(--faint);
  font-size: 12px;
  margin-right: 2px;
}
.filter-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px 9px;
  border-radius: 99px;
  border: 1px solid var(--line);
  background: var(--surface-2);
  color: var(--muted);
  font: 500 12px var(--font);
  cursor: pointer;
  transition: all 0.15s ease;
}
.filter-chip em {
  font-style: normal;
  font-size: 10.5px;
  color: var(--faint);
}
.filter-chip:hover {
  color: var(--text);
  border-color: var(--accent-border);
}
.filter-chip.active {
  color: var(--accent-contrast);
  border-color: var(--accent-border-strong);
  background: var(--accent-soft-strong);
}
.filter-chip.active em {
  color: var(--accent-text);
}
.filter-clear {
  margin-left: 2px;
  border: 0;
  background: transparent;
  color: var(--accent);
  font: 500 12px var(--font);
  cursor: pointer;
  padding: 4px 6px;
}
.filter-clear:hover,
.filter-toggle:hover {
  text-decoration: underline;
}
.filter-toggle {
  margin-left: 2px;
  border: 0;
  background: transparent;
  color: var(--accent);
  font: 500 12px var(--font);
  cursor: pointer;
  padding: 4px 6px;
  white-space: nowrap;
}
.rating-inline {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  color: var(--rating);
  font-weight: 600;
}
.toolbar-search :deep(.el-input__wrapper) {
  background: var(--surface-input);
  box-shadow: 0 0 0 1px var(--line) inset;
  border-radius: 11px;
}
.seg {
  display: flex;
  padding: 3px;
  gap: 2px;
  border-radius: 11px;
  background: var(--surface-input);
  border: 1px solid var(--line);
}
.seg button {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 8px 12px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--muted);
  font: 500 13px var(--font);
  cursor: pointer;
  white-space: nowrap;
  transition: all 0.16s ease;
}
.seg button em {
  font-style: normal;
  font-size: 11px;
  color: var(--faint);
}
.seg button:hover {
  color: var(--text);
}
.seg button.active {
  color: var(--accent-contrast);
  background: var(--accent-soft-strong);
  box-shadow: inset 0 0 0 1px var(--accent-border);
}
.seg button.active em {
  color: var(--accent-text);
}

.error-panel {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 18px 20px;
  margin-bottom: 18px;
  color: var(--danger-text);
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
.refresh-error-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.refresh-error-text small {
  color: var(--muted);
  font-size: 11.5px;
}
.refresh-status {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin-bottom: 10px;
  color: var(--muted);
  font-size: 12px;
}
.library-page.refreshing .continue-panel,
.library-page.refreshing .game-grid {
  opacity: 0.62;
}

.game-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(272px, 1fr));
  gap: 20px;
}

.game-card {
  position: relative;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  border-radius: var(--radius);
  background: var(--card-bg);
  border: 1px solid var(--line);
  box-shadow: var(--card-shadow);
  transition:
    transform 0.22s ease,
    border-color 0.22s ease,
    box-shadow 0.22s ease;
}
.game-card:hover {
  transform: translateY(-4px);
  border-color: var(--accent-border);
  box-shadow: var(--card-shadow-hover);
}
.game-card.disabled {
  opacity: 0.72;
}

.cover {
  position: relative;
  height: 158px;
  overflow: hidden;
  background: linear-gradient(135deg, #3f4c9a, #232b57);
}
.cover.v0 {
  background: linear-gradient(135deg, #4b3f8f, #22274d);
}
.cover.v1 {
  background: linear-gradient(135deg, #215c5c, #182b3c);
}
.cover.v2 {
  background: linear-gradient(135deg, #7a4532, #2e2230);
}
.cover.v3 {
  background: linear-gradient(135deg, #3c4f86, #1c2546);
}
.cover.v4 {
  background: linear-gradient(135deg, #6b3466, #251d40);
}
.cover-img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
  transition: transform 0.4s ease;
}
.game-card:hover .cover-img {
  transform: scale(1.045);
}
.cover-fallback {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 4px;
  background-image:
    radial-gradient(circle at 22% 18%, rgba(255, 255, 255, 0.2), transparent 45%),
    linear-gradient(135deg, rgba(255, 255, 255, 0.06), transparent 60%);
}
.monogram {
  font-size: 56px;
  font-weight: 800;
  color: rgba(255, 255, 255, 0.9);
  text-shadow: 0 8px 26px rgba(0, 0, 0, 0.32);
  line-height: 1;
}
.cover-sub {
  font-size: 10.5px;
  letter-spacing: 2.2px;
  text-transform: uppercase;
  color: rgba(255, 255, 255, 0.6);
  font-weight: 600;
}
.cover-shade {
  position: absolute;
  inset: 0;
  background: linear-gradient(180deg, rgba(6, 8, 16, 0.16) 0%, transparent 35%, rgba(8, 10, 18, 0.62) 100%);
  pointer-events: none;
}
.cover-engine {
  position: absolute;
  top: 11px;
  left: 11px;
  backdrop-filter: blur(8px);
  background-color: rgba(10, 12, 22, 0.55);
}
.fav-btn {
  position: absolute;
  top: 9px;
  right: 9px;
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: 50%;
  border: 1px solid rgba(255, 255, 255, 0.18);
  background: rgba(10, 12, 22, 0.5);
  backdrop-filter: blur(8px);
  color: #e7e9f5;
  cursor: pointer;
  font-size: 16px;
  transition: all 0.16s ease;
}
.fav-btn:hover {
  background: rgba(20, 24, 42, 0.8);
  transform: scale(1.06);
}
.fav-btn.active {
  color: #ffd166;
  border-color: rgba(255, 209, 102, 0.5);
  background: rgba(60, 44, 12, 0.68);
}
.disabled-chip,
.played-chip {
  position: absolute;
  bottom: 10px;
  padding: 3px 8px;
  border-radius: 7px;
  font-size: 11px;
  font-weight: 600;
  backdrop-filter: blur(8px);
}
.played-chip {
  right: 10px;
  color: #e9ecff;
  background: rgba(10, 12, 22, 0.55);
  border: 1px solid rgba(255, 255, 255, 0.1);
}
.disabled-chip {
  left: 10px;
  color: #ffd0d4;
  background: rgba(110, 28, 38, 0.8);
}

.card-body {
  display: flex;
  flex-direction: column;
  flex: 1;
  padding: 15px 16px 16px;
}
.card-body h3 {
  margin: 0;
  font-size: 16px;
  line-height: 1.4;
  font-weight: 700;
  overflow: hidden;
  text-overflow: ellipsis;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  min-height: 22px;
}
.card-dev {
  margin-top: 3px;
  color: var(--muted);
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.meta-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
  margin-top: 7px;
  color: var(--muted);
  font-size: 12px;
}
.meta-row span {
  display: inline-flex;
  align-items: center;
  gap: 3px;
}
.meta-row .dot {
  color: var(--faint);
}
.desc {
  margin: 10px 0 0;
  color: var(--faint);
  font-size: 12.5px;
  line-height: 1.6;
  overflow: hidden;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  min-height: 40px;
}
.tag-row {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 12px;
  min-height: 24px;
}
.tag-row .tag-pill {
  font-size: 11px;
  padding: 2px 8px;
}
.tag-row .tag-button {
  cursor: pointer;
  font-family: var(--font);
  transition: all 0.15s ease;
}
.tag-row .tag-button:hover,
.tag-pill.tag-button:hover {
  color: var(--text);
  border-color: var(--accent-border);
}
.tag-row .tag-button.active,
.tag-pill.tag-button.active {
  color: var(--accent-contrast);
  border-color: var(--accent-border-strong);
  background: var(--accent-soft-strong);
}
.card-actions {
  display: flex;
  align-items: center;
  gap: 9px;
  margin-top: 16px;
}
.launch-form {
  flex: 1;
  display: flex;
}
.play-btn {
  flex: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 7px;
  height: 38px;
  padding: 0 14px;
  border: 0;
  border-radius: 10px;
  background: linear-gradient(135deg, #8b9aff, #6f80f5);
  color: #0d1020;
  font: 700 13.5px var(--font);
  cursor: pointer;
  box-shadow: 0 8px 22px rgba(111, 128, 245, 0.3);
  transition: all 0.18s ease;
}
.play-btn:hover:not(:disabled) {
  filter: brightness(1.08);
  transform: translateY(-1px);
  box-shadow: 0 11px 26px rgba(111, 128, 245, 0.38);
}
.play-btn:disabled {
  opacity: 0.55;
  cursor: not-allowed;
  box-shadow: none;
}
.manage-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 38px;
  padding: 0 13px;
  border-radius: 10px;
  color: var(--muted);
  font-size: 13px;
  font-weight: 600;
  background: var(--surface-2);
  border: 1px solid var(--line);
  transition: all 0.16s ease;
  white-space: nowrap;
}
.manage-btn:hover {
  color: var(--text-strong);
  border-color: var(--accent-border);
  background: var(--accent-tint);
}

/* skeleton */
.game-card.skeleton {
  pointer-events: none;
}
.skeleton .cover {
  height: 158px;
}
.shimmer {
  background: linear-gradient(90deg, var(--skeleton-base) 25%, var(--skeleton-shine) 37%, var(--skeleton-base) 63%);
  background-size: 400% 100%;
  animation: shimmer 1.3s infinite linear;
}
@keyframes shimmer {
  0% {
    background-position: 100% 0;
  }
  100% {
    background-position: 0 0;
  }
}
.line {
  height: 12px;
  border-radius: 6px;
  margin-bottom: 12px;
}
.line.w70 {
  width: 70%;
  height: 16px;
}
.line.w45 {
  width: 45%;
}
.line.w90 {
  width: 90%;
  margin-top: 8px;
}

@media (pointer: coarse) {
  .fav-btn {
    width: 44px;
    height: 44px;
    font-size: 18px;
    top: 6px;
    right: 6px;
  }
  .continue-actions .play-btn,
  .continue-actions .manage-btn {
    height: 44px;
  }
}
@media (max-width: 640px) {
  .toolbar {
    align-items: stretch;
  }
  .toolbar-search {
    flex-basis: 100%;
  }
  .seg {
    flex: 1;
    justify-content: space-between;
  }
  .sort-select {
    width: 128px !important;
  }
  .game-grid {
    grid-template-columns: 1fr;
  }
}
</style>
