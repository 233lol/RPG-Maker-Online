<script setup lang="ts">
import { computed, ref, watch } from "vue";
import {
  ArrowDown,
  ArrowUp,
  Check,
  Clock,
  Download,
  Edit,
  Files,
  Folder,
  Plus,
  Star,
  StarFilled,
  VideoPlay,
} from "@element-plus/icons-vue";
import type { GameCollectionBrief, GameDetail } from "../../types";
import { locale, t } from "../../i18n";
import { formatBytes, formatDateTime, formatDuration } from "../../format";
import { gameLocalizedTags, localizedTagName } from "../../tags";
import { GAME_STATUS_OPTIONS, gameStatusLabel } from "../../game_status";

const props = defineProps<{
  id: number;
  detail: GameDetail;
  iconFailed: boolean;
  coverStamp: number;
  favoriteBusy?: boolean;
  statusBusy?: boolean;
  collections?: GameCollectionBrief[];
  collectionBusy?: boolean;
}>();

const emit = defineEmits<{
  (e: "icon-error"): void;
  (e: "toggle-favorite"): void;
  (e: "set-status", status: string): void;
  (e: "edit"): void;
  (e: "tag-click", key: string): void;
  (e: "toggle-collection", collectionId: number): void;
  (e: "new-collection"): void;
}>();

const heroTags = computed(() => {
  const tags = props.detail.localized_tags || props.detail.game.localized_tags || [];
  if (tags.length) return tags.slice(0, 6);
  return gameLocalizedTags(props.detail.game).slice(0, 6);
});

const activeSaves = computed(() => (props.detail.saves || []).filter((s) => !s.deleted));
const activeSaveCount = computed(() => props.detail.saves_active_count ?? activeSaves.value.length);
const totalBytes = computed(() => props.detail.saves_active_bytes ?? activeSaves.value.reduce((sum, s) => sum + s.size, 0));

function onStatusChange(status: string) {
  emit("set-status", status);
}

function onCollectionCommand(command: string, event?: Event) {
  (event?.currentTarget as HTMLElement | null)?.closest("details")?.removeAttribute("open");
  if (command === "new") {
    emit("new-collection");
    return;
  }
  if (command.startsWith("toggle:")) {
    const id = Number(command.slice("toggle:".length));
    if (Number.isFinite(id)) emit("toggle-collection", id);
  }
}

const descExpanded = ref(false);
const descriptionText = computed(() => props.detail.game.description || "");
const descLong = computed(() => {
  const text = descriptionText.value;
  return text.length > 240 || text.split("\n").length > 5;
});
watch(
  () => props.id,
  () => {
    descExpanded.value = false;
  }
);
</script>

<template>
  <section class="hero panel">
    <div class="hero-cover" :class="`v${detail.game.id % 5}`">
      <img
        v-if="detail.has_icon && !iconFailed"
        :src="`/api/v1/games/${id}/icon?v=${coverStamp}`"
        :alt="detail.game.name"
        @error="emit('icon-error')"
      />
      <span v-else class="hero-mono">{{ detail.game.name.slice(0, 1).toUpperCase() }}</span>
    </div>
    <div class="hero-main">
      <div class="hero-badges">
        <span class="engine-badge" :class="detail.game.engine">{{ detail.game.engine.toUpperCase() }}</span>
        <span v-if="detail.is_admin" class="tag-pill">{{
          detail.game.storage_kind === "s3"
            ? t("对象存储")
            : detail.game.storage_kind === "remote"
              ? t("远程存储节点")
              : detail.game.storage_kind === "smb"
                ? t("SMB 网络共享")
                : detail.game.storage_kind === "pack"
                  ? t("压缩包")
                  : detail.game.storage_kind === "tar"
                    ? t("TAR 压缩包")
                    : detail.game.storage_kind === "zip"
                      ? t("ZIP 压缩包")
                      : detail.game.storage_kind === "7z"
                        ? t("7Z 压缩包")
                        : t("本地目录")
        }}</span>
        <span v-if="detail.game.version" class="tag-pill">v{{ detail.game.version }}</span>
        <span v-if="!detail.game.enabled" class="state-badge off">{{ t("已停用") }}</span>
        <span v-else-if="detail.root_exists === false" class="state-badge off">{{
          detail.game.storage_kind === "s3"
            ? t("对象存储资源不可用")
            : detail.game.storage_kind === "remote"
              ? t("存储节点无法访问")
              : detail.game.storage_kind === "smb"
                ? t("存储资源不可用")
                : detail.game.storage_kind === "pack" ||
                    detail.game.storage_kind === "tar" ||
                    detail.game.storage_kind === "zip" ||
                    detail.game.storage_kind === "7z"
                  ? t("压缩包资源不可用")
                  : t("原目录丢失")
        }}</span>
        <span v-else class="state-badge on">{{ t("可运行") }}</span>
        <span v-if="detail.favorite" class="state-badge fav">{{ t("已收藏") }}</span>
        <span v-if="detail.status === 'completed'" class="state-badge completed">{{ t("已通关") }}</span>
        <span v-else-if="detail.status === 'playing'" class="state-badge playing">{{ t("在玩") }}</span>
        <span v-else-if="detail.status === 'want'" class="state-badge wanting">{{ t("想玩") }}</span>
        <span v-else-if="detail.status === 'dropped'" class="state-badge dropped">{{ t("搁置") }}</span>
        <span v-if="detail.rating_count" class="state-badge rating"
          >{{ (detail.rating_avg || 0).toFixed(1) }} ★ ({{ detail.rating_count }})</span
        >
      </div>
      <h1>{{ detail.game.name }}</h1>
      <p class="hero-desc" :class="{ collapsed: descLong && !descExpanded }">
        {{ descriptionText || t("这个游戏还没有简介。管理员可以在游戏详情中补充介绍和标签。") }}
      </p>
      <button v-if="descLong" type="button" class="desc-toggle" :aria-expanded="descExpanded" @click="descExpanded = !descExpanded">
        <span>{{ descExpanded ? t("收起") : t("展开全部") }}</span>
        <el-icon><ArrowUp v-if="descExpanded" /><ArrowDown v-else /></el-icon>
      </button>
      <div v-if="detail.game.developer || detail.game.publisher || detail.game.release_date || detail.game.source_url" class="hero-meta">
        <span v-if="detail.game.developer"
          ><em>{{ t("制作厂商") }}</em
          >{{ detail.game.developer }}</span
        >
        <span v-if="detail.game.publisher"
          ><em>{{ t("发行商") }}</em
          >{{ detail.game.publisher }}</span
        >
        <span v-if="detail.game.release_date"
          ><em>{{ t("发行日期") }}</em
          >{{ detail.game.release_date }}</span
        >
        <a v-if="detail.game.source_url" :href="detail.game.source_url" target="_blank" rel="noopener noreferrer">{{ t("来源页面") }}</a>
      </div>
      <div v-if="heroTags.length" class="tag-row">
        <button
          v-for="tag in heroTags"
          :key="tag.key"
          type="button"
          class="tag-pill tag-button"
          :title="t('按标签筛选')"
          @click="emit('tag-click', tag.key)"
        >
          {{ localizedTagName(tag, locale) }}
        </button>
      </div>
      <div class="hero-actions">
        <form :action="`/launch/${id}`" method="post" target="_blank">
          <button type="submit" class="play-btn" :disabled="!detail.game.enabled">
            <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true">
              <path d="M8 5.5v13l11-6.5-11-6.5Z" fill="currentColor" />
            </svg>
            <span>{{ t("开始游戏") }}</span>
          </button>
        </form>
        <el-button size="large" :loading="favoriteBusy" :disabled="favoriteBusy" @click="emit('toggle-favorite')">
          <el-icon v-if="!favoriteBusy"><StarFilled v-if="detail.favorite" /><Star v-else /></el-icon>
          <span>{{ detail.favorite ? t("取消收藏") : t("收藏") }}</span>
        </el-button>
        <el-select
          :model-value="detail.status || ''"
          class="hero-status-select"
          :aria-label="t('通关状态')"
          :loading="statusBusy"
          :disabled="statusBusy"
          @update:model-value="onStatusChange"
        >
          <el-option v-for="status in GAME_STATUS_OPTIONS" :key="status || 'none'" :value="status" :label="gameStatusLabel(status)" />
        </el-select>
        <details class="collection-menu">
          <summary class="collection-menu-trigger">
            <el-icon><Folder /></el-icon>
            <span>{{ t("加入清单") }}</span>
          </summary>
          <div class="collection-menu-list" role="menu">
            <button
              v-for="c in collections || []"
              :key="c.id"
              type="button"
              class="collection-menu-item"
              role="menuitem"
              :disabled="collectionBusy"
              @click="onCollectionCommand(`toggle:${c.id}`, $event)"
            >
              <el-icon><Check v-if="c.has_game" /></el-icon>
              <span>{{ c.name }}</span>
            </button>
            <div v-if="!(collections || []).length" class="collection-menu-empty">{{ t("还没有游戏清单") }}</div>
            <button
              type="button"
              class="collection-menu-item new"
              role="menuitem"
              :disabled="collectionBusy"
              @click="onCollectionCommand('new', $event)"
            >
              <el-icon><Plus /></el-icon>
              <span>{{ t("新建清单并加入") }}</span>
            </button>
          </div>
        </details>
        <el-button v-if="detail.is_admin" size="large" @click="emit('edit')">
          <el-icon><Edit /></el-icon>
          <span>{{ t("编辑信息") }}</span>
        </el-button>
      </div>
    </div>
  </section>

  <section class="stat-grid">
    <div class="stat-card panel">
      <span class="stat-icon"
        ><el-icon><Files /></el-icon
      ></span>
      <div>
        <div class="stat-value">{{ activeSaveCount }}</div>
        <div class="stat-label">{{ t("云端存档文件") }}</div>
      </div>
    </div>
    <div class="stat-card panel">
      <span class="stat-icon green"
        ><el-icon><Download /></el-icon
      ></span>
      <div>
        <div class="stat-value">{{ formatBytes(totalBytes) }}</div>
        <div class="stat-label">{{ t("云端占用空间") }}</div>
      </div>
    </div>
    <div class="stat-card panel">
      <span class="stat-icon green"
        ><el-icon><Clock /></el-icon
      ></span>
      <div>
        <div class="stat-value small">{{ formatDuration(detail.playtime_seconds || 0) }}</div>
        <div class="stat-label">{{ t("累计游玩") }}</div>
      </div>
    </div>
    <div class="stat-card panel">
      <span class="stat-icon amber"
        ><el-icon><VideoPlay /></el-icon
      ></span>
      <div>
        <div class="stat-value">{{ detail.play_count }}</div>
        <div class="stat-label">{{ t("启动次数") }}</div>
      </div>
    </div>
    <div class="stat-card panel">
      <span class="stat-icon purple"
        ><el-icon><Clock /></el-icon
      ></span>
      <div>
        <div class="stat-value small">{{ formatDateTime(detail.last_played_at) }}</div>
        <div class="stat-label">{{ t("最近游玩") }}</div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.hero {
  display: flex;
  gap: 26px;
  padding: 26px;
  margin-bottom: 18px;
}
.hero-cover {
  flex: none;
  width: 156px;
  height: 156px;
  border-radius: 18px;
  overflow: hidden;
  display: grid;
  place-items: center;
  background: var(--cover-v0);
  box-shadow:
    0 16px 36px rgba(0, 0, 0, 0.36),
    inset 0 0 0 1px rgba(255, 255, 255, 0.12);
}
.hero-cover.v0 {
  background: var(--cover-v0);
}
.hero-cover.v1 {
  background: var(--cover-v1);
}
.hero-cover.v2 {
  background: var(--cover-v2);
}
.hero-cover.v3 {
  background: var(--cover-v3);
}
.hero-cover.v4 {
  background: var(--cover-v4);
}
.hero-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}
.hero-mono {
  font-size: 68px;
  font-weight: 800;
  color: rgba(255, 255, 255, 0.92);
  text-shadow: 0 10px 28px rgba(0, 0, 0, 0.3);
}
.hero-main {
  flex: 1;
  min-width: 0;
}
.hero-badges {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 7px;
  margin-bottom: 9px;
}
.state-badge {
  display: inline-flex;
  align-items: center;
  padding: 3px 9px;
  border-radius: 99px;
  font-size: 11.5px;
  font-weight: 600;
}
.state-badge.on {
  color: var(--success-text);
  background: var(--success-soft);
  border: 1px solid var(--success-border);
}
.state-badge.off {
  color: var(--danger-text);
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
}
.state-badge.fav {
  color: var(--rating);
  background: var(--warn-soft);
  border: 1px solid var(--warn-border);
}
.state-badge.completed {
  color: var(--success-text);
  background: var(--success-soft);
  border: 1px solid var(--success-border);
}
.state-badge.playing {
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
}
.state-badge.wanting {
  color: var(--muted);
  background: var(--surface-sunken);
  border: 1px solid var(--line);
}
.state-badge.dropped {
  color: var(--warn-text, #b88230);
  background: var(--warn-soft);
  border: 1px solid var(--warn-border);
}
.state-badge.rating {
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
}
.hero h1 {
  margin: 0;
  font-size: 26px;
  line-height: 1.3;
  letter-spacing: 0.3px;
  word-break: break-word;
}
.hero-desc {
  margin: 10px 0 0;
  color: var(--muted);
  line-height: 1.75;
  max-width: 780px;
  white-space: pre-line;
  word-break: break-word;
}
.hero-desc.collapsed {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 4;
  overflow: hidden;
}
.desc-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-top: 4px;
  padding: 2px 0;
  border: 0;
  background: transparent;
  color: var(--accent-2);
  font: 500 12.5px var(--font);
  cursor: pointer;
}
.desc-toggle:hover {
  text-decoration: underline;
}
.hero-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 16px;
  margin-top: 10px;
  color: var(--muted);
  font-size: 13px;
  line-height: 1.6;
}
.hero-meta span,
.hero-meta a {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  min-width: 0;
  word-break: break-word;
}
.hero-meta em {
  color: var(--faint);
  font-style: normal;
  font-size: 11.5px;
}
.hero-meta a {
  color: var(--accent-2);
  text-decoration: none;
}
.hero-meta a:hover {
  text-decoration: underline;
}
.tag-row {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 12px;
}
.tag-row .tag-button {
  cursor: pointer;
  font-family: var(--font);
  transition: all 0.15s ease;
}
.tag-row .tag-button:hover {
  color: var(--text);
  border-color: var(--accent-border);
}
.hero-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 20px;
}
.hero-actions form {
  display: flex;
}
.hero-status-select {
  width: 148px;
}
.hero-status-select :deep(.el-select__wrapper) {
  min-height: 40px;
  border-radius: 10px;
}
.play-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  height: 40px;
  padding: 0 22px;
  border: 0;
  border-radius: 10px;
  background: var(--play-btn-bg);
  color: var(--play-btn-color);
  font: 700 14px var(--font);
  cursor: pointer;
  box-shadow: var(--play-btn-shadow);
  transition: all 0.18s ease;
}
.play-btn:hover:not(:disabled) {
  filter: brightness(1.08);
  transform: translateY(-1px);
}
.play-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
  box-shadow: none;
}
.stat-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 14px;
  margin-bottom: 18px;
}
.stat-card {
  display: flex;
  align-items: center;
  gap: 13px;
  padding: 16px 17px;
  border-radius: 15px;
}
.stat-icon {
  display: grid;
  place-items: center;
  width: 40px;
  height: 40px;
  flex: none;
  border-radius: 12px;
  font-size: 18px;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
}
.stat-icon.green {
  color: var(--success-text);
  background: var(--success-soft);
  border-color: var(--success-border);
}
.stat-icon.amber {
  color: var(--rating);
  background: var(--warn-soft);
  border-color: var(--warn-border);
}
.stat-icon.purple {
  color: var(--purple);
  background: var(--purple-soft);
  border-color: var(--purple-border);
}
.stat-value {
  font-size: 21px;
  font-weight: 800;
  line-height: 1.25;
  letter-spacing: 0.2px;
  white-space: nowrap;
}
.stat-value.small {
  font-size: 13.5px;
  font-weight: 700;
  line-height: 1.4;
}
.stat-label {
  margin-top: 3px;
  color: var(--faint);
  font-size: 12px;
}
@media (max-width: 1100px) {
  .stat-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
@media (max-width: 700px) {
  .hero {
    flex-direction: column;
    gap: 16px;
    padding: 20px;
  }
  .hero-cover {
    width: 112px;
    height: 112px;
    border-radius: 16px;
  }
  .hero-mono {
    font-size: 50px;
  }
  .stat-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .stat-card:last-child {
    grid-column: 1 / -1;
  }
}
@media (max-width: 480px) {
  .stat-grid {
    grid-template-columns: minmax(0, 1fr);
  }
  .stat-card:last-child {
    grid-column: auto;
  }
}

.collection-menu {
  position: relative;
  display: inline-block;
}
.collection-menu-trigger {
  list-style: none;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 40px;
  padding: 0 16px;
  border-radius: 6px;
  border: 1px solid var(--el-border-color);
  background: var(--el-bg-color);
  color: var(--el-text-color-regular);
  cursor: pointer;
  font-size: 14px;
  user-select: none;
}
.collection-menu-trigger::-webkit-details-marker {
  display: none;
}
.collection-menu-trigger:hover {
  border-color: var(--el-color-primary);
  color: var(--el-color-primary);
}
.collection-menu-list {
  position: absolute;
  z-index: 20;
  top: calc(100% + 6px);
  left: 0;
  min-width: 200px;
  max-height: 280px;
  overflow: auto;
  padding: 6px;
  border-radius: 10px;
  border: 1px solid var(--line);
  background: var(--surface-2, var(--surface-1));
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.22);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.collection-menu-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 8px 10px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: 13px;
  text-align: left;
  cursor: pointer;
}
.collection-menu-item:hover {
  background: var(--surface-1);
}
.collection-menu-item.new {
  border-top: 1px solid var(--line);
  border-radius: 0 0 6px 6px;
  margin-top: 4px;
  padding-top: 10px;
}
.collection-menu-empty {
  padding: 6px 10px;
  color: var(--muted);
  font-size: 12px;
}
</style>
