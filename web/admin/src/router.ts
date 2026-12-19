import { createRouter, createWebHistory } from "vue-router";
import { auth, refreshStatus } from "./api";
import { locale, t } from "./i18n";
import SetupView from "./views/SetupView.vue";
import LoginView from "./views/LoginView.vue";
import LibraryView from "./views/LibraryView.vue";
import GameDetailView from "./views/GameDetailView.vue";
import AdminGamesView from "./views/AdminGamesView.vue";
import AdminUsersView from "./views/AdminUsersView.vue";
import AdminAuditView from "./views/AdminAuditView.vue";
import StatsView from "./views/StatsView.vue";
import AdminUserSavesView from "./views/AdminUserSavesView.vue";
import AdminOverviewView from "./views/AdminOverviewView.vue";
import AdminAnnouncementsView from "./views/AdminAnnouncementsView.vue";

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: "/setup", name: "setup", component: SetupView, meta: { bare: true, title: "初始化" } },
    { path: "/login", name: "login", component: LoginView, meta: { bare: true, title: "登录" } },
    { path: "/", redirect: "/library" },
    { path: "/library", name: "library", component: LibraryView, meta: { auth: true, title: "游戏库" } },
    { path: "/stats", name: "stats", component: StatsView, meta: { auth: true, title: "游玩统计" } },
    { path: "/games/:id(\\d+)", name: "game", component: GameDetailView, meta: { auth: true, title: "游戏详情" } },
    { path: "/admin/overview", name: "admin-overview", component: AdminOverviewView, meta: { auth: true, admin: true, title: "管理概览" } },
    { path: "/admin/games", name: "admin-games", component: AdminGamesView, meta: { auth: true, admin: true, title: "游戏管理" } },
    { path: "/admin/announcements", name: "admin-announcements", component: AdminAnnouncementsView, meta: { auth: true, admin: true, title: "公告管理" } },
    { path: "/admin/users", name: "admin-users", component: AdminUsersView, meta: { auth: true, admin: true, title: "用户管理" } },
    { path: "/admin/users/:id(\\d+)/saves", name: "admin-user-saves", component: AdminUserSavesView, meta: { auth: true, admin: true, title: "用户存档" } },
    { path: "/admin/audit", name: "admin-audit", component: AdminAuditView, meta: { auth: true, admin: true, title: "审计日志" } },
    { path: "/:pathMatch(.*)*", redirect: "/library" },
  ],
});

router.beforeEach(async (to) => {
  try {
    await refreshStatus(auth.ready);
  } catch {
    if (to.name !== "login" && to.name !== "setup") return { name: "login" };
    return true;
  }
  if (auth.needsSetup && to.name !== "setup") return { name: "setup" };
  if (!auth.needsSetup && to.name === "setup") return { name: "library" };
  if (to.meta.auth && !auth.user) return { name: "login", query: { redirect: to.fullPath } };
  if (to.name === "login" && auth.user) return { name: "library" };
  if (to.meta.admin && auth.user?.role !== "admin") return { name: "library" };
  return true;
});

router.afterEach((to) => {
  const title = (to.meta.title as string) || "";
  const localized = title ? t(title) : "";
  document.title = localized ? `${localized} · RPG Maker Online` : "RPG Maker Online";
});

export default router;
