import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage, ElMessageBox } from "element-plus";
import AdminGamesView from "../../src/views/AdminGamesView.vue";
import { api } from "../../src/api";
import { setLocale } from "../../src/i18n";
import { sha256Blob } from "../../src/sha256";
import type { AdminInfo, Candidate, GameSummary } from "../../src/types";

const routerMock = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }));
const routeState = vi.hoisted(() => ({ params: {}, query: {}, path: "/admin/games", name: "admin-games" }));
vi.mock("vue-router", () => ({
  useRouter: () => routerMock,
  useRoute: () => routeState,
  RouterLink: { template: "<a><slot /></a>" },
}));
vi.mock("../../src/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../src/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("../../src/sha256", () => ({
  sha256Blob: vi.fn(async () => "deadbeef"),
}));
const mockedApi = vi.mocked(api);
const mockedSha = vi.mocked(sha256Blob);

const globalConfig = {
  plugins: [ElementPlus],
  stubs: {
    teleport: true,
    transition: false,
    RouterLink: { template: "<a><slot /></a>" },
    ElSelect: { template: "<div><slot /></div>" },
    ElOption: true,
    ElDropdown: {
      name: "ElDropdown",
      emits: ["command"],
      template: '<div class="el-dropdown-stub"><slot /><slot name="dropdown" /></div>',
    },
    ElDropdownMenu: { template: '<div class="el-dropdown-menu-stub"><slot /></div>' },
    ElDropdownItem: { props: ["command"], template: '<div class="el-dropdown-item-stub"><slot /></div>' },
  },
};

function msg() {
  return { close: () => {} } as any;
}

function game(overrides: Partial<GameSummary> = {}): GameSummary {
  return {
    id: 1,
    key: "alpha",
    name: "Alpha",
    engine: "mv",
    title: "",
    version: "1.0",
    description: "",
    tags: "",
    enabled: true,
    access_mode: "public",
    storage_kind: "local",
    smb: false,
    has_icon: false,
    favorite: false,
    last_played_at: null,
    play_count: 0,
    playtime_seconds: 0,
    save_count: 1,
    save_bytes: 100,
    ...overrides,
  };
}

// Emulates the server-side admin game query enough for the access filter used
// by the component tests (search/sort/pagination are covered by Go tests).
function adminQuery(path: string, games: GameSummary[]) {
  const url = new URL(path, "http://localhost");
  const access = url.searchParams.get("access") || "all";
  const q = (url.searchParams.get("q") || "").toLowerCase();
  const filtered = games.filter((g) => {
    if (access !== "all" && (g.access_mode || "public") !== access) return false;
    if (!q) return true;
    return [g.name, g.title, g.tags, g.developer || "", g.publisher || "", g.key].join("\n").toLowerCase().includes(q);
  });
  const restricted = games.filter((g) => g.access_mode === "restricted").length;
  const tags = [...new Set(games.flatMap((g) => (g.tags || "").split(/[,\s]+/).filter(Boolean)))];
  return {
    games: filtered,
    total: filtered.length,
    total_all: games.length,
    page: 1,
    page_size: 20,
    counts: { all: games.length, public: games.length - restricted, restricted },
    tags,
    sort: "name",
    order: "asc",
    query: q,
    has_filter: !!q,
  };
}

function scanJob(candidates: Candidate[], missing: any[] = []) {
  return {
    job: {
      id: "scan1",
      status: "done",
      candidates,
      missing,
      scanned: 1,
      found: candidates.length,
      started_at: 0,
      finished_at: 1,
    },
  };
}

function candidate(overrides: Partial<Candidate> = {}): Candidate {
  return {
    path: "/games/alpha",
    name: "Alpha",
    engine: "mv",
    web_root: "/games/alpha/www",
    title: "",
    version: "1.0",
    icon_path: "",
    has_icon: false,
    already: false,
    directory: "alpha",
    storage_kind: "local",
    ...overrides,
  };
}

function info(overrides: Partial<AdminInfo> = {}): AdminInfo {
  return {
    library_roots: ["/games"],
    s3_configured: false,
    s3_bucket: "",
    s3_prefix: "",
    game_routing: "host",
    game_domain: "localhost",
    game_path_prefix: "/play",
    max_save_mb: 50,
    max_archive_upload_mb: 100,
    ...overrides,
  } as AdminInfo;
}

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
  mockedSha.mockClear();
  routerMock.push.mockReset();
  vi.restoreAllMocks();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("AdminGamesView", () => {
  it("lists games, filters by access, and runs per-game actions", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    let games = [
      game({ id: 1, key: "alpha", name: "Alpha", storage_kind: "local" }),
      game({ id: 2, key: "beta", name: "Beta", engine: "mz", enabled: false, access_mode: "restricted", storage_kind: "s3" }),
      game({ id: 3, key: "pack", name: "Pack Game", storage_kind: "pack", access_mode: "public" }),
    ];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return info() as any;
      if (path === "/admin/storage-backends") return { backends: [], primary_backend_id: 0 } as any;
      if (path.startsWith("/admin/games/query")) return adminQuery(path, games) as any;
      if (path === "/games/1" && method === "PATCH") {
        games = games.map((g) => (g.id === 1 ? { ...g, ...opts.body } : g));
        return { ok: true } as any;
      }
      if (path === "/admin/games/1/access" && method === "PUT") {
        games = games.map((g) => (g.id === 1 ? { ...g, access_mode: opts.body.access_mode } : g));
        return { access_mode: opts.body.access_mode } as any;
      }
      if (path === "/admin/games/2/access" && method === "PUT") {
        games = games.map((g) => (g.id === 2 ? { ...g, access_mode: opts.body.access_mode } : g));
        return { access_mode: opts.body.access_mode } as any;
      }
      if (path === "/admin/games/1/refresh" && method === "POST") return { ok: true } as any;
      if (path === "/admin/games/1" && method === "DELETE") {
        games = games.filter((g) => g.id !== 1);
        return { ok: true } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(AdminGamesView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("游戏管理");
    expect(wrapper.text()).toContain("扫描并登记游戏");
    expect(wrapper.text()).toContain("已配置根目录");
    expect(wrapper.text()).toContain("/games");
    expect(wrapper.text()).toContain("当前游戏路由：");
    expect(wrapper.text()).toContain(".localhost");
    expect(wrapper.text()).toContain("单存档上限：50 MB");
    expect(wrapper.text()).toContain("Alpha");
    expect(wrapper.text()).toContain("Beta");
    expect(wrapper.text()).toContain("Pack Game");
    expect(wrapper.text()).toContain("压缩包");
    expect(wrapper.text()).toContain("S3");
    expect(wrapper.text()).toContain("指定玩家");
    expect(wrapper.text()).toContain("1 个 · 100 B");

    const tables = () => wrapper.findAll(".games-panel .el-table");
    const gameRows = () => wrapper.findAll(".games-panel .el-table__row");
    const rowFor = (name: string) => gameRows().find((r) => r.text().includes(name))!;

    // Access filter shows only restricted games.
    const filterRadios = wrapper.findAll(".games-head-actions .el-radio-button input");
    await filterRadios[2].setValue(true);
    await flushPromises();
    expect(gameRows().length).toBe(1);
    expect(gameRows()[0].text()).toContain("Beta");
    await filterRadios[0].setValue(true);
    await flushPromises();
    expect(gameRows().length).toBe(3);

    // Toggle enabled switch.
    await rowFor("Alpha").find(".el-switch").trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/1", { method: "PATCH", body: { enabled: false } });
    expect(success).toHaveBeenCalledWith("已停用");

    // Toggle access to restricted.
    await rowFor("Alpha")
      .findAll("button")
      .find((b) => b.text().includes("设为受限"))!
      .trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/1/access", {
      method: "PUT",
      body: { access_mode: "restricted", user_ids: [], group_ids: [] },
    });
    expect(success).toHaveBeenCalledWith("已将访问权限设为指定玩家");
    expect(rowFor("Alpha").text()).toContain("设为公开");

    // Toggle restricted Beta back to public.
    await rowFor("Beta")
      .findAll("button")
      .find((b) => b.text().includes("设为公开"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/2/access", {
      method: "PUT",
      body: { access_mode: "public", user_ids: [], group_ids: [] },
    });
    expect(success).toHaveBeenCalledWith("已将访问权限设为所有玩家");

    // Refresh metadata.
    await rowFor("Alpha")
      .findAll("button")
      .find((b) => b.text().includes("刷新信息"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/1/refresh", { method: "POST" });
    expect(success).toHaveBeenCalledWith("已重新读取游戏元数据");

    // Detail navigation.
    await rowFor("Alpha")
      .findAll("button")
      .find((b) => b.text().includes("详情"))!
      .trigger("click");
    expect(routerMock.push).toHaveBeenCalledWith("/games/1");

    // Remove with confirmation dialog.
    const removeDialog = () => wrapper.findAll(".el-dialog").find((d) => d.text().includes("移除游戏登记"))!;
    await rowFor("Alpha")
      .findAll("button")
      .find((b) => b.text().trim() === "移除")!
      .trigger("click");
    await flushPromises();
    await removeDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "移入回收站")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/1", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("已移入回收站");
    expect(gameRows().every((r) => !r.text().includes("Alpha"))).toBe(true);

    // Cancelled remove dialog does not call API.
    await rowFor("Beta")
      .findAll("button")
      .find((b) => b.text().trim() === "移除")!
      .trigger("click");
    await flushPromises();
    await removeDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "取消")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).not.toHaveBeenCalledWith("/admin/games/2", { method: "DELETE" });

    // Failure paths.
    mockedApi.mockRejectedValueOnce(new Error("toggle failed"));
    await rowFor("Beta").find(".el-switch").trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("toggle failed");

    mockedApi.mockRejectedValueOnce(new Error("access failed"));
    await rowFor("Pack Game")
      .findAll("button")
      .find((b) => b.text().includes("设为受限"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("access failed");

    mockedApi.mockRejectedValueOnce(new Error("refresh failed"));
    await rowFor("Beta")
      .findAll("button")
      .find((b) => b.text().includes("刷新信息"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("refresh failed");

    mockedApi.mockRejectedValueOnce(new Error("remove failed"));
    await rowFor("Pack Game")
      .findAll("button")
      .find((b) => b.text().trim() === "移除")!
      .trigger("click");
    await flushPromises();
    await removeDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "移入回收站")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("remove failed");
    expect(tables().length).toBeGreaterThan(0);

    // Refresh button reloads games.
    const before = mockedApi.mock.calls.filter(([p]) => p.startsWith("/admin/games/query")).length;
    await wrapper
      .findAll("button")
      .find((b) => b.text().trim() === "刷新")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi.mock.calls.filter(([p]) => p.startsWith("/admin/games/query")).length).toBe(before + 1);
  }, 15000);

  it("scans local/SMB/S3 sources, selects candidates and registers games", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    let games = [game({ id: 1, key: "alpha", name: "Alpha" })];
    let candidates: Candidate[] = [
      candidate({ path: "/games/alpha", name: "Alpha", already: true }),
      candidate({ path: "/games/new", name: "New Game", engine: "mz", directory: "new", version: "2.0" }),
      candidate({ path: "//nas/share/game", name: "NAS Game", directory: "game" }),
    ];
    let lastScanBody: any = null;
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return info() as any;
      if (path.startsWith("/admin/games/query")) return adminQuery(path, games) as any;
      if (path === "/admin/scan/jobs" && method === "POST") {
        lastScanBody = opts.body;
        return scanJob(candidates) as any;
      }
      if (path === "/admin/games" && method === "POST") {
        games = [...games, game({ id: 2, key: "new", name: "New Game", engine: "mz" })];
        return {
          added: [{ name: "New Game" }],
          skipped: ["/games/skip"],
          failed: [{ path: "/games/bad", error: "boom" }],
        } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(AdminGamesView, { global: globalConfig });
    await flushPromises();
    const scanInput = () => wrapper.find(".scan-row input");

    // Empty path warning.
    await scanInput().setValue("");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("扫描目录"))!
      .trigger("click");
    expect(warning).toHaveBeenCalledWith("请输入服务器上的游戏目录路径");
    expect(mockedApi.mock.calls.some(([p, o]) => p === "/admin/scan/jobs" && o?.method === "POST")).toBe(false);

    // Clicking a configured root triggers scan immediately.
    await wrapper
      .findAll(".root-chip")
      .find((c) => c.text().includes("/games"))!
      .trigger("click");
    await flushPromises();
    expect(lastScanBody).toEqual({ source: "local", path: "/games" });
    expect(success).toHaveBeenCalledWith("找到 3 个游戏，其中 2 个可以登记");
    expect(wrapper.text()).toContain("扫描结果");
    expect(wrapper.text()).toContain("New Game");
    expect(wrapper.text()).toContain("已登记");
    expect(wrapper.text()).toContain("可添加");
    expect(wrapper.text()).toContain("SMB");
    const candTable = () => wrapper.findAll(".candidates-panel .el-table")[0];
    expect(candTable().findAll(".el-table__row").length).toBe(3);
    expect(wrapper.text()).toContain("登记所选（2）");

    // Toggle selection off and on.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("取消全选"))!
      .trigger("click");
    expect(wrapper.text()).toContain("登记所选（0）");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("全选可添加"))!
      .trigger("click");
    expect(wrapper.text()).toContain("登记所选（2）");

    // Register selected with mixed result note.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("登记所选"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games", {
      method: "POST",
      body: { paths: ["/games/new", "//nas/share/game"] },
    });
    expect(success).toHaveBeenCalledWith("已登记 1 个游戏");
    expect(wrapper.text()).toContain("成功登记 1 个，跳过已登记 1 个，失败 1 个。失败示例：/games/bad（boom）");
    // Re-scan after registering keeps the previous note.
    expect(mockedApi.mock.calls.filter(([p, o]) => p === "/admin/scan/jobs" && o?.method === "POST").length).toBe(2);

    // Empty scan result warning and empty state.
    candidates = [];
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("扫描目录"))!
      .trigger("click");
    await flushPromises();
    expect(warning).toHaveBeenCalledWith("该目录下没有检测到 RPG Maker MV / MZ 游戏");
    expect(wrapper.text()).toContain("没有检测到 RPG Maker MV / MZ 游戏");

    // SMB source placeholder and scan body.
    const sourceRadios = wrapper.findAll(".scan-source-row .el-radio-button input");
    await sourceRadios[1].setValue(true);
    await flushPromises();
    expect(wrapper.find(".scan-row input").attributes("placeholder")).toContain("SMB 共享路径");
    expect(wrapper.text()).toContain("SMB 共享由操作系统挂载和认证");
    await wrapper.find(".scan-row input").setValue("\\\\server\\share");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("扫描共享"))!
      .trigger("click");
    await flushPromises();
    expect(lastScanBody).toEqual({ source: "smb", path: "\\\\server\\share" });

    // S3 source is disabled when not configured.
    await sourceRadios[2].setValue(true);
    await flushPromises();
    expect(wrapper.text()).toContain("对象存储未配置");
    const scanS3 = () => wrapper.findAll("button").find((b) => b.text().includes("扫描对象存储"))!;
    expect((scanS3().element as HTMLButtonElement).disabled).toBe(true);

    // Scan failures.
    mockedApi.mockRejectedValueOnce(new Error("scan boom"));
    await sourceRadios[0].setValue(true);
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("扫描目录"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("scan boom");
  });

  it("scans an S3 prefix, shows S3 candidates and source notes", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      if (path === "/admin/info") {
        return info({ s3_configured: true, s3_bucket: "game-bucket", s3_prefix: "prefix" }) as any;
      }
      if (path.startsWith("/admin/games/query")) return adminQuery(path, []) as any;
      if (path === "/admin/scan/jobs" && opts?.method === "POST") {
        if (opts.body.prefix === "empty") return scanJob([]) as any;
        return scanJob([
          candidate({ path: "s3://game-bucket/prefix/a", name: "S3 Game", engine: "mz", already: false, storage_kind: "s3" }),
        ]) as any;
      }
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(AdminGamesView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("还没有登记任何游戏");
    const sourceRadios = wrapper.findAll(".scan-source-row .el-radio-button input");
    await sourceRadios[2].setValue(true);
    await flushPromises();
    expect(wrapper.text()).toContain("扫描对象存储");
    expect(wrapper.text()).toContain("game-bucket");
    expect(wrapper.text()).toContain("前缀范围");
    expect(wrapper.text()).toContain("prefix");
    const input = wrapper.find(".scan-row input");
    expect(input.attributes("placeholder")).toContain("rmo/games");
    // Configured prefix is prefilled.
    expect((input.element as HTMLInputElement).value).toBe("prefix");
    await input.setValue("other");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("扫描对象存储"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/scan/jobs", { method: "POST", body: { source: "s3", prefix: "other" } });
    expect(success).toHaveBeenCalledWith("找到 1 个游戏，其中 1 个可以登记");
    expect(wrapper.text()).toContain("对象路径");
    expect(wrapper.text()).toContain("S3");
    expect(wrapper.text()).toContain("S3 Game");
    await input.setValue("empty");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("扫描对象存储"))!
      .trigger("click");
    await flushPromises();
    expect(warning).toHaveBeenCalledWith("该前缀下没有检测到 RPG Maker MV / MZ 游戏");
  });

  it("supports batch edit, restore backup and archive validation", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    vi.spyOn(window, "setTimeout").mockReturnValue(0 as any);
    const games = [game({ id: 1, name: "Alpha" }), game({ id: 2, name: "Beta" })];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/info") return info() as any;
      if (path.startsWith("/admin/games/query")) return adminQuery(path, games) as any;
      if (path === "/admin/games/batch" && method === "POST") return { updated: 2 } as any;
      if (path === "/admin/restore" && method === "POST") return { ok: true } as any;
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(AdminGamesView, { global: globalConfig });
    await flushPromises();

    // Batch edit via table selection.
    const table = wrapper.findComponent({ name: "ElTable" });
    table.vm.$emit("selection-change", games);
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量操作"))!
      .trigger("click");
    await flushPromises();
    const dialogWith = (title: string) => wrapper.findAll(".el-dialog").find((d) => d.text().includes(title))!;
    const batch = () => dialogWith("批量编辑游戏");
    await batch()
      .findAll("button")
      .find((b) => b.text().trim() === "应用修改")!
      .trigger("click");
    expect(warning).toHaveBeenCalledWith("没有需要修改的内容");
    const radioGroups = batch().findAll(".el-radio-group");
    await radioGroups[0].findAll("input")[2].setValue(true);
    const tagInputs = batch().findAll('input[placeholder*="用逗号"]');
    await tagInputs[0].setValue("newtag");
    await tagInputs[1].setValue("oldtag");
    await batch().find(".el-checkbox input").setValue(true);
    await batch()
      .findAll("button")
      .find((b) => b.text().trim() === "应用修改")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/batch", {
      method: "POST",
      body: { ids: [1, 2], enabled: false, tags_add: "newtag", tags_remove: "oldtag", clear_tags: true },
    });
    expect(success).toHaveBeenCalledWith("已更新 2 个游戏");

    // Restore database backup with confirmation.
    const restoreInput = wrapper.find('input[type="file"][accept*=".db"]');
    const dbFile = new File(["db"], "backup.db");
    Object.defineProperty(restoreInput.element, "files", { value: [dbFile], configurable: true });
    await restoreInput.trigger("change");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/admin/restore", {
      method: "POST",
      body: dbFile,
      headers: { "Content-Type": "application/octet-stream" },
    });
    expect(success).toHaveBeenCalledWith("数据库已恢复，请重新登录");

    // Restore cancelled or fails.
    confirm.mockRejectedValueOnce("cancel" as any);
    const restoreInput2 = wrapper.find('input[type="file"][accept*=".db"]');
    Object.defineProperty(restoreInput2.element, "files", { value: [dbFile], configurable: true });
    await restoreInput2.trigger("change");
    await flushPromises();
    confirm.mockResolvedValueOnce("ok" as any);
    mockedApi.mockRejectedValueOnce(new Error("restore failed"));
    const restoreInput3 = wrapper.find('input[type="file"][accept*=".db"]');
    Object.defineProperty(restoreInput3.element, "files", { value: [dbFile], configurable: true });
    await restoreInput3.trigger("change");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("restore failed");

    // Archive too large is rejected before hashing.
    const archiveInput = wrapper.find('input[type="file"][accept*=".zip"]');
    const huge = new File(["x"], "huge.zip");
    Object.defineProperty(huge, "size", { value: 200 * 1024 * 1024, configurable: true });
    Object.defineProperty(archiveInput.element, "files", { value: [huge], configurable: true });
    await archiveInput.trigger("change");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("上传文件过大");
    expect(wrapper.text()).toContain("huge.zip");
    expect(wrapper.text()).toContain("上传文件过大");
    expect(mockedSha).not.toHaveBeenCalled();
    await wrapper
      .findAll("button")
      .find((b) => b.text().trim() === "关闭")!
      .trigger("click");
    expect(wrapper.text()).not.toContain("huge.zip");

    // Empty archive selection is ignored.
    const emptyInput = wrapper.find('input[type="file"][accept*=".zip"]');
    Object.defineProperty(emptyInput.element, "files", { value: [], configurable: true });
    await emptyInput.trigger("change");
    expect(mockedSha).not.toHaveBeenCalled();

    // Backup actions are grouped in the data menu.
    const dataMenuButton = wrapper.find(".data-menu-btn");
    expect(dataMenuButton.exists()).toBe(true);
    expect(dataMenuButton.text()).toContain("数据与备份");
    expect(wrapper.find(".el-dropdown-stub").text()).toContain("下载数据库备份");
    expect(wrapper.text()).toContain("上传压缩包创建游戏");
  });

  it("uploads a game archive in resumable chunks and polls conversion", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const intervalCb = { fn: null as null | (() => void) };
    vi.spyOn(window, "setInterval").mockImplementation(((fn: any) => {
      intervalCb.fn = fn;
      return 42 as any;
    }) as any);
    vi.spyOn(window, "clearInterval").mockImplementation(() => {});
    let pollCount = 0;
    const games: GameSummary[] = [];
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/admin/info") return info() as any;
      if (path.startsWith("/admin/games/query")) return adminQuery(path, games) as any;
      if (path === "/admin/games/upload/job1") {
        pollCount++;
        if (pollCount === 1)
          return { job: { id: "job1", filename: "game.zip", status: "converting", processed_files: 1, processed_bytes: 10 } } as any;
        return { job: { id: "job1", filename: "game.zip", status: "done", game_name: "Uploaded Game" } } as any;
      }
      throw new Error("unexpected " + path);
    });
    const xhrs: FakeXHR[] = [];
    class FakeXHR {
      static sendImpl?: (xhr: FakeXHR) => void;
      method = "";
      url = "";
      headers: Record<string, string> = {};
      body: any = null;
      status = 0;
      responseText = "";
      upload: { onprogress?: (ev: any) => void } = {};
      onload: (() => void) | null = null;
      onerror: (() => void) | null = null;
      constructor() {
        xhrs.push(this);
      }
      open(method: string, url: string) {
        this.method = method;
        this.url = url;
      }
      setRequestHeader(key: string, value: string) {
        this.headers[key] = value;
      }
      send(body: any) {
        this.body = body;
        queueMicrotask(() => {
          if (this.method === "POST" && this.url.endsWith("/upload/init")) {
            this.status = 200;
            this.responseText = JSON.stringify({ upload: { id: "sess1", received: 0, size: 10 } });
          } else if (this.method === "PUT" && this.url.includes("/sessions/sess1")) {
            this.upload.onprogress?.({ lengthComputable: true, loaded: 10, total: 10 });
            this.status = 200;
            this.responseText = JSON.stringify({ upload: { id: "sess1", received: 10, size: 10 } });
          } else if (this.method === "POST" && this.url.endsWith("/complete")) {
            this.status = 200;
            this.responseText = JSON.stringify({ job: { id: "job1", filename: "game.zip", status: "converting" } });
          } else {
            this.status = 404;
            this.responseText = JSON.stringify({ error: "not found" });
          }
          this.onload?.();
        });
      }
    }
    vi.stubGlobal("XMLHttpRequest", FakeXHR as any);
    const wrapper = mount(AdminGamesView, { global: globalConfig });
    await flushPromises();
    const archiveInput = wrapper.find('input[type="file"][accept*=".zip"]');
    const file = new File(["0123456789"], "game.zip", { type: "application/zip" });
    Object.defineProperty(file, "size", { value: 10, configurable: true });
    Object.defineProperty(archiveInput.element, "files", { value: [file], configurable: true });
    await archiveInput.trigger("change");
    await flushPromises();
    expect(mockedSha).toHaveBeenCalledWith(file);
    expect(xhrs.length).toBe(3);
    expect(xhrs[0].method).toBe("POST");
    expect(xhrs[0].url).toBe("/api/v1/admin/games/upload/init");
    expect(JSON.parse(xhrs[0].body)).toMatchObject({ filename: "game.zip", size: 10, sha256: "deadbeef" });
    expect(xhrs[1].method).toBe("PUT");
    expect(xhrs[1].headers["X-RMO-Offset"]).toBe("0");
    expect(xhrs[2].method).toBe("POST");
    expect(xhrs[2].url).toBe("/api/v1/admin/games/upload/sessions/sess1/complete");
    expect(wrapper.text()).toContain("game.zip");
    expect(wrapper.text()).toContain("正在转换");
    expect(intervalCb.fn).toBeTruthy();
    // Invoke the poll callback to finish conversion.
    intervalCb.fn!();
    await flushPromises();
    expect(success).toHaveBeenCalledWith("已上传并创建游戏：Uploaded Game");
    expect(wrapper.text()).toContain("已完成");
    await wrapper
      .findAll("button")
      .find((b) => b.text().trim() === "关闭")!
      .trigger("click");
    expect(wrapper.text()).not.toContain("game.zip");

    // Network failure during init shows an error.
    class FailingXHR extends FakeXHR {
      send() {
        queueMicrotask(() => this.onerror?.());
      }
    }
    vi.stubGlobal("XMLHttpRequest", FailingXHR as any);
    const archiveInput2 = wrapper.find('input[type="file"][accept*=".zip"]');
    const file2 = new File(["0123456789"], "game2.zip", { type: "application/zip" });
    Object.defineProperty(file2, "size", { value: 10, configurable: true });
    Object.defineProperty(archiveInput2.element, "files", { value: [file2], configurable: true });
    await archiveInput2.trigger("change");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("无法连接服务器，请检查网络或服务是否运行");
    expect(wrapper.text()).toContain("game2.zip");
  });

  it("polls background scan jobs and reports missing registered games", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const games = [game({ id: 1, name: "Alpha" })];
    let polls = 0;
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      if (path === "/admin/info") return info() as any;
      if (path === "/admin/storage-backends") return { backends: [], primary_backend_id: 0 } as any;
      if (path.startsWith("/admin/games/query")) return adminQuery(path, games) as any;
      if (path === "/admin/scan/jobs" && opts?.method === "POST") {
        return {
          job: {
            id: "job1",
            status: "running",
            scanned: 2,
            found: 0,
            started_at: 0,
            candidates: [],
            missing: [],
          },
        } as any;
      }
      if (path === "/admin/scan/jobs/job1") {
        polls++;
        return scanJob(
          [candidate({ path: "/games/alpha", name: "Alpha", already: true })],
          [{ id: 1, name: "Alpha", key: "alpha", root_path: "/games/alpha" }]
        ) as any;
      }
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(AdminGamesView, { global: globalConfig });
    await flushPromises();
    await wrapper
      .findAll(".root-chip")
      .find((c) => c.text().includes("/games"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("正在扫描");
    expect(wrapper.text()).toContain("已检查 2 项");
    await new Promise((resolve) => setTimeout(resolve, 420));
    await flushPromises();
    expect(polls).toBe(1);
    expect(success).toHaveBeenCalledWith("找到 1 个游戏，其中 0 个可以登记");
    expect(wrapper.text()).toContain("以下 1 个已登记游戏的源在本次扫描范围内未找到");
    expect(wrapper.text()).toContain("Alpha");
    expect(wrapper.text()).toContain("已登记");
  });

  it("shows empty and error states for games list", async () => {
    vi.spyOn(ElMessage, "error").mockImplementation(msg);
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/admin/info") return info() as any;
      if (path.startsWith("/admin/games/query")) throw new Error("games down");
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(AdminGamesView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("读取游戏列表失败");
    expect(wrapper.text()).toContain("games down");

    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/admin/info") throw new Error("info failed");
      if (path.startsWith("/admin/games/query")) return adminQuery(path, []) as any;
      throw new Error("unexpected " + path);
    });
    const empty = mount(AdminGamesView, { global: globalConfig });
    await flushPromises();
    expect(empty.text()).toContain("还没有登记任何游戏");
    expect(ElMessage.error).toHaveBeenCalledWith("info failed");

    // Retry loads games.
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/admin/info") return info() as any;
      if (path.startsWith("/admin/games/query")) return adminQuery(path, [game({ id: 1, name: "Recovered" })]) as any;
      throw new Error("unexpected " + path);
    });
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("Recovered");
  });
});
