import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage } from "element-plus";
import StatsView from "../../src/views/StatsView.vue";
import AdminAuditView from "../../src/views/AdminAuditView.vue";
import AdminOverviewView from "../../src/views/AdminOverviewView.vue";
import { auth, api } from "../../src/api";
import { setLocale } from "../../src/i18n";

const push = vi.fn();
vi.mock("vue-router", () => ({
  useRouter: () => ({ push }),
  useRoute: () => ({ query: {}, path: "/" }),
}));
vi.mock("../../src/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../src/api")>();
  return { ...actual, api: vi.fn() };
});
const mockedApi = vi.mocked(api);

const globalConfig = {
  plugins: [ElementPlus],
  stubs: {
    RouterLink: { template: "<a><slot /></a>" },
    ElSelect: { template: "<div><slot /></div>" },
    ElOption: true,
    teleport: true,
    transition: false,
  },
};

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
  push.mockReset();
  auth.user = { id: 1, username: "admin", role: "admin" } as any;
  vi.restoreAllMocks();
});

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

function statsReport(days = 30) {
  return {
    days,
    total_seconds: 3660,
    today_seconds: 120,
    daily: [
      { day: "2024-01-01", seconds: 3600 },
      { day: "2024-01-02", seconds: 0 },
      { day: "2024-01-03", seconds: 60 },
    ],
    games: [
      { game_id: 1, name: "Game One", engine: "mv", seconds: 3600, last_played_at: 1700000000, play_count: 2 },
      { game_id: 2, name: "Game Two", engine: "mz", seconds: 60, last_played_at: null, play_count: 1 },
    ],
  };
}

describe("StatsView", () => {
  it("renders personal stats, switches to global admin stats and refreshes", async () => {
    const calls: string[] = [];
    mockedApi.mockImplementation(async (path: string) => {
      calls.push(path);
      if (path.startsWith("/admin/stats/playtime")) {
        return {
          ...statsReport(30),
          total_seconds: 7200,
          users: [{ user_id: 1, username: "admin", seconds: 7200, play_count: 3 }],
        } as any;
      }
      return statsReport(30) as any;
    });
    const wrapper = mount(StatsView, { global: globalConfig });
    await flushPromises();
    expect(calls[0]).toBe("/stats/playtime?days=30");
    expect(wrapper.text()).toContain("累计游玩时长");
    expect(wrapper.text()).toContain("1 小时 1 分");
    expect(wrapper.text()).toContain("各游戏游玩时长");
    expect(wrapper.text()).toContain("Game One");

    const allButton = wrapper.findAll("button").find((b) => b.text() === "全站统计")!;
    await allButton.trigger("click");
    await flushPromises();
    expect(calls).toContain("/admin/stats/playtime?days=30");
    expect(wrapper.text()).toContain("全站游戏排行");
    expect(wrapper.text()).toContain("2 小时");

    const refresh = wrapper.find(".head-actions button");
    await refresh.trigger("click");
    await flushPromises();
    expect(calls.filter((c) => c.startsWith("/admin/stats/playtime")).length).toBeGreaterThanOrEqual(2);

    const meButton = wrapper.findAll("button").find((b) => b.text() === "我的统计")!;
    await meButton.trigger("click");
    await flushPromises();
    expect(calls.filter((c) => c.startsWith("/stats/playtime")).length).toBeGreaterThanOrEqual(2);
  });

  it("ignores stale stats responses and keeps old results on refresh failure", async () => {
    const first = deferred<any>();
    const second = deferred<any>();
    mockedApi.mockImplementationOnce(() => first.promise as any).mockImplementationOnce(() => second.promise as any);
    const SelectStub = {
      name: "ElSelect",
      props: ["modelValue"],
      emits: ["update:modelValue"],
      template: '<div class="el-select-stub"><slot /></div>',
    };
    const wrapper = mount(StatsView, {
      global: { ...globalConfig, stubs: { ...globalConfig.stubs, ElSelect: SelectStub } },
    });
    await flushPromises();
    const select = wrapper.findComponent({ name: "ElSelect" });
    select.vm.$emit("update:modelValue", 7);
    await flushPromises();
    second.resolve({
      ...statsReport(7),
      total_seconds: 7200,
      games: [{ game_id: 1, name: "Seven Day Game", engine: "mv", seconds: 7200, last_played_at: 1700000000, play_count: 1 }],
    });
    await flushPromises();
    expect(wrapper.text()).toContain("2 小时");
    expect(wrapper.text()).toContain("最近 7 天");
    expect(wrapper.text()).toContain("Seven Day Game");
    first.resolve({
      ...statsReport(30),
      total_seconds: 10800,
      games: [{ game_id: 2, name: "Stale Thirty Day", engine: "mv", seconds: 10800, last_played_at: 1700000000, play_count: 1 }],
    });
    await flushPromises();
    expect(wrapper.text()).toContain("2 小时");
    expect(wrapper.text()).not.toContain("Stale Thirty Day");
    expect(wrapper.text()).toContain("最近 7 天");

    // Refresh failure keeps the previous report with an inline error banner.
    mockedApi.mockRejectedValueOnce(new Error("refresh down"));
    await wrapper.find(".head-actions button").trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("刷新失败：refresh down");
    expect(wrapper.find(".refresh-error").exists()).toBe(true);
    expect(wrapper.text()).toContain("2 小时");
    expect(wrapper.text()).not.toContain("读取游玩统计失败");
    mockedApi.mockResolvedValueOnce({ ...statsReport(7), total_seconds: 180 } as never);
    await wrapper
      .findAll(".refresh-error button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.find(".refresh-error").exists()).toBe(false);
    expect(wrapper.text()).toContain("3 分钟");
  });

  it("shows an error state and retries", async () => {
    mockedApi.mockRejectedValueOnce(new Error("stats down"));
    const wrapper = mount(StatsView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("读取游玩统计失败");
    expect(wrapper.text()).toContain("stats down");
    mockedApi.mockResolvedValueOnce(statsReport(30) as never);
    const retry = wrapper.findAll("button").find((b) => b.text().includes("重试"))!;
    await retry.trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("累计游玩时长");
  });
});

function auditLogs(count: number, startId = 1000) {
  return Array.from({ length: count }, (_, i) => ({
    id: startId - i,
    user_id: 1,
    username: i % 2 === 0 ? "admin" : "",
    action: i % 3 === 0 ? "login" : i % 3 === 1 ? "user_delete" : "unknown_action",
    detail: i === 0 ? "login detail" : "",
    ip: i === 0 ? "127.0.0.1" : "",
    created_at: 1700000000,
  }));
}

describe("AdminAuditView", () => {
  it("loads audit logs, handles empty fields and loads older pages", async () => {
    mockedApi.mockImplementation(async (path: string) => {
      if (path.includes("before_id=")) return { logs: auditLogs(1, 900) } as any;
      return { logs: auditLogs(100) } as any;
    });
    const wrapper = mount(AdminAuditView, { global: globalConfig });
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/audit?limit=100");
    expect(wrapper.text()).toContain("login detail");
    expect(wrapper.text()).toContain("127.0.0.1");
    expect(wrapper.text()).toContain("—");
    const loadMore = wrapper.findAll("button").find((b) => b.text().includes("加载更早的记录"));
    expect(loadMore).toBeTruthy();
    await loadMore!.trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/audit?limit=100&before_id=901");
    expect(wrapper.text()).not.toContain("加载更早的记录");
  });

  it("shows empty state, initial error with retry, and load-more errors", async () => {
    mockedApi.mockResolvedValueOnce({ logs: [] } as never);
    let wrapper = mount(AdminAuditView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("暂无审计记录");

    const errorMsg = vi.spyOn(ElMessage, "error").mockImplementation(() => ({ close: () => {} }) as any);
    mockedApi.mockRejectedValueOnce(new Error("audit down"));
    wrapper = mount(AdminAuditView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("读取审计日志失败");
    expect(wrapper.text()).toContain("audit down");
    mockedApi.mockResolvedValueOnce({ logs: auditLogs(100) } as never);
    const retry = wrapper.findAll("button").find((b) => b.text().includes("重试"))!;
    await retry.trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("login detail");
    mockedApi.mockRejectedValueOnce(new Error("page failed"));
    const loadMore = wrapper.findAll("button").find((b) => b.text().includes("加载更早的记录"))!;
    await loadMore.trigger("click");
    await flushPromises();
    expect(errorMsg).toHaveBeenCalledWith("page failed");

    // Refresh button calls load() non-silently.
    mockedApi.mockResolvedValueOnce({ logs: [] } as never);
    await wrapper.find(".head-actions button").trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("暂无审计记录");
  });
});

function overviewData(overrides: Record<string, any> = {}) {
  return {
    users: 10,
    admins: 2,
    disabled_users: 1,
    games: 5,
    enabled_games: 4,
    save_files: 30,
    save_bytes: 2048,
    revisions: 12,
    snapshots: 3,
    reviews: 4,
    rating_avg: 4.5,
    announcements: 2,
    active_announcements: 1,
    active_sessions: 3,
    active_runtime_sessions: 2,
    blob_count: 20,
    blob_bytes: 1024,
    playtime_seconds: 3660,
    error_events: 1,
    audit_logs: 50,
    db_bytes: 4096,
    top_games: [{ game_id: 1, name: "Top Game", engine: "mv", playtime_seconds: 3600, play_count: 5 }],
    recent_audit: [{ id: 1, user_id: 1, username: "admin", action: "login", detail: "detail", ip: "127.0.0.1", created_at: 1700000000 }],
    cache: {
      summary: { entries: 2, bytes: 100, hits: 5, misses: 1, evictions: 0, expirations: 0 },
      boot: { entries: 1, bytes: 50, hits: 3, misses: 2, evictions: 0, expirations: 0 },
      pack: {
        indexes: { entries: 1, bytes: 1000, hits: 4, misses: 1, evictions: 0, expirations: 0 },
        files: { entries: 3, bytes: 2048, hits: 7, misses: 2, evictions: 0, expirations: 0 },
        blocks: { entries: 1, bytes: 4096, hits: 1, misses: 1, evictions: 0, expirations: 0 },
        block_skip: { entries: 0, bytes: 0, hits: 0, misses: 0, evictions: 0, expirations: 0 },
        source_versions: { entries: 1, bytes: 0, hits: 1, misses: 1, evictions: 0, expirations: 0 },
        decoders: 2,
      },
    },
    ...overrides,
  };
}

describe("AdminOverviewView", () => {
  it("renders overview cards, notices, top games and recent audit actions", async () => {
    mockedApi.mockResolvedValue(overviewData() as never);
    const wrapper = mount(AdminOverviewView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("用户总数");
    expect(wrapper.text()).toContain("平均 4.5 星");
    expect(wrapper.text()).toContain("运行诊断中有 1 条错误记录");
    expect(wrapper.text()).toContain("当前有 1 条生效中的玩家公告");
    expect(wrapper.text()).toContain("Top Game");
    expect(wrapper.text()).toContain("detail");
    expect(wrapper.text()).toContain("运行期缓存");
    expect(wrapper.text()).toContain("Pack 解码文件");
    expect(wrapper.text()).toContain("解码器池 2 个");
    const buttons = wrapper.findAll("button");
    const gamesBtn = buttons.find((b) => b.text().includes("游戏管理"))!;
    await gamesBtn.trigger("click");
    expect(push).toHaveBeenCalledWith("/admin/games");
    const annBtn = buttons.find((b) => b.text().includes("公告管理"))!;
    await annBtn.trigger("click");
    expect(push).toHaveBeenCalledWith("/admin/announcements");
    const allAudit = buttons.find((b) => b.text().includes("全部日志"))!;
    await allAudit.trigger("click");
    expect(push).toHaveBeenCalledWith("/admin/audit");
    // Silent refresh path.
    mockedApi.mockResolvedValueOnce(overviewData({ error_events: 0, active_announcements: 0, top_games: [], recent_audit: [] }) as never);
    const refreshSmall = buttons.find((b) => b.text().trim() === "刷新")!;
    await refreshSmall.trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("还没有游戏游玩记录");
    expect(wrapper.text()).toContain("暂无审计记录");
  });

  it("shows error state with retry and handles zero rating", async () => {
    mockedApi.mockRejectedValueOnce(new Error("overview down"));
    const wrapper = mount(AdminOverviewView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("读取管理概览失败");
    expect(wrapper.text()).toContain("overview down");
    mockedApi.mockResolvedValueOnce(overviewData({ rating_avg: 0, top_games: [], recent_audit: [] }) as never);
    const retry = wrapper.findAll("button").find((b) => b.text().includes("重试"))!;
    await retry.trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("暂无评分");
    // Download backup button assigns window.location.href.
    const backup = wrapper.findAll("button").find((b) => b.text().includes("下载数据库备份"))!;
    expect(backup).toBeTruthy();
  });
});

import AdminAnnouncementsView from "../../src/views/AdminAnnouncementsView.vue";
import { ElMessageBox } from "element-plus";

describe("AdminAnnouncementsView", () => {
  function ann(overrides: Record<string, any> = {}) {
    return {
      id: 1,
      title: "Maint",
      body: "Tonight",
      level: "info",
      active: true,
      created_by: 1,
      created_at: 1700000000,
      updated_at: 1700000000,
      ...overrides,
    };
  }

  it("lists, creates, edits, toggles and deletes announcements", async () => {
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(() => ({ close: () => {} }) as any);
    const success = vi.spyOn(ElMessage, "success").mockImplementation(() => ({ close: () => {} }) as any);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    let items = [ann()];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/announcements" && method === "GET") return { announcements: items } as any;
      if (path === "/admin/announcements" && method === "POST") {
        const created = ann({ id: 2, ...opts.body });
        items = [created, ...items];
        return { announcement: created } as any;
      }
      if (path.startsWith("/admin/announcements/") && method === "PATCH") {
        const id = Number(path.split("/").pop());
        const updated = { ...items.find((x) => x.id === id)!, ...opts.body };
        items = items.map((x) => (x.id === id ? updated : x));
        return { announcement: updated } as any;
      }
      if (path.startsWith("/admin/announcements/") && method === "DELETE") {
        const id = Number(path.split("/").pop());
        items = items.filter((x) => x.id !== id);
        return { ok: true } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(AdminAnnouncementsView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("Maint");
    expect(wrapper.text()).toContain("Tonight");

    // Create flow with validation.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("发布公告"))!
      .trigger("click");
    await flushPromises();
    const publishButton = () =>
      wrapper
        .findAll("button")
        .filter((b) => b.text().trim() === "发布公告")
        .at(-1)!;
    await publishButton().trigger("click");
    expect(warning).toHaveBeenCalledWith("请填写公告标题");
    await wrapper.find('input[placeholder*="新游戏上线"]').setValue("New Notice");
    await publishButton().trigger("click");
    expect(warning).toHaveBeenCalledWith("请填写公告内容");
    const textarea = wrapper.find("textarea");
    await textarea.setValue("Body text");
    await publishButton().trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/announcements", {
      method: "POST",
      body: { title: "New Notice", body: "Body text", level: "info", active: true },
    });
    expect(success).toHaveBeenCalled();
    expect(wrapper.text()).toContain("New Notice");

    // Edit flow.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("编辑"))!
      .trigger("click");
    await flushPromises();
    await wrapper.find('input[placeholder*="新游戏上线"]').setValue("Edited Title");
    await wrapper
      .findAll("button")
      .filter((b) => b.text().includes("保存修改"))
      .at(-1)!
      .trigger("click");
    await flushPromises();
    expect(
      mockedApi.mock.calls.some(
        ([p, o]) =>
          typeof p === "string" &&
          p.startsWith("/admin/announcements/") &&
          o?.method === "PATCH" &&
          (o.body as any).title === "Edited Title"
      )
    ).toBe(true);

    // Toggle active on the first row switch.
    const sw = wrapper.find(".el-switch");
    await sw.trigger("click");
    await flushPromises();
    expect(
      mockedApi.mock.calls.some(
        ([p, o]) =>
          typeof p === "string" && p.startsWith("/admin/announcements/") && o?.method === "PATCH" && (o.body as any).active === false
      )
    ).toBe(true);

    // Delete flow with confirmation.
    const deleteButtons = wrapper.findAll("button").filter((b) => b.text().includes("删除"));
    await deleteButtons[0].trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi.mock.calls.some(([p, o]) => p.startsWith("/admin/announcements/") && o?.method === "DELETE")).toBe(true);
  });

  it("shows empty state, error with retry, and handles API failures", async () => {
    const error = vi.spyOn(ElMessage, "error").mockImplementation(() => ({ close: () => {} }) as any);
    vi.spyOn(ElMessage, "warning").mockImplementation(() => ({ close: () => {} }) as any);
    vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    mockedApi.mockRejectedValueOnce(new Error("ann load fail"));
    const wrapper = mount(AdminAnnouncementsView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("读取公告失败");
    expect(wrapper.text()).toContain("ann load fail");
    mockedApi.mockResolvedValueOnce({ announcements: [] } as never);
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("还没有公告");

    // Save error surfaces via message.
    mockedApi.mockResolvedValueOnce({ announcements: [ann()] } as never);
    await wrapper.find(".head-actions button").trigger("click");
    await flushPromises();
    mockedApi.mockRejectedValueOnce(new Error("save failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("编辑"))!
      .trigger("click");
    await flushPromises();
    await wrapper
      .findAll("button")
      .filter((b) => b.text().includes("保存修改"))
      .at(-1)!
      .trigger("click");
    await flushPromises();
    expect(error).toHaveBeenCalledWith("save failed");
    // Cancel edit dialog.
    const cancel = wrapper
      .findAll("button")
      .filter((b) => b.text().trim() === "取消")
      .at(-1)!;
    await cancel.trigger("click");
    await flushPromises();

    // Toggle failure reloads silently.
    mockedApi.mockRejectedValueOnce(new Error("toggle failed"));
    mockedApi.mockResolvedValueOnce({ announcements: [ann()] } as never);
    await wrapper.find(".el-switch").trigger("click");
    await flushPromises();
    expect(error).toHaveBeenCalledWith("toggle failed");
    expect(wrapper.text()).toContain("Maint");

    // Delete failure and cancelled confirmation.
    const confirm = vi.mocked(ElMessageBox.confirm);
    confirm.mockRejectedValueOnce("cancel" as any);
    await wrapper
      .findAll("button")
      .filter((b) => b.text().includes("删除"))[0]
      .trigger("click");
    await flushPromises();
    confirm.mockResolvedValueOnce("ok" as any);
    mockedApi.mockRejectedValueOnce(new Error("delete failed"));
    await wrapper
      .findAll("button")
      .filter((b) => b.text().includes("删除"))[0]
      .trigger("click");
    await flushPromises();
    expect(error).toHaveBeenCalledWith("delete failed");
  });
});
