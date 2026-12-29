<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import {
  ArrowDown,
  ArrowLeft,
  ArrowRight,
  Key,
  Lock,
  Monitor,
  Search,
  VideoPlay,
  Setting,
  User,
  UserFilled,
  SwitchButton,
  Document,
  TrendCharts,
  Sunny,
  Moon,
  Menu,
  DataAnalysis,
  Bell,
  Close,
  Coin,
  Operation,
  Connection,
} from "@element-plus/icons-vue";
import zhCn from "element-plus/es/locale/lang/zh-cn";
import { auth, api } from "./api";
import type { Announcement } from "./types";
import { t, locale, setLocale, localeLabel, isLocale, SUPPORTED_LOCALES, type Locale } from "./i18n";
import { theme, toggleTheme } from "./theme";
const CommandPalette = defineAsyncComponent(() => import("./components/CommandPalette.vue"));
const AccountPasswordDialog = defineAsyncComponent(() => import("./components/account/AccountPasswordDialog.vue"));
const AccountTotpDialog = defineAsyncComponent(() => import("./components/account/AccountTotpDialog.vue"));
const AccountStorageDialog = defineAsyncComponent(() => import("./components/account/AccountStorageDialog.vue"));
const AccountSessionsDialog = defineAsyncComponent(() => import("./components/account/AccountSessionsDialog.vue"));
const AccountTokensDialog = defineAsyncComponent(() => import("./components/account/AccountTokensDialog.vue"));

const route = useRoute();
const router = useRouter();
const bare = computed(() => !!route.meta.bare);
const selfName = computed(() => auth.user?.display_name || auth.user?.username || "");
const selfInitial = computed(() => (selfName.value || "?").slice(0, 1).toUpperCase());
type ElementLocale = typeof zhCn;
const elLocale = shallowRef<ElementLocale>(zhCn);
const elementLocales: Partial<Record<Locale, ElementLocale>> = { zh: zhCn };
async function loadElementLocale(code: Locale): Promise<ElementLocale> {
  const cached = elementLocales[code];
  if (cached) return cached;
  const mod =
    code === "en"
      ? await import("element-plus/es/locale/lang/en")
      : code === "ja"
        ? await import("element-plus/es/locale/lang/ja")
        : code === "ko"
          ? await import("element-plus/es/locale/lang/ko")
          : await import("element-plus/es/locale/lang/zh-tw");
  const loaded = (mod.default ?? mod) as ElementLocale;
  elementLocales[code] = loaded;
  return loaded;
}
watch(
  locale,
  (code) => {
    if (code === "zh") {
      elLocale.value = zhCn;
      return;
    }
    void loadElementLocale(code)
      .then((loaded) => {
        if (locale.value === code) elLocale.value = loaded;
      })
      .catch(() => {});
  },
  { immediate: true }
);

function onLocaleSelect(ev: Event) {
  const value = (ev.target as HTMLSelectElement).value;
  if (isLocale(value)) void setLocale(value);
}
const commandPaletteOpen = ref(false);
const mobileNavOpen = ref(false);
const mobileNavEl = ref<HTMLElement | null>(null);
const mainEl = ref<HTMLElement | null>(null);
const navEl = ref<HTMLElement | null>(null);
const navCanScrollLeft = ref(false);
const navCanScrollRight = ref(false);
let navResizeObserver: ResizeObserver | null = null;

function updateNavOverflow() {
  const el = navEl.value;
  if (!el) {
    navCanScrollLeft.value = false;
    navCanScrollRight.value = false;
    return;
  }
  const maxScroll = Math.max(0, el.scrollWidth - el.clientWidth);
  navCanScrollLeft.value = el.scrollLeft > 2;
  navCanScrollRight.value = maxScroll > 2 && el.scrollLeft < maxScroll - 2;
}

function scrollNav(direction: -1 | 1) {
  const el = navEl.value;
  if (!el) return;
  const amount = Math.max(160, Math.round(el.clientWidth * 0.6));
  el.scrollBy({ left: direction * amount, behavior: "smooth" });
}

watch(
  navEl,
  (el) => {
    navResizeObserver?.disconnect();
    navResizeObserver = null;
    if (el && typeof ResizeObserver !== "undefined") {
      navResizeObserver = new ResizeObserver(() => updateNavOverflow());
      navResizeObserver.observe(el);
    }
    void nextTick(updateNavOverflow);
  },
  { flush: "post" }
);
watch([() => route.path, () => auth.user?.role, () => locale.value], () => void nextTick(updateNavOverflow));
const pageAnnouncement = ref("");
const pageTitle = computed(() => {
  const title = (route.meta.title as string) || "";
  return title ? t(title) : "";
});
const themeToggleLabel = computed(() => (theme.value === "dark" ? t("切换到浅色模式") : t("切换到深色模式")));
watch(
  pageTitle,
  (title) => {
    document.title = title ? `${title} · RPG Maker Online` : "RPG Maker Online";
    if (!bare.value) pageAnnouncement.value = title;
  },
  { immediate: true }
);

function focusMain() {
  mainEl.value?.focus({ preventScroll: true });
}

// Move keyboard focus to the main landmark and announce the new page title
// after client-side navigation so keyboard and screen-reader users follow it.
watch(
  () => route.path,
  () => {
    mobileNavOpen.value = false;
    if (bare.value) return;
    void nextTick(() => {
      focusMain();
      pageAnnouncement.value = pageTitle.value;
    });
  }
);

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false;
  const el = target as HTMLElement;
  if (el.isContentEditable) return true;
  const tag = el.tagName;
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
  return !!el.closest('[contenteditable="true"], [role="textbox"]');
}

function isElementVisible(el: HTMLElement): boolean {
  for (let node: HTMLElement | null = el; node; node = node.parentElement) {
    if (node.hasAttribute("hidden") || node.getAttribute("aria-hidden") === "true") return false;
    if (node.style.display === "none") return false;
    try {
      const style = window.getComputedStyle?.(node);
      if (style && (style.display === "none" || style.visibility === "hidden")) return false;
    } catch {
      /* ignore */
    }
  }
  return true;
}

function hasOpenOverlay(): boolean {
  let overlays: HTMLElement[];
  try {
    overlays = Array.from(document.querySelectorAll<HTMLElement>('.el-overlay, .el-message-box, [role="dialog"][aria-modal="true"]'));
  } catch {
    return false;
  }
  for (const el of overlays) {
    if (isElementVisible(el)) return true;
  }
  return false;
}

function openMobileNav() {
  mobileNavOpen.value = true;
  void nextTick(() => {
    mobileNavEl.value?.querySelector<HTMLElement>("a,button")?.focus();
  });
}

function onGlobalKeydown(event: KeyboardEvent) {
  if (event.key === "Escape" && mobileNavOpen.value) {
    mobileNavOpen.value = false;
    return;
  }
  if (!(event.ctrlKey || event.metaKey) || event.altKey || event.shiftKey) return;
  if (event.isComposing || event.keyCode === 229) return;
  if (event.key.toLowerCase() !== "k") return;
  if (commandPaletteOpen.value) {
    event.preventDefault();
    commandPaletteOpen.value = false;
    return;
  }
  // Do not hijack Ctrl/Cmd+K from form fields or while another modal is open.
  if (isEditableTarget(event.target) || hasOpenOverlay()) return;
  event.preventDefault();
  commandPaletteOpen.value = true;
}
onMounted(() => {
  window.addEventListener("keydown", onGlobalKeydown);
  window.addEventListener("resize", updateNavOverflow);
  void nextTick(updateNavOverflow);
});
onBeforeUnmount(() => {
  window.removeEventListener("keydown", onGlobalKeydown);
  window.removeEventListener("resize", updateNavOverflow);
  navResizeObserver?.disconnect();
  navResizeObserver = null;
});

const passwordVisible = ref(false);
const totpVisible = ref(false);
const storageVisible = ref(false);
const sessionsVisible = ref(false);
const tokensVisible = ref(false);

async function logout() {
  try {
    await api("/logout", { method: "POST" });
  } catch {
    /* ignore */
  }
  auth.user = null;
  router.replace("/login");
}

function onAccountCommand(command: string) {
  switch (command) {
    case "profile":
      if (auth.user) void router.push(`/users/${auth.user.id}`);
      break;
    case "storage":
      storageVisible.value = true;
      break;
    case "sessions":
      sessionsVisible.value = true;
      break;
    case "tokens":
      tokensVisible.value = true;
      break;
    case "password":
      passwordVisible.value = true;
      break;
    case "totp":
      totpVisible.value = true;
      break;
    case "logout":
      void logout();
      break;
  }
}

const DISMISSED_KEY = "rmo_dismissed_announcements";
const announcements = ref<Announcement[]>([]);
const dismissedAnnouncements = ref<Record<string, number>>({});

function loadDismissedAnnouncements() {
  try {
    const raw = localStorage.getItem(DISMISSED_KEY);
    if (raw) {
      const parsed = JSON.parse(raw);
      dismissedAnnouncements.value = parsed && typeof parsed === "object" ? parsed : {};
    }
  } catch {
    dismissedAnnouncements.value = {};
  }
}

function dismissAnnouncement(a: Announcement) {
  dismissedAnnouncements.value = { ...dismissedAnnouncements.value, [String(a.id)]: a.updated_at };
  try {
    localStorage.setItem(DISMISSED_KEY, JSON.stringify(dismissedAnnouncements.value));
  } catch {
    /* ignore */
  }
}

const visibleAnnouncements = computed(() => announcements.value.filter((a) => dismissedAnnouncements.value[String(a.id)] !== a.updated_at));

async function loadAnnouncements() {
  if (!auth.user) {
    announcements.value = [];
    return;
  }
  try {
    const res = await api<{ announcements: Announcement[] }>("/announcements");
    announcements.value = res.announcements || [];
  } catch {
    /* announcements are an enhancement; ignore fetch failures */
  }
}

watch(
  () => auth.user?.id,
  (id) => {
    if (id) {
      loadDismissedAnnouncements();
      void loadAnnouncements();
    } else {
      announcements.value = [];
    }
  },
  { immediate: true }
);
</script>

<template>
  <el-config-provider :locale="elLocale">
    <div v-if="bare" class="bare-shell">
      <div class="bare-controls">
        <span class="locale-select-wrap">
          <select class="locale-select" :value="locale" :aria-label="t('界面语言')" @change="onLocaleSelect">
            <option v-for="code in SUPPORTED_LOCALES" :key="code" :value="code">{{ localeLabel(code) }}</option>
          </select>
        </span>
        <el-button text circle class="topbar-icon-btn" :title="themeToggleLabel" :aria-label="themeToggleLabel" @click="toggleTheme()">
          <el-icon :size="18"><Sunny v-if="theme === 'dark'" /><Moon v-else /></el-icon>
        </el-button>
      </div>
      <router-view />
    </div>
    <div v-else class="shell">
      <a class="skip-link" href="#rmo-main" @click.prevent="focusMain">{{ t("跳到主要内容") }}</a>
      <header class="topbar">
        <div class="topbar-inner">
          <router-link to="/library" class="brand">
            <span class="brand-mark">
              <svg viewBox="0 0 24 24" width="21" height="21" aria-hidden="true">
                <path
                  d="M7.2 7.5h9.6a4.2 4.2 0 0 1 4.1 3.4l.7 4.1a2.8 2.8 0 0 1-4.9 2.2l-1.1-1.2H8.4l-1.1 1.2a2.8 2.8 0 0 1-4.9-2.2l.7-4.1a4.2 4.2 0 0 1 4.1-3.4Zm.3 3v1.6H5.9v1.7h1.6v1.6h1.7v-1.6h1.6v-1.7H9.2V10.5H7.5Zm8.5.2a1 1 0 1 0 0 2 1 1 0 0 0 0-2Zm-2.2 2.4a1 1 0 1 0 0 2 1 1 0 0 0 0-2Z"
                  fill="currentColor"
                />
              </svg>
            </span>
            <span class="brand-text">
              <strong>RPG Maker Online</strong>
              <small>{{ t("云端游戏管理器") }}</small>
            </span>
          </router-link>

          <button
            type="button"
            class="mobile-nav-toggle"
            :aria-label="t('打开导航菜单')"
            aria-controls="rmo-mobile-nav"
            :aria-expanded="mobileNavOpen"
            @click="openMobileNav"
          >
            <el-icon :size="20"><Menu /></el-icon>
          </button>

          <div class="nav-wrap">
            <button
              v-if="navCanScrollLeft"
              type="button"
              class="nav-scroll-btn nav-scroll-left"
              :title="t('向左滚动导航')"
              :aria-label="t('向左滚动导航')"
              @click="scrollNav(-1)"
            >
              <el-icon><ArrowLeft /></el-icon>
            </button>
            <nav ref="navEl" class="nav" :aria-label="t('主导航')" @scroll.passive="updateNavOverflow">
              <router-link
                to="/library"
                class="nav-link"
                :class="{ 'router-link-active': route.path === '/library' || route.path.startsWith('/games/') }"
              >
                <el-icon><VideoPlay /></el-icon>
                <span>{{ t("游戏库") }}</span>
              </router-link>
              <router-link to="/stats" class="nav-link">
                <el-icon><TrendCharts /></el-icon>
                <span>{{ t("游玩统计") }}</span>
              </router-link>
              <template v-if="auth.user?.role === 'admin'">
                <router-link to="/admin/overview" class="nav-link">
                  <el-icon><DataAnalysis /></el-icon>
                  <span>{{ t("管理概览") }}</span>
                </router-link>
                <router-link to="/admin/tasks" class="nav-link">
                  <el-icon><Operation /></el-icon>
                  <span>{{ t("任务中心") }}</span>
                </router-link>
                <router-link to="/admin/events" class="nav-link">
                  <el-icon><Connection /></el-icon>
                  <span>{{ t("事件流") }}</span>
                </router-link>
                <router-link to="/admin/games" class="nav-link">
                  <el-icon><Setting /></el-icon>
                  <span>{{ t("游戏管理") }}</span>
                </router-link>
                <router-link to="/admin/storage" class="nav-link">
                  <el-icon><Coin /></el-icon>
                  <span>{{ t("存储后端") }}</span>
                </router-link>
                <router-link to="/admin/announcements" class="nav-link">
                  <el-icon><Bell /></el-icon>
                  <span>{{ t("公告管理") }}</span>
                </router-link>
                <router-link to="/admin/users" class="nav-link">
                  <el-icon><User /></el-icon>
                  <span>{{ t("用户管理") }}</span>
                </router-link>
                <router-link to="/admin/groups" class="nav-link">
                  <el-icon><UserFilled /></el-icon>
                  <span>{{ t("用户分组") }}</span>
                </router-link>
                <router-link to="/admin/audit" class="nav-link">
                  <el-icon><Document /></el-icon>
                  <span>{{ t("审计日志") }}</span>
                </router-link>
              </template>
            </nav>
            <button
              v-if="navCanScrollRight"
              type="button"
              class="nav-scroll-btn nav-scroll-right"
              :title="t('向右滚动导航')"
              :aria-label="t('向右滚动导航')"
              @click="scrollNav(1)"
            >
              <el-icon><ArrowRight /></el-icon>
            </button>
          </div>

          <div class="topbar-right">
            <el-button
              text
              circle
              class="topbar-icon-btn"
              :title="t('快速跳转（Ctrl/⌘ + K）')"
              :aria-label="t('快速跳转')"
              aria-haspopup="dialog"
              aria-controls="rmo-command-palette"
              :aria-expanded="commandPaletteOpen"
              @click="commandPaletteOpen = true"
            >
              <el-icon :size="17"><Search /></el-icon>
            </el-button>
            <span class="locale-select-wrap">
              <select class="locale-select" :value="locale" :aria-label="t('界面语言')" @change="onLocaleSelect">
                <option v-for="code in SUPPORTED_LOCALES" :key="code" :value="code">{{ localeLabel(code) }}</option>
              </select>
            </span>
            <el-button text circle class="topbar-icon-btn" :title="themeToggleLabel" :aria-label="themeToggleLabel" @click="toggleTheme()">
              <el-icon :size="18"><Sunny v-if="theme === 'dark'" /><Moon v-else /></el-icon>
            </el-button>

            <el-dropdown trigger="click" popper-class="account-menu-popper" @command="onAccountCommand">
              <button type="button" class="account-trigger" aria-haspopup="menu" :aria-label="t('账号菜单')">
                <span class="avatar">
                  <img
                    v-if="auth.user?.avatar_updated_at"
                    :src="`/api/v1/users/${auth.user.id}/avatar?v=${auth.user.avatar_updated_at}`"
                    alt=""
                  />
                  <template v-else>{{ selfInitial }}</template>
                </span>
                <span class="user-name">{{ selfName }}</span>
                <span v-if="auth.user?.role === 'admin'" class="role-tag">{{ t("管理员") }}</span>
                <el-icon class="account-caret"><ArrowDown /></el-icon>
              </button>
              <template #dropdown>
                <el-dropdown-menu>
                  <div class="account-menu-head">
                    <span class="avatar">
                      <img
                        v-if="auth.user?.avatar_updated_at"
                        :src="`/api/v1/users/${auth.user.id}/avatar?v=${auth.user.avatar_updated_at}`"
                        alt=""
                      />
                      <template v-else>{{ selfInitial }}</template>
                    </span>
                    <div class="account-menu-identity">
                      <strong>{{ selfName }}</strong>
                      <small v-if="auth.user?.display_name">@{{ auth.user?.username }} · </small>
                      <small>{{ auth.user?.role === "admin" ? t("管理员") : t("玩家") }}</small>
                    </div>
                  </div>
                  <el-dropdown-item command="profile">
                    <el-icon><UserFilled /></el-icon>
                    <span>{{ t("我的资料") }}</span>
                  </el-dropdown-item>
                  <el-dropdown-item command="storage">
                    <el-icon><Coin /></el-icon>
                    <span>{{ t("存储占用") }}</span>
                  </el-dropdown-item>
                  <el-dropdown-item command="sessions">
                    <el-icon><Monitor /></el-icon>
                    <span>{{ t("登录设备") }}</span>
                  </el-dropdown-item>
                  <el-dropdown-item command="tokens">
                    <el-icon><Key /></el-icon>
                    <span>{{ t("访问令牌") }}</span>
                  </el-dropdown-item>
                  <el-dropdown-item command="password">
                    <el-icon><Key /></el-icon>
                    <span>{{ t("修改密码") }}</span>
                  </el-dropdown-item>
                  <el-dropdown-item command="totp">
                    <el-icon><Lock /></el-icon>
                    <span>{{ t("两步验证") }}</span>
                    <span v-if="auth.user?.totp_enabled" class="menu-state on">{{ t("已启用") }}</span>
                    <span v-else class="menu-state">{{ t("未启用") }}</span>
                  </el-dropdown-item>
                  <el-dropdown-item command="logout" divided>
                    <el-icon><SwitchButton /></el-icon>
                    <span>{{ t("退出") }}</span>
                  </el-dropdown-item>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
          </div>
        </div>
      </header>

      <div v-if="mobileNavOpen" class="mobile-nav-overlay" @click.self="mobileNavOpen = false">
        <nav id="rmo-mobile-nav" ref="mobileNavEl" class="mobile-nav-panel" :aria-label="t('主导航')">
          <div class="mobile-nav-head">
            <strong>RPG Maker Online</strong>
            <button type="button" class="mobile-nav-close" :aria-label="t('关闭导航菜单')" @click="mobileNavOpen = false">
              <el-icon :size="18"><Close /></el-icon>
            </button>
          </div>
          <div class="mobile-nav-group">
            <span class="mobile-nav-group-title">{{ t("玩家") }}</span>
            <router-link to="/library" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><VideoPlay /></el-icon>
              <span>{{ t("游戏库") }}</span>
            </router-link>
            <router-link to="/stats" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><TrendCharts /></el-icon>
              <span>{{ t("游玩统计") }}</span>
            </router-link>
            <router-link v-if="auth.user" :to="`/users/${auth.user.id}`" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><UserFilled /></el-icon>
              <span>{{ t("我的资料") }}</span>
            </router-link>
          </div>
          <div v-if="auth.user?.role === 'admin'" class="mobile-nav-group">
            <span class="mobile-nav-group-title">{{ t("管理") }}</span>
            <router-link to="/admin/overview" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><DataAnalysis /></el-icon>
              <span>{{ t("管理概览") }}</span>
            </router-link>
            <router-link to="/admin/tasks" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><Operation /></el-icon>
              <span>{{ t("任务中心") }}</span>
            </router-link>
            <router-link to="/admin/events" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><Connection /></el-icon>
              <span>{{ t("事件流") }}</span>
            </router-link>
            <router-link to="/admin/games" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><Setting /></el-icon>
              <span>{{ t("游戏管理") }}</span>
            </router-link>
            <router-link to="/admin/storage" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><Coin /></el-icon>
              <span>{{ t("存储后端") }}</span>
            </router-link>
            <router-link to="/admin/announcements" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><Bell /></el-icon>
              <span>{{ t("公告管理") }}</span>
            </router-link>
            <router-link to="/admin/users" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><User /></el-icon>
              <span>{{ t("用户管理") }}</span>
            </router-link>
            <router-link to="/admin/groups" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><UserFilled /></el-icon>
              <span>{{ t("用户分组") }}</span>
            </router-link>
            <router-link to="/admin/audit" class="mobile-nav-link" @click="mobileNavOpen = false">
              <el-icon><Document /></el-icon>
              <span>{{ t("审计日志") }}</span>
            </router-link>
          </div>
        </nav>
      </div>
      <main id="rmo-main" ref="mainEl" class="main" tabindex="-1">
        <div v-if="visibleAnnouncements.length" class="announcement-stack">
          <div
            v-for="a in visibleAnnouncements"
            :key="a.id"
            class="announcement-banner"
            :class="a.level"
            :role="a.level === 'error' ? 'alert' : 'status'"
          >
            <el-icon class="ann-icon"><Bell /></el-icon>
            <div class="ann-body">
              <strong>{{ a.title }}</strong>
              <p>{{ a.body }}</p>
            </div>
            <button class="ann-close" :title="t('关闭')" :aria-label="t('关闭')" @click="dismissAnnouncement(a)">
              <el-icon><Close /></el-icon>
            </button>
          </div>
        </div>
        <router-view v-slot="{ Component }">
          <transition name="page" mode="out-in">
            <component :is="Component" :key="route.path" />
          </transition>
        </router-view>
      </main>

      <footer class="footer">RPG Maker Online · {{ t("游戏原文件只读，存档保存于服务端数据库") }}</footer>

      <div class="sr-only" aria-live="polite" aria-atomic="true">{{ pageAnnouncement }}</div>

      <AccountPasswordDialog v-if="passwordVisible" v-model="passwordVisible" />
      <AccountTotpDialog v-if="totpVisible" v-model="totpVisible" />
      <AccountStorageDialog v-if="storageVisible" v-model="storageVisible" />
      <AccountSessionsDialog v-if="sessionsVisible" v-model="sessionsVisible" />
      <AccountTokensDialog v-if="tokensVisible" v-model="tokensVisible" />
      <CommandPalette v-model="commandPaletteOpen" />
    </div>
  </el-config-provider>
</template>

<style scoped>
.bare-controls {
  position: fixed;
  top: max(14px, env(safe-area-inset-top));
  right: max(14px, env(safe-area-inset-right));
  z-index: 10;
  display: flex;
  align-items: center;
  gap: 2px;
  padding: 3px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: var(--surface-2);
  backdrop-filter: blur(12px);
}
@media (pointer: coarse) {
  .bare-controls .topbar-icon-btn {
    width: 44px;
    height: 44px;
  }
  .bare-controls .locale-select {
    height: 44px;
  }
}
.bare-controls .locale-select {
  border-color: transparent;
  background: transparent;
}
.bare-controls .locale-select:hover {
  background: var(--surface-hover);
}
.announcement-stack {
  width: 100%;
  max-width: var(--content-max);
  margin: 0 auto;
  padding: 18px 28px 0;
  padding-left: max(28px, env(safe-area-inset-left));
  padding-right: max(28px, env(safe-area-inset-right));
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.announcement-banner {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 11px 13px;
  border-radius: 13px;
  border: 1px solid var(--accent-border);
  background: var(--accent-tint);
  color: var(--text);
}
.announcement-banner.success {
  border-color: var(--success-border);
  background: var(--success-soft);
}
.announcement-banner.warning {
  border-color: var(--warn-border);
  background: var(--warn-soft);
}
.announcement-banner.error {
  border-color: var(--danger-border);
  background: var(--danger-soft);
}
.ann-icon {
  flex: none;
  margin-top: 2px;
  color: var(--accent);
  font-size: 16px;
}
.announcement-banner.success .ann-icon {
  color: var(--success);
}
.announcement-banner.warning .ann-icon {
  color: var(--warn);
}
.announcement-banner.error .ann-icon {
  color: var(--danger);
}
.ann-body {
  flex: 1;
  min-width: 0;
}
.ann-body strong {
  display: block;
  font-size: 13.5px;
  line-height: 1.45;
}
.ann-body p {
  margin: 3px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.ann-close {
  flex: none;
  display: grid;
  place-items: center;
  width: 26px;
  height: 26px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--muted);
  cursor: pointer;
  transition: all 0.15s ease;
}
.ann-close:hover {
  color: var(--text);
  background: var(--surface-hover);
}
@media (pointer: coarse) {
  .ann-close {
    width: 44px;
    height: 44px;
    margin: -9px -9px -9px 0;
  }
}
@media (max-width: 720px) {
  .announcement-stack {
    padding: 14px 14px 0;
  }
}
</style>
