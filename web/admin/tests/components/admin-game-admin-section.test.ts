import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage, ElMessageBox } from "element-plus";
import GameAdminSection from "../../src/components/game-detail/GameAdminSection.vue";
import { api } from "../../src/api";
import { setLocale } from "../../src/i18n";
import type { EventItem, GameDetail, PackJob, S3UploadJob } from "../../src/types";

const routerMock = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }));
vi.mock("vue-router", () => ({
  useRouter: () => routerMock,
  useRoute: () => ({ params: {}, query: {}, path: "/games/5", name: "game" }),
  RouterLink: { template: "<a><slot /></a>" },
}));
vi.mock("../../src/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../src/api")>();
  return { ...actual, api: vi.fn() };
});
const mockedApi = vi.mocked(api);

const globalConfig = {
  plugins: [ElementPlus],
  stubs: {
    teleport: true,
    transition: false,
    RouterLink: { template: "<a><slot /></a>" },
    ElSelect: { template: "<div class='el-select-stub'><slot /></div>" },
    ElOption: { props: ["label"], template: "<span class='el-option-stub'>{{ label }}</span>" },
  },
};

function msg() {
  return { close: () => {} } as any;
}

function detailData(detailOverrides: Partial<GameDetail> = {}, gameOverrides: Partial<GameDetail["game"]> = {}): GameDetail {
  return {
    game: {
      id: 5,
      key: "example",
      name: "Example Quest",
      engine: "mv",
      root_path: "/games/example",
      web_root: "/games/example/www",
      title: "",
      version: "1.0",
      description: "",
      tags: "",
      enabled: true,
      storage_kind: "local",
      created_at: 1,
      updated_at: 1,
      ...gameOverrides,
    },
    favorite: false,
    last_played_at: null,
    play_count: 0,
    saves: [],
    snapshots: [],
    snapshot_limit: 20,
    history_keep: 10,
    max_save_bytes: 10 * 1024 * 1024,
    is_admin: true,
    has_icon: false,
    ...detailOverrides,
  } as GameDetail;
}

function packJob(overrides: Partial<PackJob> = {}): PackJob {
  return {
    game_id: 5,
    game_name: "Example Quest",
    status: "running",
    output_path: "/games/example.rmopk",
    processed_files: 1,
    processed_bytes: 1024,
    total_files: 4,
    total_bytes: 4096,
    stored_bytes: 0,
    started_at: 1700000000,
    ...overrides,
  };
}

function uploadJob(overrides: Partial<S3UploadJob> = {}): S3UploadJob {
  return {
    game_id: 5,
    game_name: "Example Quest",
    status: "running",
    bucket: "bucket",
    prefix: "prefix/",
    target_url: "s3://bucket/prefix/example",
    total_files: 4,
    total_bytes: 4096,
    processed_files: 1,
    processed_bytes: 1024,
    uploaded_files: 1,
    uploaded_bytes: 1024,
    skipped_files: 0,
    skipped_bytes: 0,
    started_at: 1700000000,
    ...overrides,
  };
}

function event(id: number, level = "error"): EventItem {
  return { id, level, message: `event ${id}`, created_at: 1700000000 };
}

const baseInfo = {
  library_roots: ["/games"],
  max_save_mb: 50,
  history_keep: 10,
  game_domain: "localhost",
  game_routing: "host",
  allow_registration: false,
  snapshot_limit: 20,
  s3_configured: true,
  s3_bucket: "bucket",
  s3_prefix: "prefix/",
};

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
  vi.restoreAllMocks();
});

describe("GameAdminSection", () => {
  it("handles compat toggles, access persistence, storage checks and local save import", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    let storageCheckResult: any = { ok: true, storage_kind: "local" };
    let importResult: any = {
      source_dir: "/games/example/save",
      imported: ["a.rpgsave"],
      unchanged: ["b.rpgsave"],
      skipped: [{ name: "c.rpgsave", reason: "invalid" }],
    };
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return baseInfo as any;
      if (path === "/admin/games/5/upload-s3" && method === "GET") return { job: null } as any;
      if (path === "/admin/games/5/pack" && method === "GET") return { job: null } as any;
      if (path === "/admin/games/5/compat" && method === "GET") {
        return {
          missing_modules: [{ module: "fs", count: 2, last_at: 1700000000 }],
          runtime_config: { disable_cheat: false },
          has_embedded_cheat: true,
        } as any;
      }
      if (path === "/admin/games/5/compat" && method === "PATCH") return { ok: true } as any;
      if (path === "/admin/games/5/access" && method === "GET") {
        return { access_mode: "public", user_ids: [], group_ids: [] } as any;
      }
      if (path === "/admin/users" && method === "GET") {
        return {
          users: [
            { id: 1, username: "admin", role: "admin", disabled: false, quota_bytes: 0, created_at: 1 },
            { id: 2, username: "player", role: "user", disabled: true, quota_bytes: 0, created_at: 1 },
          ],
        } as any;
      }
      if (path === "/admin/groups" && method === "GET") {
        return {
          groups: [
            { id: 1, name: "Friends", note: "", member_ids: [2], created_at: 1, updated_at: 1 },
            { id: 2, name: "Alpha", note: "", member_ids: [2, 3], created_at: 1, updated_at: 1 },
          ],
        } as any;
      }
      if (path === "/admin/games/5/access" && method === "PUT") {
        return {
          access_mode: opts.body.access_mode,
          user_ids: opts.body.user_ids,
          group_ids: opts.body.group_ids,
        } as any;
      }
      if (path === "/admin/games/5/check-storage" && method === "GET") {
        if (storageCheckResult instanceof Error) throw storageCheckResult;
        return storageCheckResult as any;
      }
      if (path === "/admin/games/5/import-local-saves" && method === "POST") {
        if (importResult instanceof Error) throw importResult;
        return importResult as any;
      }
      if (path === "/admin/games/5/events" && method === "DELETE") return { ok: true } as any;
      throw new Error("unexpected " + method + " " + path);
    });
    const detail = detailData({
      events: [event(2, "error"), event(1, "warn")],
      root_exists: true,
    } as any);
    const wrapper = mount(GameAdminSection, { props: { id: 5, detail }, global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("管理员信息");
    expect(wrapper.text()).toContain("本地目录");
    expect(wrapper.text()).toContain("/games/example");
    expect(wrapper.text()).toContain("/games/example/www/");
    expect(wrapper.text()).toContain("10 MB");
    expect(wrapper.text()).toContain("压缩模式");
    expect(wrapper.text()).toContain("分块大小 (KiB)");
    expect(wrapper.text()).toContain("压缩级别");
    expect(wrapper.text()).toContain("fs × 2");
    expect(wrapper.text()).toContain("event 2");
    expect(wrapper.text()).toContain("错误");
    expect(wrapper.text()).toContain("警告");
    // Compat toggle and save.
    await wrapper.find(".compat-toggle .el-checkbox input").setValue(true);
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("保存运行配置"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/5/compat", {
      method: "PATCH",
      body: { disable_cheat: true },
    });
    expect(success).toHaveBeenCalledWith("运行配置已保存");

    // Access mode becomes dirty only after change and saves restricted mode.
    const saveAccess = () => wrapper.findAll("button").find((b) => b.text().includes("保存访问权限"))!;
    expect((saveAccess().element as HTMLButtonElement).disabled).toBe(true);
    const accessRadios = wrapper.findAll(".access-card .el-radio-button input");
    await accessRadios[1].setValue(true);
    await flushPromises();
    expect((saveAccess().element as HTMLButtonElement).disabled).toBe(false);
    expect(wrapper.find(".access-card").text()).toContain("管理分组");
    // Admin users are not assignable; groups are sorted by name.
    expect(wrapper.find(".access-card").text()).toContain("player · 已禁用");
    expect(wrapper.find(".access-card").text()).not.toContain("admin · 已禁用");
    expect(wrapper.find(".access-card").text()).toContain("Friends（1 人）");
    expect(wrapper.find(".access-card").text()).toContain("Alpha（2 人）");
    await saveAccess().trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/5/access", {
      method: "PUT",
      body: { access_mode: "restricted", user_ids: [], group_ids: [] },
    });
    expect(success).toHaveBeenCalledWith("访问权限已更新");
    expect(wrapper.emitted("changed")).toHaveLength(1);

    // Storage check success then warning then error.
    const checkBtn = () => wrapper.findAll("button").find((b) => b.text().includes("检查存储可用性"))!;
    await checkBtn().trigger("click");
    await flushPromises();
    expect(success).toHaveBeenCalledWith("存储资源可用");
    expect(wrapper.text()).toContain("存储资源检查通过：首页与核心脚本均存在。");

    storageCheckResult = { ok: false, error: "missing index" };
    await checkBtn().trigger("click");
    await flushPromises();
    expect(warning).toHaveBeenCalledWith("missing index");
    expect(wrapper.text()).toContain("存储资源检查未通过：missing index");

    storageCheckResult = new Error("check failed");
    await checkBtn().trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("check failed");

    // Import local saves with summary and error path.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("导入原目录存档"))!
      .trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/5/import-local-saves", { method: "POST" });
    expect(success).toHaveBeenCalledWith("原目录存档处理完成：新导入 1 个，未变化 1 个，跳过 1 个");
    expect(wrapper.emitted("changed")).toHaveLength(2);

    importResult = new Error("import failed");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("导入原目录存档"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("import failed");

    // Clear diagnostics.
    await wrapper
      .findAll("button")
      .find((b) => b.text().trim() === "清空")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/5/events", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("运行诊断已清空");
    expect(wrapper.text()).toContain("暂无运行诊断记录");
  });

  it("preserves unsaved access edits and diagnostic filters across parent refreshes", async () => {
    const calls: string[] = [];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      calls.push(`${method} ${path}`);
      if (path === "/admin/info") return baseInfo as any;
      if (path === "/admin/games/5/upload-s3" && method === "GET") return { job: null } as any;
      if (path === "/admin/games/5/pack" && method === "GET") return { job: null } as any;
      if (path === "/admin/games/5/compat" && method === "GET") {
        return { missing_modules: [], runtime_config: {}, has_embedded_cheat: false } as any;
      }
      if (path === "/admin/games/5/access" && method === "GET") {
        return { access_mode: "public", user_ids: [], group_ids: [] } as any;
      }
      if (path === "/admin/users" || path === "/admin/groups") return { users: [], groups: [] } as any;
      if (path === "/admin/games/5/sources" && method === "GET") return { sources: [] } as any;
      if (path === "/admin/games/5/primary-cache" && method === "GET") {
        return { eligible: false, cached: false, pinned: false, files: 0, bytes: 0 } as any;
      }
      if (path.startsWith("/admin/games/5/events") && method === "GET") {
        return { events: [{ id: 100, level: "error", message: "filtered event", created_at: 1700000000 }] } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const SelectStub = {
      name: "ElSelect",
      props: ["modelValue"],
      emits: ["update:modelValue", "change"],
      template: '<div class="el-select-stub"><slot /></div>',
    };
    const detail = detailData({ events: [event(1, "info")] } as any);
    const wrapper = mount(GameAdminSection, {
      props: { id: 5, detail },
      global: { ...globalConfig, stubs: { ...globalConfig.stubs, ElSelect: SelectStub } },
    });
    await flushPromises();
    // Initial load requests each resource exactly once despite onMounted hooks.
    expect(calls.filter((c) => c === "GET /admin/games/5/access")).toHaveLength(1);
    expect(calls.filter((c) => c === "GET /admin/games/5/compat")).toHaveLength(1);
    expect(calls.filter((c) => c === "GET /admin/games/5/sources")).toHaveLength(1);
    expect(calls.filter((c) => c === "GET /admin/games/5/primary-cache")).toHaveLength(1);

    // Make unsaved access edits and change diagnostic level/filter.
    const accessRadios = wrapper.findAll(".access-card .el-radio-button input");
    await accessRadios[1].setValue(true);
    await flushPromises();
    const eventSelect = wrapper.findAllComponents({ name: "ElSelect" }).find((c: any) => c.element.closest(".events-tools"));
    expect(eventSelect).toBeTruthy();
    eventSelect!.vm.$emit("update:modelValue", "error");
    eventSelect!.vm.$emit("change", "error");
    await flushPromises();
    expect(wrapper.text()).toContain("filtered event");
    expect(wrapper.text()).not.toContain("event 1");

    // Parent refresh produces a new detail object for the same game.
    await wrapper.setProps({
      detail: detailData({ events: [event(999, "warn")], description: "refreshed" } as any),
    });
    await flushPromises();
    // Local selections and diagnostics stay; dirty access is not reloaded.
    const radiosAfter = wrapper.findAll(".access-card .el-radio-button input");
    expect((radiosAfter[1].element as HTMLInputElement).checked).toBe(true);
    expect(wrapper.text()).toContain("filtered event");
    expect(wrapper.text()).not.toContain("event 999");
    expect(calls.filter((c) => c === "GET /admin/games/5/access")).toHaveLength(1);
    expect(calls.filter((c) => c === "GET /admin/games/5/compat")).toHaveLength(1);
    expect(calls.filter((c) => c === "GET /admin/games/5/events?limit=20&level=error")).toHaveLength(1);
  });

  it("handles compat/access/events load errors and cancelled confirmations", async () => {
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    vi.spyOn(ElMessageBox, "confirm").mockRejectedValue("cancel" as any);
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return baseInfo as any;
      if (path === "/admin/games/5/upload-s3" && method === "GET") return { job: null } as any;
      if (path === "/admin/games/5/pack" && method === "GET") return { job: null } as any;
      if (path === "/admin/games/5/compat" && method === "GET") throw new Error("compat down");
      if (path === "/admin/games/5/access" && method === "GET") throw new Error("access down");
      if (path === "/admin/users" || path === "/admin/groups") return { users: [], groups: [] } as any;
      if (path.startsWith("/admin/games/5/events") && method === "GET") throw new Error("events down");
      throw new Error("unexpected " + method + " " + path);
    });
    const detail = detailData({ events: [event(1, "info")] } as any);
    const wrapper = mount(GameAdminSection, { props: { id: 5, detail }, global: globalConfig });
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("compat down");
    expect(errorToast).toHaveBeenCalledWith("access down");

    // Clear events cancelled.
    await wrapper
      .findAll("button")
      .find((b) => b.text().trim() === "清空")!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("event 1");

    // Refresh events error.
    await wrapper
      .findAll(".events-tools button")
      .find((b) => b.text().includes("刷新"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("events down");
  });

  it("loads event pages, filters by level query and handles load-more", async () => {
    vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    const firstPage = Array.from({ length: 20 }, (_, i) => event(40 - i, i % 2 ? "warn" : "error"));
    const secondPage = Array.from({ length: 15 }, (_, i) => event(20 - i, "info"));
    const requested: string[] = [];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return baseInfo as any;
      if (path === "/admin/games/5/upload-s3" && method === "GET") return { job: null } as any;
      if (path === "/admin/games/5/pack" && method === "GET") return { job: null } as any;
      if (path === "/admin/games/5/compat" && method === "GET") {
        return { missing_modules: [], runtime_config: {}, has_embedded_cheat: false } as any;
      }
      if (path === "/admin/games/5/access" && method === "GET") {
        return { access_mode: "public", user_ids: [], group_ids: [] } as any;
      }
      if (path === "/admin/users") return { users: [] } as any;
      if (path === "/admin/groups") return { groups: [] } as any;
      if (path.startsWith("/admin/games/5/events") && method === "GET") {
        requested.push(path);
        if (path.includes("before_id=21")) return { events: secondPage } as any;
        return { events: firstPage } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const detail = detailData({ events: firstPage } as any);
    const wrapper = mount(GameAdminSection, { props: { id: 5, detail }, global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("暂未发现缺失模块");
    expect(wrapper.text()).toContain("加载更多");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("加载更多"))!
      .trigger("click");
    await flushPromises();
    expect(requested[0]).toBe("/admin/games/5/events?limit=20&before_id=21");
    expect(wrapper.text()).toContain("event 20");
    expect(wrapper.text()).toContain("event 6");
    expect(wrapper.text()).not.toContain("event 5");
    expect(wrapper.text()).not.toContain("加载更多");

    // Refresh replaces the list.
    await wrapper
      .findAll(".events-tools button")
      .find((b) => b.text().includes("刷新"))!
      .trigger("click");
    await flushPromises();
    expect(requested[1]).toBe("/admin/games/5/events?limit=20");
  });

  it("runs pack and S3 upload jobs, polls to completion and cancels", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const infoToast = vi.spyOn(ElMessage, "info").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    const intervals: Array<() => void> = [];
    vi.spyOn(window, "setInterval").mockImplementation(((fn: any) => {
      intervals.push(fn);
      return intervals.length as any;
    }) as any);
    vi.spyOn(window, "clearInterval").mockImplementation(() => {});
    let currentPackJob: PackJob | null = null;
    let currentUploadJob: S3UploadJob | null = null;
    const nextPack: PackJob = packJob({ status: "done", stored_bytes: 2048, finished_at: 1700000010 });
    const nextUpload: S3UploadJob = uploadJob({ status: "verifying" });
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return baseInfo as any;
      if (path === "/admin/games/5/compat" && method === "GET") {
        return { missing_modules: [], runtime_config: {}, has_embedded_cheat: false } as any;
      }
      if (path === "/admin/games/5/access" && method === "GET") {
        return { access_mode: "public", user_ids: [], group_ids: [] } as any;
      }
      if (path === "/admin/users") return { users: [] } as any;
      if (path === "/admin/groups") return { groups: [] } as any;
      if (path === "/admin/games/5/pack" && method === "GET") return { job: currentPackJob } as any;
      if (path === "/admin/games/5/upload-s3" && method === "GET") return { job: currentUploadJob } as any;
      if (path === "/admin/games/5/pack" && method === "POST") {
        currentPackJob = packJob({ status: "running" });
        return { job: currentPackJob } as any;
      }
      if (path === "/admin/games/5/pack" && method === "DELETE") {
        return { job: packJob({ status: "canceled" }) } as any;
      }
      if (path === "/admin/games/5/upload-s3" && method === "POST") {
        currentUploadJob = uploadJob({ status: "running" });
        return { job: currentUploadJob } as any;
      }
      if (path === "/admin/games/5/upload-s3" && method === "DELETE") {
        return { job: uploadJob({ status: "canceled" }) } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const detail = detailData();
    const wrapper = mount(GameAdminSection, { props: { id: 5, detail }, global: globalConfig });
    await flushPromises();

    // Start pack, then poll to completion.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("转换为压缩包"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/5/pack", {
      method: "POST",
      body: { compress: "auto", chunk_kb: 0, level: 0, dict_level: 0, max_compress_mb: 0 },
    });
    expect(wrapper.text()).toContain("转换为压缩包 · 打包中");
    expect(wrapper.text()).toContain("/games/example.rmopk");
    expect(wrapper.text()).toContain("已处理 1 个文件");
    currentPackJob = nextPack;
    intervals[intervals.length - 1]();
    await flushPromises();
    expect(success).toHaveBeenCalledWith("已转换为压缩包");
    expect(wrapper.text()).toContain("转换为压缩包 · 已完成");
    expect(wrapper.text()).toContain("包体 2.0 KB");
    expect(wrapper.emitted("changed")).toHaveLength(1);

    // Pack start failure leaves the completed job intact and button usable.
    mockedApi.mockRejectedValueOnce(new Error("pack start failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("转换为压缩包"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("pack start failed");

    // Start pack again and cancel it.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("转换为压缩包"))!
      .trigger("click");
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("取消任务"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/5/pack", { method: "DELETE" });
    expect(infoToast).toHaveBeenCalledWith("打包任务已取消");

    mockedApi.mockRejectedValueOnce(new Error("pack cancel failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("取消任务"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("pack cancel failed");

    // Start upload, poll verifying then done.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("上传到对象存储"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/5/upload-s3", { method: "POST" });
    expect(wrapper.text()).toContain("对象存储上传 · 上传中");
    expect(wrapper.text()).toContain("s3://bucket/prefix/example");
    expect(wrapper.text()).toContain("新上传 1，跳过 0");
    currentUploadJob = nextUpload;
    intervals[intervals.length - 1]();
    await flushPromises();
    expect(wrapper.text()).toContain("对象存储上传 · 校验中");
    expect(wrapper.text()).toContain("正在核对上传文件数量、大小和核心文件");
    currentUploadJob = uploadJob({ status: "done" });
    intervals[intervals.length - 1]();
    await flushPromises();
    expect(success).toHaveBeenCalledWith("已上传并切换到对象存储");
    expect(wrapper.text()).toContain("对象存储上传 · 已完成");
    expect(wrapper.emitted("changed")).toHaveLength(2);

    // Upload start failure leaves the completed job intact.
    mockedApi.mockRejectedValueOnce(new Error("upload start failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("上传到对象存储"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("upload start failed");

    // Start upload again and cancel.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("上传到对象存储"))!
      .trigger("click");
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("取消上传任务"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/5/upload-s3", { method: "DELETE" });
    expect(infoToast).toHaveBeenCalledWith("上传任务已取消");

    mockedApi.mockRejectedValueOnce(new Error("upload cancel failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("取消上传任务"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("upload cancel failed");

    // Poll failure marks the job failed.
    currentUploadJob = uploadJob({ status: "failed", error: "s3 broke" });
    intervals[intervals.length - 1]();
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("s3 broke");
    wrapper.unmount();
  });

  it("regenerates an existing pack from a selected storage source", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    const intervals: Array<() => void> = [];
    vi.spyOn(window, "setInterval").mockImplementation(((fn: any) => {
      intervals.push(fn);
      return intervals.length as any;
    }) as any);
    vi.spyOn(window, "clearInterval").mockImplementation(() => {});
    let currentPackJob: PackJob | null = null;
    let postedBody: any = null;
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return baseInfo as any;
      if (path === "/admin/games/5/pack" && method === "GET") return { job: currentPackJob } as any;
      if (path === "/admin/games/5/pack" && method === "POST") {
        postedBody = opts.body;
        currentPackJob = packJob({ status: "running", rebuild: true });
        return { job: currentPackJob } as any;
      }
      if (path === "/admin/games/5/sources" && method === "GET") {
        return {
          sources: [
            {
              id: 11,
              game_id: 5,
              label: "",
              storage_kind: "pack",
              root_path: "/data/example.rmopk",
              web_root: "/data/example.rmopk/www",
              active: true,
              created_at: 1,
              updated_at: 1,
            },
            {
              id: 12,
              game_id: 5,
              label: "原始目录",
              storage_kind: "local",
              root_path: "/games/example",
              web_root: "/games/example/www",
              active: false,
              created_at: 1,
              updated_at: 1,
            },
          ],
        } as any;
      }
      if (path === "/admin/games/5/upload-s3" && method === "GET") return { job: null } as any;
      if (path === "/admin/games/5/compat" && method === "GET") {
        return { missing_modules: [], runtime_config: {}, has_embedded_cheat: false } as any;
      }
      if (path === "/admin/games/5/access" && method === "GET") {
        return { access_mode: "public", user_ids: [], group_ids: [] } as any;
      }
      if (path === "/admin/users") return { users: [] } as any;
      if (path === "/admin/groups") return { groups: [] } as any;
      throw new Error("unexpected " + method + " " + path);
    });
    const detail = detailData({}, { storage_kind: "pack", root_path: "/data/example.rmopk", web_root: "/data/example.rmopk/www" });
    const wrapper = mount(GameAdminSection, { props: { id: 5, detail }, global: globalConfig });
    await flushPromises();

    expect(wrapper.text()).toContain("重新打包来源");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("重新生成压缩包"))!
      .trigger("click");
    await flushPromises();
    expect(String(confirm.mock.calls.at(-1)![0])).toContain("/games/example");
    expect(String(confirm.mock.calls.at(-1)![1])).toBe("重新生成压缩包");
    expect(confirm.mock.calls.at(-1)![2]).toMatchObject({ confirmButtonText: "开始重新生成" });
    expect(postedBody).toEqual({ compress: "auto", chunk_kb: 0, level: 0, dict_level: 0, max_compress_mb: 0, source_id: 12 });
    expect(wrapper.text()).toContain("重新生成压缩包 · 打包中");

    currentPackJob = packJob({ status: "done", rebuild: true, stored_bytes: 2048, finished_at: 1700000010 });
    intervals[intervals.length - 1]();
    await flushPromises();
    expect(success).toHaveBeenCalledWith("压缩包已重新生成");
    expect(wrapper.emitted("changed")).toHaveLength(1);
    wrapper.unmount();
  });

  it("renders storage variants, confirm messages and hides for non-admin", async () => {
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockRejectedValue("cancel" as any);
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return baseInfo as any;
      if (path.endsWith("/upload-s3") && method === "GET") return { job: null } as any;
      if (path.endsWith("/pack") && method === "GET") return { job: null } as any;
      if (path.endsWith("/compat") && method === "GET") {
        return { missing_modules: [], runtime_config: {}, has_embedded_cheat: false } as any;
      }
      if (path.endsWith("/access") && method === "GET") {
        return { access_mode: "public", user_ids: [], group_ids: [] } as any;
      }
      if (path === "/admin/users") return { users: [] } as any;
      if (path === "/admin/groups") return { groups: [] } as any;
      throw new Error("unexpected " + method + " " + path);
    });

    const variants: Array<{ name: string; detail: GameDetail; expect: string[]; absent?: string[] }> = [
      {
        name: "s3",
        detail: detailData({}, { storage_kind: "s3", root_path: "s3://bucket/prefix", web_root: "s3://bucket/prefix/www" }),
        expect: ["对象存储", "对象存储地址", "该游戏当前从对象存储读取文件资源"],
        absent: ["上传到对象存储"],
      },
      {
        name: "pack",
        detail: detailData({}, { storage_kind: "pack", root_path: "/data/example.rmopk", web_root: "/data/example.rmopk/www" }),
        expect: ["压缩包", "压缩包路径", "该游戏当前从本地 .rmopk 压缩包读取文件资源"],
        absent: ["转换为压缩包"],
      },
      {
        name: "tar-s3",
        detail: detailData({}, { storage_kind: "tar", root_path: "s3://bucket/prefix/example.tar", web_root: "s3://bucket/prefix/www" }),
        expect: ["TAR 压缩包", "对象存储地址", "从对象存储中的单个压缩包"],
      },
      {
        name: "zip",
        detail: detailData({}, { storage_kind: "zip", root_path: "/data/example.zip", web_root: "/data/example.zip/www" }),
        expect: ["ZIP 压缩包", "压缩包路径", "从本地 .zip / .7z 压缩包读取文件资源"],
      },
      {
        name: "7z",
        detail: detailData({}, { storage_kind: "7z", root_path: "/data/example.7z", web_root: "/data/example.7z/www" }),
        expect: ["7Z 压缩包", "压缩包路径", "从本地 .zip / .7z 压缩包读取文件资源"],
      },
      {
        name: "smb",
        detail: detailData({}, { storage_kind: "local", root_path: "\\\\server\\share\\game", web_root: "\\\\server\\share\\game\\www" }),
        expect: ["SMB 网络共享", "原始目录"],
      },
      {
        name: "remote",
        detail: detailData({}, { storage_kind: "remote", root_path: "remote://1/FixtureGame", web_root: "remote://1/FixtureGame/www" }),
        expect: ["远程存储节点", "远程存储地址", "该游戏当前从远程存储节点读取文件资源"],
        absent: ["上传到对象存储"],
      },
      {
        name: "remote-tar",
        detail: detailData(
          {},
          {
            storage_kind: "tar",
            root_path: "remote://1/archive.tar",
            web_root: "remote://1/archive.tar!/",
          }
        ),
        expect: ["TAR 压缩包", "远程存储地址", "该游戏当前从远程存储节点中的单个压缩包按需读取文件资源"],
        absent: ["上传到对象存储"],
      },
    ];
    for (const v of variants) {
      const wrapper = mount(GameAdminSection, { props: { id: 5, detail: v.detail }, global: globalConfig });
      await flushPromises();
      for (const text of v.expect) expect(wrapper.text()).toContain(text);
      for (const text of v.absent || []) {
        expect(wrapper.findAll("button").some((b) => b.text().includes(text))).toBe(false);
      }
      if (v.name === "s3") {
        await wrapper
          .findAll("button")
          .find((b) => b.text().includes("转换为压缩包"))!
          .trigger("click");
        await flushPromises();
        expect(String(confirm.mock.calls.at(-1)![0])).toContain("对象存储中的游戏目录打包为 .rmopk");
      }
      if (v.name === "tar-s3") {
        await wrapper
          .findAll("button")
          .find((b) => b.text().includes("转换为压缩包"))!
          .trigger("click");
        await flushPromises();
        expect(String(confirm.mock.calls.at(-1)![0])).toContain("对象存储中的 .tar 压缩包重新打包为 .rmopk");
      }
      if (v.name === "zip") {
        await wrapper
          .findAll("button")
          .find((b) => b.text().includes("转换为压缩包"))!
          .trigger("click");
        await flushPromises();
        expect(String(confirm.mock.calls.at(-1)![0])).toContain("本地 .zip / .7z 压缩包重新打包为 .rmopk");
      }
      if (v.name === "remote") {
        const importBtn = wrapper.findAll("button").find((b) => b.text().includes("导入原目录存档"))!;
        expect((importBtn.element as HTMLButtonElement).disabled).toBe(true);
        await wrapper
          .findAll("button")
          .find((b) => b.text().includes("转换为压缩包"))!
          .trigger("click");
        await flushPromises();
        expect(String(confirm.mock.calls.at(-1)![0])).toContain("远程存储节点上的游戏目录打包为 .rmopk");
      }
      if (v.name === "remote-tar") {
        await wrapper
          .findAll("button")
          .find((b) => b.text().includes("转换为压缩包"))!
          .trigger("click");
        await flushPromises();
        expect(String(confirm.mock.calls.at(-1)![0])).toContain("远程存储节点中的 .tar 压缩包重新打包为 .rmopk");
      }
      if (v.name === "pack") {
        await wrapper
          .findAll("button")
          .find((b) => b.text().includes("上传到对象存储"))!
          .trigger("click");
        await flushPromises();
        expect(String(confirm.mock.calls.at(-1)![0])).toContain("s3://bucket/prefix/example.rmopk");
      }
      wrapper.unmount();
    }

    // Not configured notice and disabled upload.
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return { ...baseInfo, s3_configured: false, s3_bucket: "", s3_prefix: "" } as any;
      if (path.endsWith("/upload-s3") && method === "GET") return { job: null } as any;
      if (path.endsWith("/pack") && method === "GET") return { job: null } as any;
      if (path.endsWith("/compat") && method === "GET") {
        return { missing_modules: [], runtime_config: {}, has_embedded_cheat: false } as any;
      }
      if (path.endsWith("/access") && method === "GET") {
        return { access_mode: "public", user_ids: [], group_ids: [] } as any;
      }
      if (path === "/admin/users") return { users: [] } as any;
      if (path === "/admin/groups") return { groups: [] } as any;
      throw new Error("unexpected " + method + " " + path);
    });
    const noS3 = mount(GameAdminSection, { props: { id: 5, detail: detailData() }, global: globalConfig });
    await flushPromises();
    expect(noS3.text()).toContain("对象存储未配置，无法上传或登记 S3 游戏；本地游戏不受影响。");
    const uploadBtn = noS3.findAll("button").find((b) => b.text().includes("上传到对象存储"))!;
    expect((uploadBtn.element as HTMLButtonElement).disabled).toBe(true);
    noS3.unmount();

    // Non-admin renders nothing and makes no admin requests.
    mockedApi.mockClear();
    const hidden = mount(GameAdminSection, {
      props: { id: 5, detail: detailData({ is_admin: false }) },
      global: globalConfig,
    });
    await flushPromises();
    expect(hidden.find(".admin-panel").exists()).toBe(false);
    expect(mockedApi.mock.calls.some(([p]) => String(p).startsWith("/admin/games/5"))).toBe(false);
  });
});
