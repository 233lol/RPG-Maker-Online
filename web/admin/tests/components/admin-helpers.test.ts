import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { ref, nextTick } from "vue";
import { formatBytes, formatDuration, formatDateTime, formatDate, formatTimeAgo } from "../../src/format";
import { splitTags, tagList, reasonLabel, kindLabel, slotLabel, saveSummary, levelLabel } from "../../src/save_labels";
import { auditActionLabel, auditActionType } from "../../src/labels";
import { theme, setTheme, toggleTheme, initTheme, applyTheme } from "../../src/theme";
import { auth, api, refreshStatus, onUnauthorized, setUnauthorizedHandler } from "../../src/api";
import {
  libraryQueryText,
  parseLibraryFilter,
  parseLibrarySort,
  libraryStateFromQuery,
  sameLibraryQuery,
  queryFromLibraryState,
} from "../../src/library_query";
import { usePagination } from "../../src/pagination";
import { locale, setLocale, t } from "../../src/i18n";

const fetchMock = vi.fn();

beforeEach(() => {
  setLocale("zh");
  localStorage.clear();
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.className = "";
  document.head.innerHTML = "";
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
  auth.ready = false;
  auth.user = null;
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

describe("admin format helpers", () => {
  it("formats byte sizes across units", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(2048)).toBe("2.0 KB");
    expect(formatBytes(3 * 1024 * 1024)).toBe("3.00 MB");
    expect(formatBytes(2 * 1024 * 1024 * 1024)).toBe("2.00 GB");
  });

  it("formats durations and timestamps with locale switching", async () => {
    expect(formatDuration(0)).toBe("0 秒");
    expect(formatDuration(45)).toBe("45 秒");
    expect(formatDuration(120)).toBe("2 分钟");
    expect(formatDuration(3600)).toBe("1 小时");
    expect(formatDuration(3660)).toBe("1 小时 1 分");
    expect(formatDateTime(null, { fallback: "never" })).toBe("never");
    expect(formatDateTime(0)).toBe("—");
    const ts = 1_700_000_000;
    expect(formatDateTime(ts).length).toBeGreaterThan(0);
    expect(formatDateTime(ts, { seconds: true }).length).toBeGreaterThan(0);
    expect(formatDate(ts).length).toBeGreaterThan(0);
    expect(formatDate(0, "none")).toBe("none");
    await setLocale("en");
    expect(formatDuration(60)).toBe("1m");
    expect(formatBytes(1024)).toBe("1.0 KB");
  });

  it("formats relative times", () => {
    const now = Date.now();
    expect(formatTimeAgo(null)).toBe("尚未游玩");
    expect(formatTimeAgo(Math.floor(now / 1000))).toBe("刚刚");
    expect(formatTimeAgo(Math.floor((now - 5 * 60_000) / 1000))).toBe("5 分钟前");
    expect(formatTimeAgo(Math.floor((now - 2 * 3_600_000) / 1000))).toBe("2 小时前");
    expect(formatTimeAgo(Math.floor((now - 3 * 86_400_000) / 1000))).toBe("3 天前");
    const old = Math.floor((now - 30 * 86_400_000) / 1000);
    expect(formatTimeAgo(old)).toBe(formatDate(old));
  });
});

describe("save labels", () => {
  it("splits tags and computes tag lists", () => {
    expect(splitTags(" a, b，c\td  ")).toEqual(["a", "b", "c", "d"]);
    expect(splitTags("")).toEqual([]);
    const many = "a,b,c,d,e,f,g,h";
    expect(tagList(many)).toEqual(["a", "b", "c", "d", "e", "f"]);
  });

  it("maps reasons, kinds and levels", () => {
    for (const reason of ["game", "import", "import-local", "restore", "snapshot"]) {
      expect(reasonLabel(reason)).not.toBe("");
    }
    expect(reasonLabel("custom")).toBe("custom");
    expect(reasonLabel("")).toBe("保存");
    for (const kind of ["slot", "autosave", "config", "global", "other", "unknown"]) {
      expect(kindLabel(kind)).not.toBe("");
    }
    expect(kindLabel()).toBe("文件");
    expect(levelLabel("error")).toBe("错误");
    expect(levelLabel("warn")).toBe("警告");
    expect(levelLabel("info")).toBe("信息");
  });

  it("labels save slots and summaries", () => {
    const base = { id: 1, name: "file1.rpgsave", size: 1, sha256: "a", version: 1, deleted: false, created_at: 1, updated_at: 1 };
    expect(slotLabel({ ...base, kind: "slot", slot: 2 })).toBe("槽位 2");
    expect(slotLabel({ ...base, kind: "slot", slot: 2, backup: true })).toBe("槽位 2 · 备份");
    expect(slotLabel({ ...base, kind: "slot" })).toBe("槽位 ?");
    expect(slotLabel({ ...base, kind: "autosave" })).toBe("自动存档");
    expect(slotLabel({ ...base, kind: "config" })).toBe("配置");
    expect(slotLabel({ ...base, kind: "global" })).toBe("全局读档信息");
    expect(slotLabel({ ...base, kind: "other" })).toBe("插件数据");
    expect(slotLabel({ ...base })).toBe("file1.rpgsave");

    expect(saveSummary(base)).toEqual([]);
    expect(
      saveSummary({
        ...base,
        kind: "slot",
        playtime: "1:02",
        location: "Forest",
        characters: ["Alice", "Bob"],
        unparsed: true,
      })
    ).toEqual(["游玩 1:02", "Forest", "Alice / Bob", "未识别存档格式"]);
  });
});

describe("audit labels", () => {
  it("maps known actions and severities", () => {
    expect(auditActionLabel("login")).toBe("登录");
    expect(auditActionLabel("unknown_action")).toBe("unknown_action");
    expect(auditActionLabel("admin_save_batch_delete")).toBe("管理员批量删除存档");
    expect(auditActionType("user_delete")).toBe("danger");
    expect(auditActionType("admin_save_batch_delete")).toBe("danger");
    expect(auditActionType("snapshot_batch_delete")).toBe("danger");
    expect(auditActionType("password_change")).toBe("warning");
    expect(auditActionType("events_clear")).toBe("warning");
    expect(auditActionType("game_runtime_config")).toBe("warning");
    expect(auditActionType("user_import")).toBe("warning");
    expect(auditActionType("game_register")).toBe("success");
    expect(auditActionType("save_export")).toBe("info");
  });
});

describe("theme helpers", () => {
  it("applies, toggles and persists the theme", () => {
    const meta = document.createElement("meta");
    meta.setAttribute("name", "theme-color");
    document.head.appendChild(meta);

    setTheme("light");
    expect(theme.value).toBe("light");
    expect(document.documentElement.dataset.theme).toBe("light");
    expect(document.documentElement.classList.contains("dark")).toBe(false);
    expect(localStorage.getItem("rmo_theme")).toBe("light");
    expect(meta.getAttribute("content")).toBe("#f2f4fb");

    toggleTheme();
    expect(theme.value).toBe("dark");
    expect(document.documentElement.classList.contains("dark")).toBe(true);
    expect(meta.getAttribute("content")).toBe("#0b0d15");

    initTheme();
    expect(theme.value).toBe("dark");
    applyTheme("light");
    expect(theme.value).toBe("light");
  });
});

describe("api and auth helpers", () => {
  it("refreshes and caches status", async () => {
    fetchMock.mockResolvedValue(
      new Response(
        JSON.stringify({
          needs_setup: false,
          user: { id: 1, username: "admin", role: "admin" },
          allow_registration: true,
          register_invite_required: true,
          password_min_length: 12,
        }),
        { status: 200 }
      )
    );
    await refreshStatus();
    expect(auth.ready).toBe(true);
    expect(auth.needsSetup).toBe(false);
    expect(auth.user?.username).toBe("admin");
    expect(auth.allowRegistration).toBe(true);
    expect(auth.registerInviteRequired).toBe(true);
    expect(auth.passwordMinLength).toBe(12);
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // Already ready, so no new request unless forced.
    await refreshStatus();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    fetchMock.mockResolvedValueOnce(
      new Response(JSON.stringify({ needs_setup: true, user: null, allow_registration: false }), { status: 200 })
    );
    await refreshStatus(true);
    expect(auth.needsSetup).toBe(true);
    expect(auth.user).toBeNull();

    fetchMock.mockResolvedValueOnce(new Response("", { status: 500 }));
    await expect(refreshStatus(true)).rejects.toThrow();
  });

  it("serializes JSON bodies and handles API errors", async () => {
    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    const result = await api<{ ok: boolean }>("/status", { method: "POST", body: { a: 1 } });
    expect(result.ok).toBe(true);
    const init = fetchMock.mock.calls[0][1] as RequestInit;
    expect(fetchMock.mock.calls[0][0]).toBe("/api/v1/status");
    expect((init.headers as Headers).get("Content-Type")).toBe("application/json");
    expect(init.body).toBe('{"a":1}');

    // Keep special bodies as-is.
    const form = new FormData();
    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    await api("/upload", { method: "POST", body: form });
    const formInit = fetchMock.mock.calls[1][1] as RequestInit;
    expect(formInit.body).toBe(form);
    expect((formInit.headers as Headers).get("Content-Type")).toBeNull();

    const blob = new Blob(["hi"]);
    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    await api("/blob", { method: "POST", body: blob });
    expect((fetchMock.mock.calls[2][1] as RequestInit).body).toBe(blob);

    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    await api("/buffer", { method: "POST", body: new ArrayBuffer(4) });
    expect((fetchMock.mock.calls[3][1] as RequestInit).body).toBeInstanceOf(ArrayBuffer);

    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    await api("/view", { method: "POST", body: new Uint8Array([1, 2]) });
    expect(ArrayBuffer.isView((fetchMock.mock.calls[4][1] as RequestInit).body)).toBe(true);

    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    await api("/text", { method: "POST", body: "raw" });
    expect((fetchMock.mock.calls[5][1] as RequestInit).body).toBe("raw");

    // Plain text response falls back gracefully.
    fetchMock.mockResolvedValueOnce(new Response("plain", { status: 200 }));
    expect(await api<string>("/plain")).toBe("plain");

    // Error responses expose status/code and localized message.
    const unauthorized = vi.fn();
    onUnauthorized(unauthorized);
    auth.user = { id: 9, username: "u", role: "user" } as any;
    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ error: "bad", code: "E_BAD" }), { status: 401 }));
    await expect(api("/secure")).rejects.toMatchObject({ message: "bad", code: "E_BAD", status: 401 });
    expect(auth.user).toBeNull();
    expect(unauthorized).toHaveBeenCalledTimes(1);

    // 401 on login endpoints does not trigger the global unauthorized handler.
    auth.user = { id: 9, username: "u", role: "user" } as any;
    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ error: "denied" }), { status: 401 }));
    await expect(api("/login")).rejects.toThrow("denied");
    expect(unauthorized).toHaveBeenCalledTimes(1);
    expect(auth.user).not.toBeNull();

    // Non-JSON error and default message.
    fetchMock.mockResolvedValueOnce(new Response("oops", { status: 500 }));
    await expect(api("/fail")).rejects.toMatchObject({ status: 500 });

    // Network failure uses the offline message.
    fetchMock.mockRejectedValueOnce(new Error("offline"));
    await expect(api("/network")).rejects.toThrow("无法连接服务器，请检查网络或服务是否运行");

    // English locale sends the English Accept-Language header.
    setLocale("en");
    fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({}), { status: 200 }));
    await api("/lang");
    expect((fetchMock.mock.calls.at(-1)![1] as RequestInit).headers).toBeInstanceOf(Headers);
    expect(((fetchMock.mock.calls.at(-1)![1] as RequestInit).headers as Headers).get("Accept-Language")).toBe("en");
  });
});

describe("library query and pagination helpers", () => {
  it("parses and normalizes library query parameters", () => {
    expect(libraryQueryText({ q: "hero" }, "q")).toBe("hero");
    expect(libraryQueryText({ q: ["a", "b"] }, "q")).toBe("a");
    expect(libraryQueryText({ q: 3 as any }, "q")).toBe("");
    expect(parseLibraryFilter("played")).toBe("played");
    expect(parseLibraryFilter("bogus")).toBe("all");
    expect(parseLibrarySort("playtime")).toBe("playtime");
    expect(parseLibrarySort("bogus")).toBe("recent");
    expect(libraryStateFromQuery({ q: "x", filter: "favorite", status: "completed", sort: "rating", tag: "t" })).toEqual({
      search: "x",
      filter: "favorite",
      status: "completed",
      sort: "rating",
      tag: "t",
    });
    expect(libraryStateFromQuery({})).toEqual({ search: "", filter: "all", status: "", sort: "recent", tag: "" });
    expect(sameLibraryQuery({ q: "x", filter: "" }, { filter: "", q: "x" })).toBe(true);
    expect(sameLibraryQuery({ q: "x" }, { q: "y" })).toBe(false);
    expect(sameLibraryQuery({ q: ["x"] }, { q: "x" })).toBe(true);
    expect(sameLibraryQuery({ q: "x" }, { q: "x", tag: "t" })).toBe(false);
    expect(
      queryFromLibraryState({ keep: "1", q: "old", status: "want" }, { search: "new", filter: "all", status: "", sort: "recent", tag: "" })
    ).toEqual({
      keep: "1",
      q: "new",
    });
  });

  it("paginates and clamps pages when the source changes", async () => {
    const source = ref(Array.from({ length: 55 }, (_, i) => i + 1));
    const { page, pageSize, total, pageCount, paged } = usePagination(source);
    expect(total.value).toBe(55);
    expect(pageCount.value).toBe(2);
    expect(paged.value[0]).toBe(1);
    expect(paged.value.length).toBe(50);
    page.value = 2;
    expect(paged.value).toEqual([51, 52, 53, 54, 55]);
    source.value = [1, 2, 3];
    await nextTick();
    expect(page.value).toBe(1);
    pageSize.value = 20;
    expect(pageCount.value).toBe(1);
    expect(paged.value).toEqual([1, 2, 3]);
  });
});

describe("i18n runtime", () => {
  it("interpolates variables and switches locales", async () => {
    await setLocale("zh");
    expect(locale.value).toBe("zh");
    expect(t("请求失败 ({status})", { status: 500 })).toContain("500");
    await setLocale("en");
    expect(locale.value).toBe("en");
    expect(t("请求失败 ({status})", { status: 500 })).toContain("500");
    expect(t("登录")).toBe("Sign in");
    setLocale("zh");
  });
});
