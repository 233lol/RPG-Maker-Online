import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { locale, setLocale, toggleLocale, initLocale, t } from "../../src/i18n";
import { api, auth, refreshStatus, onUnauthorized, setUnauthorizedHandler } from "../../src/api";
import { saveSummary, slotLabel, reasonLabel, kindLabel, levelLabel } from "../../src/save_labels";
import { formatDateTime } from "../../src/format";
import { theme, applyTheme, setTheme } from "../../src/theme";

const fetchMock = vi.fn();

beforeEach(() => {
  setLocale("zh");
  localStorage.clear();
  document.documentElement.lang = "";
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.className = "";
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
  auth.user = null;
  auth.ready = false;
  auth.needsSetup = false;
  auth.allowRegistration = false;
  auth.registerInviteRequired = false;
  auth.passwordMinLength = 8;
  setUnauthorizedHandler(() => {});
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("i18n helpers", () => {
  it("toggles and initializes locale, persists it and falls back for missing translations", async () => {
    expect(locale.value).toBe("zh");
    await toggleLocale();
    expect(locale.value).toBe("en");
    expect(localStorage.getItem("rmo_locale")).toBe("en");
    expect(document.documentElement.lang).toBe("en");
    expect(t("游戏库")).toBe("Library");
    expect(t("missing-key")).toBe("missing-key");
    expect(t("已导入 {n} 个存档文件", { n: 3 })).toContain("3");
    await toggleLocale();
    expect(locale.value).toBe("zh");
    expect(document.documentElement.lang).toBe("zh-CN");
    localStorage.removeItem("rmo_locale");
    await setLocale("en");
    await initLocale();
    expect(document.documentElement.lang).toBe("en");
    await setLocale("ja");
    expect(document.documentElement.lang).toBe("ja");
    expect(t("游戏库")).toBe("ゲームライブラリ");
  });
});

describe("api helper edge cases", () => {
  it("preserves custom request headers and handles empty responses", async () => {
    fetchMock.mockResolvedValueOnce(new Response("", { status: 200 }));
    expect(await api("/empty")).toBeNull();
    const init = fetchMock.mock.calls[0][1] as RequestInit;
    expect((init.headers as Headers).get("Accept-Language")).toBe("zh-CN");

    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    await api("/custom", { method: "POST", headers: { "X-Test": "1" }, body: { a: true } });
    const customInit = fetchMock.mock.calls[1][1] as RequestInit;
    expect((customInit.headers as Headers).get("X-Test")).toBe("1");
    expect((customInit.headers as Headers).get("Content-Type")).toBe("application/json");

    await setLocale("ja");
    fetchMock.mockResolvedValueOnce(new Response("", { status: 200 }));
    await api("/empty-ja");
    const jaInit = fetchMock.mock.calls[2][1] as RequestInit;
    expect((jaInit.headers as Headers).get("Accept-Language")).toBe("ja");
    await setLocale("zh");
  });

  it("returns null user status and preserves defaults when fields are missing", async () => {
    auth.passwordMinLength = 10;
    fetchMock.mockResolvedValueOnce(
      new Response(JSON.stringify({ needs_setup: true, user: null, allow_registration: false }), { status: 200 })
    );
    await refreshStatus(true);
    expect(auth.user).toBeNull();
    expect(auth.needsSetup).toBe(true);
    expect(auth.passwordMinLength).toBe(10);
    expect(auth.registerInviteRequired).toBe(false);
  });

  it("supports replacing the unauthorized handler", async () => {
    const first = vi.fn();
    const second = vi.fn();
    onUnauthorized(first);
    onUnauthorized(second);
    auth.user = { id: 1, username: "u", role: "user" } as any;
    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ error: "expired" }), { status: 401 }));
    await expect(api("/me")).rejects.toMatchObject({ status: 401, message: "expired" });
    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenCalledTimes(1);
  });
});

describe("save labels and theme edge cases", () => {
  it("handles optional save metadata and unknown kinds/levels/reasons", () => {
    const base = { id: 1, name: "x.rpgsave", size: 1, sha256: "a", version: 1, deleted: false, created_at: 1, updated_at: 1 };
    expect(slotLabel({ ...base, kind: "slot", slot: 0 })).toBeTruthy();
    expect(kindLabel("")).toBe("文件");
    expect(levelLabel("debug")).toBe("信息");
    expect(reasonLabel(undefined as any)).toBe("保存");
    expect(saveSummary({ ...base, kind: "slot", playtime: "", location: "", characters: [] })).toEqual([]);
    expect(formatDateTime(undefined, { fallback: "never" })).toBe("never");
  });

  it("ignores storage failures while applying a theme", () => {
    const spy = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("quota");
    });
    expect(() => applyTheme("light")).not.toThrow();
    expect(theme.value).toBe("light");
    expect(document.documentElement.dataset.theme).toBe("light");
    spy.mockRestore();
    setTheme("dark");
    expect(theme.value).toBe("dark");
  });
});
