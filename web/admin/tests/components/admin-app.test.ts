import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import { reactive, nextTick } from "vue";
import ElementPlus from "element-plus";
import App from "../../src/App.vue";
import { auth, api } from "../../src/api";
import { locale, setLocale } from "../../src/i18n";
import { theme, setTheme } from "../../src/theme";
import type { Announcement } from "../../src/types";

const routerMock = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }));
const routeState = reactive({
  path: "/library",
  name: "library",
  query: {} as Record<string, unknown>,
  meta: { title: "游戏库" } as Record<string, unknown>,
});
vi.mock("vue-router", () => ({
  useRoute: () => routeState,
  useRouter: () => routerMock,
  RouterLink: { props: ["to"], template: "<a><slot /></a>" },
}));
vi.mock("../../src/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../src/api")>();
  return { ...actual, api: vi.fn() };
});
const mockedApi = vi.mocked(api);

function asyncStub(name: string) {
  return {
    name,
    props: ["modelValue"],
    template: `<div class="stub-${name}" :data-open="String(modelValue)" />`,
  };
}

const globalConfig = {
  plugins: [ElementPlus],
  stubs: {
    teleport: true,
    transition: false,
    RouterView: { template: '<div class="router-view" />' },
    RouterLink: { props: ["to"], template: "<a><slot /></a>" },
    ElDropdown: {
      name: "ElDropdown",
      emits: ["command"],
      template: '<div class="el-dropdown-stub"><slot /><slot name="dropdown" /></div>',
    },
    ElDropdownMenu: { template: '<div class="el-dropdown-menu-stub"><slot /></div>' },
    ElDropdownItem: { props: ["command"], template: '<div class="el-dropdown-item-stub"><slot /></div>' },
    CommandPalette: asyncStub("CommandPalette"),
    AccountPasswordDialog: asyncStub("AccountPasswordDialog"),
    AccountTotpDialog: asyncStub("AccountTotpDialog"),
    AccountStorageDialog: asyncStub("AccountStorageDialog"),
    AccountSessionsDialog: asyncStub("AccountSessionsDialog"),
  },
};

function announcement(overrides: Partial<Announcement> = {}): Announcement {
  return {
    id: 1,
    title: "Notice",
    body: "Body text",
    level: "info",
    active: true,
    created_at: 1700000000,
    updated_at: 2,
    ...overrides,
  };
}

beforeEach(() => {
  setLocale("zh");
  setTheme("dark");
  localStorage.clear();
  auth.user = { id: 1, username: "admin", role: "admin", disabled: false, created_at: 1 } as any;
  auth.ready = true;
  auth.needsSetup = false;
  routeState.path = "/library";
  routeState.name = "library";
  routeState.query = {};
  routeState.meta = { title: "游戏库" };
  routerMock.push.mockReset();
  routerMock.replace.mockReset();
  mockedApi.mockReset();
  vi.restoreAllMocks();
});

describe("App", () => {
  it("renders the admin shell, announcements, theme/locale controls, palette shortcut and account commands", async () => {
    let items = [announcement(), announcement({ id: 2, title: "Old News", body: "Old body", level: "warning", updated_at: 2 })];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/announcements" && method === "GET") return { announcements: items } as any;
      if (path === "/logout" && method === "POST") return { ok: true } as any;
      throw new Error("unexpected " + method + " " + path);
    });
    localStorage.setItem("rmo_dismissed_announcements", JSON.stringify({ "2": 2 }));
    const wrapper = mount(App, { global: globalConfig });
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/announcements");
    expect(wrapper.find(".topbar").exists()).toBe(true);
    expect(wrapper.text()).toContain("Notice");
    expect(wrapper.text()).toContain("Body text");
    expect(wrapper.text()).not.toContain("Old body");

    // Admin navigation.
    for (const label of ["游戏库", "游玩统计", "管理概览", "游戏管理", "公告管理", "用户管理", "用户分组", "审计日志"]) {
      expect(wrapper.find(".nav").text()).toContain(label);
    }
    expect(wrapper.find(".mobile-nav-toggle").exists()).toBe(true);
    await wrapper.find('button[aria-label="打开导航菜单"]').trigger("click");
    await nextTick();
    expect(wrapper.find(".mobile-nav-panel").exists()).toBe(true);
    expect(wrapper.find(".mobile-nav-panel").text()).toContain("游戏管理");
    expect(wrapper.find(".mobile-nav-panel").text()).toContain("游玩统计");
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    await nextTick();
    expect(wrapper.find(".mobile-nav-panel").exists()).toBe(false);
    expect(wrapper.find(".account-trigger").text()).toContain("admin");
    expect(wrapper.find(".account-trigger").text()).toContain("管理员");
    expect(wrapper.text()).toContain("游戏原文件只读，存档保存于服务端数据库");

    // Dismissing an announcement persists it.
    await wrapper.find(".ann-close").trigger("click");
    await nextTick();
    expect(wrapper.findAll(".announcement-banner").length).toBe(0);
    expect(JSON.parse(localStorage.getItem("rmo_dismissed_announcements") || "{}")).toMatchObject({ "1": 2, "2": 2 });

    // Updating an announcement makes it visible again for a new user id.
    items = [
      announcement({ updated_at: 3 }),
      announcement({ id: 2, title: "Old News", body: "Old body", level: "warning", updated_at: 2 }),
    ];
    auth.user = { ...(auth.user as any), id: 5 };
    await flushPromises();
    expect(wrapper.text()).toContain("Notice");
    expect(wrapper.text()).not.toContain("Old body");

    // Theme toggle.
    expect(theme.value).toBe("dark");
    await wrapper.find('button[aria-label="切换到浅色模式"]').trigger("click");
    expect(theme.value).toBe("light");
    expect(document.documentElement.dataset.theme).toBe("light");
    expect(localStorage.getItem("rmo_theme")).toBe("light");
    await wrapper.find('button[aria-label="切换到深色模式"]').trigger("click");
    expect(theme.value).toBe("dark");

    // Locale selector.
    await wrapper.find(".locale-select").setValue("en");
    expect(locale.value).toBe("en");
    await wrapper.find(".locale-select").setValue("zh");
    expect(locale.value).toBe("zh");

    // Ctrl+K toggles the command palette and the toolbar button opens it.
    const palette = () => wrapper.findComponent({ name: "CommandPalette" });
    expect(palette().props("modelValue")).toBe(false);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "k", ctrlKey: true }));
    await nextTick();
    expect(palette().props("modelValue")).toBe(true);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "K", metaKey: true }));
    await nextTick();
    expect(palette().props("modelValue")).toBe(false);
    await wrapper.find('button[aria-label="快速跳转"]').trigger("click");
    await nextTick();
    expect(palette().props("modelValue")).toBe(true);

    // Route change moves focus to main and announces the title.
    routeState.path = "/stats";
    routeState.name = "stats";
    routeState.meta = { title: "游玩统计" };
    await nextTick();
    await nextTick();
    await flushPromises();
    expect(wrapper.find(".sr-only").text()).toContain("游玩统计");
    expect(wrapper.find("#rmo-main").attributes("tabindex")).toBe("-1");

    // Ctrl/Cmd+K does not hijack inputs, composition, or open dialogs.
    const paletteButton = () => wrapper.find('button[aria-label="快速跳转"]');
    expect(paletteButton().attributes("aria-expanded")).toBe("true");
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "k", ctrlKey: true }));
    await nextTick();
    expect(palette().props("modelValue")).toBe(false);
    expect(paletteButton().attributes("aria-expanded")).toBe("false");
    const input = document.createElement("input");
    document.body.appendChild(input);
    input.focus();
    const typed = new KeyboardEvent("keydown", { key: "k", ctrlKey: true, bubbles: true, cancelable: true });
    input.dispatchEvent(typed);
    expect(typed.defaultPrevented).toBe(false);
    expect(palette().props("modelValue")).toBe(false);
    const composing = new KeyboardEvent("keydown", { key: "k", ctrlKey: true, isComposing: true, cancelable: true });
    window.dispatchEvent(composing);
    expect(palette().props("modelValue")).toBe(false);
    const overlay = document.createElement("div");
    overlay.className = "el-overlay";
    document.body.appendChild(overlay);
    const blocked = new KeyboardEvent("keydown", { key: "k", metaKey: true, cancelable: true });
    window.dispatchEvent(blocked);
    expect(blocked.defaultPrevented).toBe(false);
    expect(palette().props("modelValue")).toBe(false);
    overlay.remove();
    const hiddenOverlay = document.createElement("div");
    hiddenOverlay.className = "el-overlay";
    hiddenOverlay.style.display = "none";
    const hiddenDialog = document.createElement("div");
    hiddenDialog.setAttribute("role", "dialog");
    hiddenDialog.setAttribute("aria-modal", "true");
    hiddenDialog.style.display = "block";
    hiddenOverlay.appendChild(hiddenDialog);
    document.body.appendChild(hiddenOverlay);
    const afterHidden = new KeyboardEvent("keydown", { key: "k", metaKey: true, cancelable: true });
    window.dispatchEvent(afterHidden);
    await nextTick();
    expect(afterHidden.defaultPrevented).toBe(true);
    expect(palette().props("modelValue")).toBe(true);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "k", ctrlKey: true }));
    await nextTick();
    expect(palette().props("modelValue")).toBe(false);
    hiddenOverlay.remove();
    input.remove();

    // Skip link focuses main without navigation.
    const skip = wrapper.find(".skip-link");
    expect(skip.text()).toContain("跳到主要内容");
    await skip.trigger("click");

    // Account commands open their dialogs.
    const dropdown = wrapper.findComponent({ name: "ElDropdown" });
    expect(dropdown.exists()).toBe(true);
    expect(wrapper.find(".el-dropdown-menu-stub").text()).toContain("存储占用");
    expect(wrapper.find(".el-dropdown-menu-stub").text()).toContain("两步验证");
    for (const [command, selector] of [
      ["storage", ".stub-AccountStorageDialog"],
      ["sessions", ".stub-AccountSessionsDialog"],
      ["password", ".stub-AccountPasswordDialog"],
      ["totp", ".stub-AccountTotpDialog"],
    ] as const) {
      dropdown.vm.$emit("command", command);
      await nextTick();
      expect(wrapper.find(selector).exists()).toBe(true);
    }

    // Logout clears the user and redirects to login.
    dropdown.vm.$emit("command", "logout");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/logout", { method: "POST" });
    expect(auth.user).toBeNull();
    expect(routerMock.replace).toHaveBeenCalledWith("/login");
    expect(wrapper.findAll(".announcement-banner").length).toBe(0);
  });

  it("hides admin nav for players, tolerates announcement failures and ignores logout failures", async () => {
    auth.user = { id: 3, username: "player", role: "user", disabled: false, created_at: 1 } as any;
    localStorage.setItem("rmo_dismissed_announcements", "not-json");
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      if (path === "/announcements") throw new Error("announcement down");
      if (path === "/logout" && opts?.method === "POST") throw new Error("logout down");
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(App, { global: globalConfig });
    await flushPromises();
    expect(wrapper.find(".nav").text()).toContain("游戏库");
    expect(wrapper.find(".nav").text()).toContain("游玩统计");
    expect(wrapper.find(".nav").text()).not.toContain("管理概览");
    expect(wrapper.find(".nav").text()).not.toContain("用户管理");
    expect(wrapper.find(".account-trigger").text()).not.toContain("管理员");

    // Logout failure is ignored.
    wrapper.findComponent({ name: "ElDropdown" }).vm.$emit("command", "logout");
    await flushPromises();
    expect(auth.user).toBeNull();
    expect(routerMock.replace).toHaveBeenCalledWith("/login");

    // Bare routes render only the outlet without fetching announcements.
    routeState.path = "/login";
    routeState.name = "login";
    routeState.meta = { bare: true, title: "登录" };
    mockedApi.mockClear();
    const bare = mount(App, { global: globalConfig });
    await flushPromises();
    expect(bare.find(".bare-shell").exists()).toBe(true);
    expect(bare.find(".topbar").exists()).toBe(false);
    expect(bare.find(".router-view").exists()).toBe(true);
    expect(bare.find('.bare-controls button[aria-label="切换到浅色模式"]').exists()).toBe(true);
    expect(bare.find('.bare-controls select[aria-label="界面语言"]').exists()).toBe(true);
    await bare.find(".bare-controls .locale-select").setValue("en");
    expect(locale.value).toBe("en");
    await bare.find(".bare-controls .locale-select").setValue("zh");
    expect(locale.value).toBe("zh");
    expect(mockedApi).not.toHaveBeenCalled();
  });

  it("shows dismiss buttons and error-level announcement alerts", async () => {
    mockedApi.mockResolvedValue({
      announcements: [announcement({ level: "error", title: "Outage", body: "Server down", updated_at: 5 })],
    } as never);
    const wrapper = mount(App, { global: globalConfig });
    await flushPromises();
    const banner = wrapper.find(".announcement-banner");
    expect(banner.classes()).toContain("error");
    expect(banner.attributes("role")).toBe("alert");
    expect(banner.text()).toContain("Outage");
    expect(banner.find(".ann-close").attributes("aria-label")).toBe("关闭");
  });
});
