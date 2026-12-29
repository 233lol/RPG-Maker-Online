import { createRouter, createWebHistory } from "vue-router";
import { auth, refreshStatus } from "./api";
import { t } from "./i18n";
// Route components are code-split so the initial manager shell only loads the
// view that is actually opened (important on mobile/tablet connections).
const SetupView = () => import("./views/SetupView.vue");
const LoginView = () => import("./views/LoginView.vue");
const LibraryView = () => import("./views/LibraryView.vue");
const GameDetailView = () => import("./views/GameDetailView.vue");
const AdminGamesView = () => import("./views/AdminGamesView.vue");
const AdminUsersView = () => import("./views/AdminUsersView.vue");
const AdminGroupsView = () => import("./views/AdminGroupsView.vue");
const AdminAuditView = () => import("./views/AdminAuditView.vue");
const AdminEventStreamView = () => import("./views/AdminEventStreamView.vue");
const StatsView = () => import("./views/StatsView.vue");
const UserProfileView = () => import("./views/UserProfileView.vue");
const CollectionDetailView = () => import("./views/CollectionDetailView.vue");
const AdminUserSavesView = () => import("./views/AdminUserSavesView.vue");
const AdminOverviewView = () => import("./views/AdminOverviewView.vue");
const AdminTasksView = () => import("./views/AdminTasksView.vue");
const AdminAnnouncementsView = () => import("./views/AdminAnnouncementsView.vue");
const AdminStorageView = () => import("./views/AdminStorageView.vue");

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: "/setup", name: "setup", component: SetupView, meta: { bare: true, title: "初始化" } },
    { path: "/login", name: "login", component: LoginView, meta: { bare: true, title: "登录" } },
    { path: "/", redirect: "/library" },
    { path: "/library", name: "library", component: LibraryView, meta: { auth: true, title: "游戏库" } },
    { path: "/stats", name: "stats", component: StatsView, meta: { auth: true, title: "游玩统计" } },
    { path: "/users/:id(\\d+)", name: "user-profile", component: UserProfileView, meta: { auth: true, title: "用户资料" } },
    { path: "/collections/:id(\\d+)", name: "collection-detail", component: CollectionDetailView, meta: { auth: true, title: "游戏清单" } },
    { path: "/games/:id(\\d+)", name: "game", component: GameDetailView, meta: { auth: true, title: "游戏详情" } },
    { path: "/admin/overview", name: "admin-overview", component: AdminOverviewView, meta: { auth: true, admin: true, title: "管理概览" } },
    { path: "/admin/tasks", name: "admin-tasks", component: AdminTasksView, meta: { auth: true, admin: true, title: "后台任务中心" } },
    { path: "/admin/games", name: "admin-games", component: AdminGamesView, meta: { auth: true, admin: true, title: "游戏管理" } },
    { path: "/admin/storage", name: "admin-storage", component: AdminStorageView, meta: { auth: true, admin: true, title: "存储后端" } },
    {
      path: "/admin/announcements",
      name: "admin-announcements",
      component: AdminAnnouncementsView,
      meta: { auth: true, admin: true, title: "公告管理" },
    },
    { path: "/admin/users", name: "admin-users", component: AdminUsersView, meta: { auth: true, admin: true, title: "用户管理" } },
    { path: "/admin/groups", name: "admin-groups", component: AdminGroupsView, meta: { auth: true, admin: true, title: "用户分组" } },
    {
      path: "/admin/users/:id(\\d+)/saves",
      name: "admin-user-saves",
      component: AdminUserSavesView,
      meta: { auth: true, admin: true, title: "用户存档" },
    },
    { path: "/admin/audit", name: "admin-audit", component: AdminAuditView, meta: { auth: true, admin: true, title: "审计日志" } },
    { path: "/admin/events", name: "admin-events", component: AdminEventStreamView, meta: { auth: true, admin: true, title: "事件流" } },
    { path: "/:pathMatch(.*)*", redirect: "/library" },
  ],
});

router.beforeEach(async (to) => {
  try {
    // Do not pass auth.ready as the force flag: once the session is loaded,
    // subsequent navigations must not block on an extra /status request.
    await refreshStatus(false);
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
