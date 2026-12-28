import { describe, it, expect, vi, beforeEach } from "vitest";
import { auth, refreshStatus } from "../../src/api";
import { setLocale } from "../../src/i18n";

vi.mock("../../src/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../src/api")>();
  return { ...actual, refreshStatus: vi.fn() };
});
const mockedRefresh = vi.mocked(refreshStatus);

import router from "../../src/router";
import { setUnauthorizedHandler } from "../../src/api";

function resetAuth() {
  auth.user = null;
  auth.ready = false;
  auth.needsSetup = false;
  auth.allowRegistration = false;
  auth.registerInviteRequired = false;
  auth.passwordMinLength = 8;
}

beforeEach(async () => {
  setLocale("zh");
  resetAuth();
  mockedRefresh.mockReset();
  mockedRefresh.mockResolvedValue(undefined);
  setUnauthorizedHandler(() => {});
  document.title = "";
});

describe("router guards and titles", () => {
  it("redirects unauthenticated users to login with the original path", async () => {
    await router.push("/library");
    expect(router.currentRoute.value.name).toBe("login");
    expect(router.currentRoute.value.query.redirect).toBe("/library");
    expect(mockedRefresh).toHaveBeenCalledWith(false);

    await router.push("/stats");
    expect(router.currentRoute.value.name).toBe("login");
    expect(router.currentRoute.value.query.redirect).toBe("/stats");
  });

  it("enforces setup mode and prevents revisiting setup", async () => {
    auth.needsSetup = true;
    await router.push("/library");
    expect(router.currentRoute.value.name).toBe("setup");
    expect(document.title).toBe("初始化 · RPG Maker Online");

    auth.needsSetup = false;
    await router.push("/login");
    expect(router.currentRoute.value.name).toBe("login");
    await router.push("/setup");
    expect(router.currentRoute.value.name).toBe("login");
  });

  it("redirects authenticated users away from login and enforces admin routes", async () => {
    auth.user = { id: 2, username: "player", role: "user", disabled: false, created_at: 1 } as any;
    await router.push("/login");
    expect(router.currentRoute.value.name).toBe("library");

    await router.push("/admin/users");
    expect(router.currentRoute.value.name).toBe("library");

    auth.user = { id: 1, username: "admin", role: "admin", disabled: false, created_at: 1 } as any;
    await router.push("/admin/groups");
    expect(router.currentRoute.value.name).toBe("admin-groups");
    expect(document.title).toBe("用户分组 · RPG Maker Online");

    await router.push("/admin/users/7/saves");
    expect(router.currentRoute.value.name).toBe("admin-user-saves");
    expect(router.currentRoute.value.params.id).toBe("7");

    await router.push("/games/5");
    expect(router.currentRoute.value.name).toBe("game");
    expect(router.currentRoute.value.params.id).toBe("5");
  });

  it("handles catch-all redirects, root redirect and refresh failures", async () => {
    auth.user = { id: 1, username: "admin", role: "admin", disabled: false, created_at: 1 } as any;
    await router.push("/");
    expect(router.currentRoute.value.name).toBe("library");
    await router.push("/unknown/path");
    expect(router.currentRoute.value.name).toBe("library");
    expect(router.currentRoute.value.fullPath).toBe("/library");

    // Status refresh failures still allow bare login/setup pages.
    mockedRefresh.mockRejectedValueOnce(new Error("offline"));
    await router.push("/login");
    expect(router.currentRoute.value.name).toBe("login");

    mockedRefresh.mockRejectedValueOnce(new Error("offline"));
    auth.needsSetup = true;
    auth.user = null;
    await router.push("/setup");
    expect(router.currentRoute.value.name).toBe("setup");

    auth.needsSetup = false;
    auth.user = null;
    mockedRefresh.mockRejectedValueOnce(new Error("offline"));
    await router.push("/library");
    expect(router.currentRoute.value.name).toBe("login");
  });

  it("updates the document title using the active locale", async () => {
    auth.user = { id: 1, username: "admin", role: "admin", disabled: false, created_at: 1 } as any;
    await router.push("/library");
    expect(document.title).toBe("游戏库 · RPG Maker Online");
    await setLocale("en");
    await router.push("/stats");
    expect(document.title).toBe("Playtime Stats · RPG Maker Online");
    await router.push("/admin/audit");
    expect(document.title).toBe("Audit Log · RPG Maker Online");
    setLocale("zh");
  });
});
