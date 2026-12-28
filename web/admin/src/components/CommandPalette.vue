<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, type Component } from "vue";
import { useRouter } from "vue-router";
import {
  Bell,
  Coin,
  Connection,
  DataAnalysis,
  Document,
  Operation,
  Search,
  Setting,
  TrendCharts,
  User,
  UserFilled,
  VideoPlay,
} from "@element-plus/icons-vue";
import { api, auth } from "../api";
import type { GameListResponse, GameSummary } from "../types";
import { t } from "../i18n";
import { gameLocalizedTags, localizedTagSearchText } from "../tags";

const props = defineProps<{ modelValue: boolean }>();
const emit = defineEmits<{ (e: "update:modelValue", value: boolean): void }>();

const router = useRouter();
const open = computed({
  get: () => props.modelValue,
  set: (value: boolean) => emit("update:modelValue", value),
});

interface PaletteItem {
  id: string;
  label: string;
  hint: string;
  icon: Component;
  to: string;
  keywords?: string;
}

const query = ref("");
const active = ref(0);
const inputEl = ref<HTMLInputElement | null>(null);
const panelEl = ref<HTMLElement | null>(null);
const games = ref<GameSummary[]>([]);
let gamesLoadedAt = 0;
let previousOverflow = "";
let previousFocus: HTMLElement | null = null;

const pageItems = computed<PaletteItem[]>(() => {
  const items: PaletteItem[] = [
    { id: "page-library", label: t("游戏库"), hint: "/library", icon: VideoPlay, to: "/library" },
    { id: "page-stats", label: t("游玩统计"), hint: "/stats", icon: TrendCharts, to: "/stats" },
  ];
  if (auth.user?.role === "admin") {
    items.push(
      { id: "page-admin-overview", label: t("管理概览"), hint: "/admin/overview", icon: DataAnalysis, to: "/admin/overview" },
      { id: "page-admin-tasks", label: t("任务中心"), hint: "/admin/tasks", icon: Operation, to: "/admin/tasks" },
      { id: "page-admin-events", label: t("事件流"), hint: "/admin/events", icon: Connection, to: "/admin/events" },
      { id: "page-admin-games", label: t("游戏管理"), hint: "/admin/games", icon: Setting, to: "/admin/games" },
      { id: "page-admin-storage", label: t("存储后端"), hint: "/admin/storage", icon: Coin, to: "/admin/storage" },
      { id: "page-admin-announcements", label: t("公告管理"), hint: "/admin/announcements", icon: Bell, to: "/admin/announcements" },
      { id: "page-admin-users", label: t("用户管理"), hint: "/admin/users", icon: User, to: "/admin/users" },
      { id: "page-admin-groups", label: t("用户分组"), hint: "/admin/groups", icon: UserFilled, to: "/admin/groups" },
      { id: "page-admin-audit", label: t("审计日志"), hint: "/admin/audit", icon: Document, to: "/admin/audit" }
    );
  }
  return items;
});

const gameItems = computed<PaletteItem[]>(() =>
  games.value.map((g) => ({
    id: `game-${g.id}`,
    label: g.name,
    hint: `${g.engine.toUpperCase()} · ${t("游戏详情")}`,
    icon: VideoPlay,
    to: `/games/${g.id}`,
    keywords: [
      g.title,
      g.tags,
      localizedTagSearchText(gameLocalizedTags(g)),
      g.description,
      g.developer,
      g.publisher,
      g.release_date,
      g.engine,
      g.version,
    ]
      .join(" ")
      .toLowerCase(),
  }))
);

function matches(item: PaletteItem, q: string): boolean {
  if (!q) return true;
  return `${item.label} ${item.hint} ${item.keywords || ""}`.toLowerCase().includes(q);
}

const filteredPages = computed(() => pageItems.value.filter((item) => matches(item, query.value.trim().toLowerCase())));
const filteredGames = computed(() => {
  const q = query.value.trim().toLowerCase();
  return gameItems.value.filter((item) => matches(item, q)).slice(0, q ? 8 : 6);
});
const flat = computed(() => [...filteredPages.value, ...filteredGames.value]);

watch(query, () => {
  active.value = 0;
});
watch(
  () => flat.value.length,
  (length) => {
    if (active.value >= length) active.value = Math.max(0, length - 1);
  }
);

async function loadGames(force = false) {
  if (!force && games.value.length && Date.now() - gamesLoadedAt < 30_000) return;
  try {
    const res = await api<GameListResponse>("/games");
    games.value = res.games;
    gamesLoadedAt = Date.now();
  } catch {
    /* pages remain usable even when games cannot be loaded */
  }
}

function setBodyLocked(locked: boolean) {
  if (typeof document === "undefined") return;
  if (locked) {
    previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
  } else {
    document.body.style.overflow = previousOverflow;
  }
}

watch(open, (isOpen) => {
  if (isOpen) {
    previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    query.value = "";
    active.value = 0;
    setBodyLocked(true);
    void loadGames();
    void nextTick(() => inputEl.value?.focus());
  } else {
    setBodyLocked(false);
    previousFocus?.focus?.();
    previousFocus = null;
  }
});

function close() {
  open.value = false;
}

function go(item: PaletteItem | undefined) {
  if (!item) return;
  close();
  void router.push(item.to);
}

function move(delta: number) {
  const len = flat.value.length;
  if (!len) return;
  active.value = (active.value + delta + len) % len;
}

function onWindowKeydown(event: KeyboardEvent) {
  if (open.value && event.key === "Escape") {
    event.preventDefault();
    close();
  }
}

onMounted(() => window.addEventListener("keydown", onWindowKeydown));
onBeforeUnmount(() => {
  window.removeEventListener("keydown", onWindowKeydown);
  if (open.value) setBodyLocked(false);
});

function onPanelKeydown(event: KeyboardEvent) {
  if (event.key !== "Tab") return;
  const panel = panelEl.value;
  if (!panel) return;
  const focusable = Array.from(
    panel.querySelectorAll<HTMLElement>('input:not([disabled]), button:not([disabled]), a[href], [tabindex]:not([tabindex="-1"])')
  ).filter((el) => !el.hasAttribute("hidden") && el.getAttribute("aria-hidden") !== "true");
  if (!focusable.length) {
    event.preventDefault();
    inputEl.value?.focus();
    return;
  }
  const first = focusable[0];
  const last = focusable[focusable.length - 1];
  const activeEl = document.activeElement as HTMLElement | null;
  if (!activeEl || !panel.contains(activeEl)) {
    event.preventDefault();
    (event.shiftKey ? last : first).focus();
    return;
  }
  if (event.shiftKey && activeEl === first) {
    event.preventDefault();
    last.focus();
  } else if (!event.shiftKey && activeEl === last) {
    event.preventDefault();
    first.focus();
  }
}

function onInputKeydown(event: KeyboardEvent) {
  if (event.key === "ArrowDown") {
    event.preventDefault();
    move(1);
  } else if (event.key === "ArrowUp") {
    event.preventDefault();
    move(-1);
  } else if (event.key === "Enter") {
    event.preventDefault();
    go(flat.value[active.value]);
  }
}
</script>

<template>
  <Teleport to="body">
    <Transition name="palette">
      <div v-if="open" class="palette-backdrop" role="presentation" @mousedown.self="close">
        <section
          id="rmo-command-palette"
          ref="panelEl"
          class="palette-panel"
          role="dialog"
          aria-modal="true"
          :aria-label="t('快速跳转')"
          @keydown="onPanelKeydown"
        >
          <div class="palette-search">
            <el-icon :size="18"><Search /></el-icon>
            <input
              ref="inputEl"
              v-model="query"
              type="text"
              role="combobox"
              :aria-expanded="flat.length > 0"
              aria-controls="rmo-palette-results"
              aria-autocomplete="list"
              :aria-activedescendant="flat[active] ? `rmo-palette-${flat[active].id}` : undefined"
              autocomplete="off"
              spellcheck="false"
              :placeholder="t('搜索游戏或页面…')"
              :aria-label="t('搜索游戏或页面…')"
              @keydown="onInputKeydown"
            />
            <kbd>Esc</kbd>
          </div>

          <div id="rmo-palette-results" class="palette-results" role="listbox" :aria-label="t('跳转结果')">
            <div v-if="!flat.length" class="palette-empty">
              <el-icon :size="26"><Search /></el-icon>
              <span>{{ t("没有匹配结果") }}</span>
            </div>
            <template v-else>
              <template v-if="filteredPages.length">
                <div class="palette-group">{{ t("页面") }}</div>
                <button
                  v-for="(item, index) in filteredPages"
                  :id="`rmo-palette-${item.id}`"
                  :key="item.id"
                  type="button"
                  role="option"
                  :aria-selected="active === index"
                  class="palette-item"
                  :class="{ active: active === index }"
                  @mouseenter="active = index"
                  @click="go(item)"
                >
                  <span class="palette-item-icon"
                    ><el-icon><component :is="item.icon" /></el-icon
                  ></span>
                  <span class="palette-item-main">
                    <span class="palette-item-label">{{ item.label }}</span>
                    <span class="palette-item-hint">{{ item.hint }}</span>
                  </span>
                </button>
              </template>
              <template v-if="filteredGames.length">
                <div class="palette-group">{{ t("游戏") }}</div>
                <button
                  v-for="(item, index) in filteredGames"
                  :id="`rmo-palette-${item.id}`"
                  :key="item.id"
                  type="button"
                  role="option"
                  :aria-selected="active === filteredPages.length + index"
                  class="palette-item"
                  :class="{ active: active === filteredPages.length + index }"
                  @mouseenter="active = filteredPages.length + index"
                  @click="go(item)"
                >
                  <span class="palette-item-icon game"
                    ><el-icon><component :is="item.icon" /></el-icon
                  ></span>
                  <span class="palette-item-main">
                    <span class="palette-item-label">{{ item.label }}</span>
                    <span class="palette-item-hint">{{ item.hint }}</span>
                  </span>
                </button>
              </template>
            </template>
          </div>

          <footer class="palette-footer">
            <span><kbd>↑</kbd><kbd>↓</kbd> {{ t("选择") }}</span>
            <span><kbd>Enter</kbd> {{ t("打开") }}</span>
            <span><kbd>Esc</kbd> {{ t("关闭") }}</span>
          </footer>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.palette-backdrop {
  position: fixed;
  inset: 0;
  z-index: 2147483000;
  display: flex;
  align-items: flex-start;
  justify-content: center;
  padding: clamp(56px, 12vh, 120px) 16px 24px;
  background: rgba(5, 7, 14, 0.56);
  backdrop-filter: blur(7px);
}
.palette-panel {
  width: min(620px, 100%);
  overflow: hidden;
  border-radius: 18px;
  border: 1px solid var(--line-strong);
  background: var(--panel-solid);
  box-shadow: 0 34px 100px rgba(0, 0, 0, 0.55);
}
.palette-search {
  display: flex;
  align-items: center;
  gap: 11px;
  padding: 14px 16px;
  border-bottom: 1px solid var(--line);
  color: var(--muted);
}
.palette-search input {
  flex: 1;
  min-width: 0;
  border: 0;
  outline: 0;
  background: transparent;
  color: var(--text);
  font: 500 15px var(--font);
}
.palette-search input::placeholder {
  color: var(--faint);
}
kbd {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 22px;
  height: 22px;
  padding: 0 6px;
  border-radius: 6px;
  border: 1px solid var(--line);
  background: var(--surface-2);
  color: var(--faint);
  font:
    600 11px ui-monospace,
    SFMono-Regular,
    Menlo,
    Consolas,
    monospace;
}
.palette-results {
  max-height: min(56vh, 460px);
  overflow-y: auto;
  padding: 6px 8px 8px;
}
.palette-group {
  padding: 9px 8px 5px;
  color: var(--faint);
  font-size: 11px;
  font-weight: 700;
  letter-spacing: 0.1em;
  text-transform: uppercase;
}
.palette-item {
  display: flex;
  align-items: center;
  gap: 11px;
  width: 100%;
  padding: 8px 10px;
  border: 0;
  border-radius: 10px;
  background: transparent;
  color: var(--text);
  text-align: left;
  font: inherit;
  cursor: pointer;
}
.palette-item.active {
  background: var(--accent-soft);
}
.palette-item-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: 9px;
  color: var(--tag-text);
  background: var(--accent-soft);
}
.palette-item-icon.game {
  color: var(--success-text);
  background: var(--success-soft);
}
.palette-item-main {
  display: flex;
  flex-direction: column;
  min-width: 0;
  line-height: 1.35;
}
.palette-item-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 13.5px;
  font-weight: 600;
}
.palette-item-hint {
  margin-top: 1px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--faint);
  font-size: 11.5px;
}
.palette-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 38px 16px;
  color: var(--muted);
  font-size: 13px;
}
.palette-footer {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 14px;
  padding: 9px 14px;
  border-top: 1px solid var(--line);
  color: var(--faint);
  font-size: 11.5px;
}
.palette-footer span {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.palette-enter-active,
.palette-leave-active {
  transition: opacity 0.16s ease;
}
.palette-enter-active .palette-panel,
.palette-leave-active .palette-panel {
  transition:
    transform 0.16s ease,
    opacity 0.16s ease;
}
.palette-enter-from,
.palette-leave-to {
  opacity: 0;
}
.palette-enter-from .palette-panel,
.palette-leave-to .palette-panel {
  opacity: 0;
  transform: translateY(-8px) scale(0.985);
}
html[data-theme="light"] .palette-backdrop {
  background: rgba(20, 28, 55, 0.32);
}
html[data-theme="light"] .palette-panel {
  box-shadow: 0 30px 80px rgba(30, 45, 90, 0.22);
}
html[data-theme="light"] kbd {
  background: rgba(25, 35, 70, 0.04);
}
html[data-theme="light"] .palette-item.active {
  background: rgba(82, 102, 232, 0.1);
}
</style>
