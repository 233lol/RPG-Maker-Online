import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage, ElMessageBox } from "element-plus";
import AdminUserSavesView from "../../src/views/AdminUserSavesView.vue";
import { api } from "../../src/api";
import { setLocale } from "../../src/i18n";
import type { Revision, SaveMeta, Snapshot } from "../../src/types";

const routerMock = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }));
const routeState = vi.hoisted(() => ({
  params: { id: "7" } as Record<string, string>,
  query: {},
  path: "/admin/users/7/saves",
  name: "admin-user-saves",
}));
vi.mock("vue-router", () => ({
  useRouter: () => routerMock,
  useRoute: () => routeState,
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
    ElSelect: { template: "<div><slot /></div>" },
    ElOption: true,
  },
};

function msg() {
  return { close: () => {} } as any;
}

function save(overrides: Partial<SaveMeta> = {}): SaveMeta {
  return {
    id: 11,
    name: "file1.rpgsave",
    size: 2048,
    sha256: "a",
    version: 3,
    deleted: false,
    created_at: 1700000000,
    updated_at: 1700000100,
    ...overrides,
  };
}

function snapshot(overrides: Partial<Snapshot> = {}): Snapshot {
  return {
    id: 21,
    name: "Snap A",
    note: "before boss",
    file_count: 2,
    total_size: 2048,
    auto: false,
    locked: false,
    created_at: 1700000200,
    ...overrides,
  };
}

function revision(overrides: Partial<Revision> = {}): Revision {
  return {
    id: 1,
    version: 1,
    size: 1024,
    sha256: "r",
    reason: "game",
    created_at: 1700000000,
    ...overrides,
  };
}

const adminUser = {
  id: 7,
  username: "player1",
  role: "user",
  disabled: false,
  quota_bytes: 1024 * 1024,
  created_at: 1700000000,
};

const adminGames = [
  {
    id: 1,
    name: "No Saves",
    engine: "mv",
    enabled: true,
    has_icon: false,
    save_count: 0,
    save_bytes: 0,
    playtime_seconds: 0,
    last_played_at: null,
  },
  {
    id: 2,
    name: "With Saves",
    engine: "mz",
    enabled: true,
    has_icon: true,
    save_count: 2,
    save_bytes: 3000,
    playtime_seconds: 125,
    last_played_at: 1700000000,
  },
];

function detailData(overrides: Record<string, any> = {}) {
  return {
    user: adminUser,
    game: { id: 2, key: "with-saves", name: "With Saves", engine: "mz" },
    saves: [
      save({
        id: 11,
        name: "file1.rpgsave",
        kind: "slot",
        slot: 1,
        playtime: "2:05",
        location: "Cave",
        characters: ["Alice", "Bob"],
      }),
      save({ id: 12, name: "deleted.rpgsave", deleted: true, size: 100, version: 1, kind: "autosave" }),
      save({ id: 13, name: "config.rpgsave", size: 256, version: 1, kind: "config" }),
    ],
    snapshots: [
      snapshot({ id: 21, name: "Snap A", note: "before boss" }),
      snapshot({ id: 22, name: "Locked Snap", auto: true, locked: true, note: "" }),
    ],
    snapshot_limit: 20,
    auto_snapshot_max_bytes: 4 * 1024 * 1024,
    history_file_max_bytes: 1024 * 1024,
    history_keep: 10,
    max_save_bytes: 10 * 1024 * 1024,
    save_count: 2,
    save_bytes: 3000,
    playtime_seconds: 125,
    last_played_at: 1700000000,
    ...overrides,
  };
}

const revisions = [
  revision({ id: 3, version: 3, reason: "game", size: 2048 }),
  revision({ id: 2, version: 2, reason: "import", size: 1500 }),
  revision({ id: 1, version: 1, reason: "snapshot", size: 1000 }),
];

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
  routerMock.push.mockReset();
  routerMock.replace.mockReset();
  routeState.params = { id: "7" };
  vi.restoreAllMocks();
});

describe("AdminUserSavesView", () => {
  it("renders user saves, history, revisions and snapshots with management actions", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    let detail = detailData();
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/users/7/games" && method === "GET") return { user: adminUser, games: adminGames } as any;
      if (path.startsWith("/admin/users/7/games/2/saves?") && method === "GET") return detail as any;
      if (path === "/admin/users/7/games/2/saves/11" && method === "DELETE") {
        detail = { ...detail, saves: detail.saves.map((s) => (s.id === 11 ? { ...s, deleted: true } : s)) };
        return { ok: true } as any;
      }
      if (path === "/admin/users/7/games/2/saves/11/revisions" && method === "GET") return { revisions } as any;
      if (path === "/admin/users/7/games/2/saves/11/restore" && method === "POST") return { ok: true } as any;
      if (path === "/admin/users/7/games/2/saves/batch-delete" && method === "POST") return { deleted: ["file1.rpgsave"] } as any;
      if (path === "/admin/users/7/games/2/snapshots/21/restore" && method === "POST") return { ok: true } as any;
      if (path === "/admin/users/7/games/2/snapshots/21" && method === "DELETE") {
        detail = { ...detail, snapshots: detail.snapshots.filter((s) => s.id !== 21) };
        return { ok: true } as any;
      }
      if (path === "/admin/users/7/games/2/snapshots/batch-delete" && method === "POST") {
        return { deleted: [21], locked: [22] } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(AdminUserSavesView, { global: globalConfig });
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/7/games");
    expect(mockedApi).toHaveBeenCalledWith(expect.stringContaining("/admin/users/7/games/2/saves?"));
    expect(wrapper.text()).toContain("用户存档 · player1");
    expect(wrapper.text()).toContain("配额：2.9 KB / 1.00 MB");
    expect(wrapper.text()).toContain("有效云端存档");
    expect(wrapper.text()).toContain("2 分钟");
    expect(wrapper.text()).toContain("With Saves");
    expect(wrapper.text()).toContain("每文件最近 10 个");
    expect(wrapper.text()).toContain("单文件历史版本总大小上限：1.00 MB。");
    expect(wrapper.text()).toContain("自动快照总大小上限：4.00 MB");
    expect(wrapper.text()).toContain("存档槽 1");
    expect(wrapper.text()).toContain("2:05 · Cave · Alice、Bob");
    expect(wrapper.text()).toContain("已删除");
    expect(wrapper.text()).toContain("自动存档");
    expect(wrapper.text()).toContain("配置");
    expect(wrapper.text()).toContain("Snap A");
    expect(wrapper.text()).toContain("before boss");
    expect(wrapper.text()).toContain("已锁定");
    expect(wrapper.text()).toContain("存档快照（2 / 20）");

    // Back button.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("返回用户管理"))!
      .trigger("click");
    expect(routerMock.push).toHaveBeenCalledWith("/admin/users");

    const saveTable = () => wrapper.findAll(".panel-pad .el-table")[0];
    const snapTable = () => wrapper.findAll(".panel-pad .el-table")[1];
    const saveRow = (name: string) =>
      saveTable()
        .findAll(".el-table__row")
        .find((r) => r.text().includes(name))!;
    const snapRow = (name: string) =>
      snapTable()
        .findAll(".el-table__row")
        .find((r) => r.text().includes(name))!;

    // Deleted save has no delete action; disabled download is still present.
    expect(
      saveRow("deleted.rpgsave")
        .findAll("button")
        .some((b) => b.text().trim() === "删除")
    ).toBe(false);
    expect(
      (
        saveRow("deleted.rpgsave")
          .findAll("button")
          .find((b) => b.text().includes("下载"))!.element as HTMLButtonElement
      ).disabled
    ).toBe(true);

    // Delete a save.
    await saveRow("file1.rpgsave")
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/7/games/2/saves/11", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("已删除该用户的存档");
    expect(mockedApi.mock.calls.filter(([p]) => String(p).startsWith("/admin/users/7/games/2/saves?")).length).toBeGreaterThanOrEqual(2);

    // Open history, inspect revisions, restore one.
    await saveRow("file1.rpgsave")
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    const dialogWith = (title: string) => wrapper.findAll(".el-dialog").find((d) => d.text().includes(title))!;
    const historyDialog = () => dialogWith("历史版本 · file1.rpgsave");
    expect(historyDialog().text()).toContain("游戏内保存");
    expect(historyDialog().text()).toContain("管理器导入");
    expect(historyDialog().text()).toContain("快照回滚");
    const revRows = () => historyDialog().findAll(".el-table__row");
    expect(revRows().length).toBe(3);
    await revRows()
      .find((r) => r.text().includes("v2"))!
      .findAll("button")
      .find((b) => b.text().includes("恢复此版本"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/7/games/2/saves/11/restore", {
      method: "POST",
      body: { version: 2 },
    });
    expect(success).toHaveBeenCalledWith("已恢复历史版本");

    // Restore snapshot.
    await snapRow("Snap A")
      .findAll("button")
      .find((b) => b.text().includes("回滚"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/7/games/2/snapshots/21/restore", { method: "POST" });
    expect(success).toHaveBeenCalledWith("已回滚快照");

    // Delete snapshot.
    await snapRow("Snap A")
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/7/games/2/snapshots/21", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("快照已删除");

    // Batch delete saves (deleted rows are ignored in selection).
    const tables = wrapper.findAllComponents({ name: "ElTable" });
    tables[0].vm.$emit("selection-change", [save({ id: 11 }), save({ id: 12, deleted: true })]);
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量删除"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/7/games/2/saves/batch-delete", {
      method: "POST",
      body: { ids: [11] },
    });
    expect(success).toHaveBeenCalledWith("已删除 1 个存档");

    // Batch delete snapshots mentioning locked skips.
    tables[1].vm.$emit("selection-change", [snapshot({ id: 21 }), snapshot({ id: 22, locked: true })]);
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量删除"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/7/games/2/snapshots/batch-delete", {
      method: "POST",
      body: { ids: [21, 22], force: false },
    });
    expect(success).toHaveBeenCalledWith("已删除 1 个快照，跳过 1 个已锁定快照");

    // Cancelled confirmations do not call the API.
    confirm.mockRejectedValueOnce("cancel" as any);
    await snapRow("Locked Snap")
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    confirm.mockRejectedValueOnce("cancel" as any);
    await saveRow("config.rpgsave")
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi.mock.calls.some(([p, o]) => p === "/admin/users/7/games/2/snapshots/22" && o?.method === "DELETE")).toBe(false);

    // Error paths: history load/restore, snapshot restore/delete, save delete.
    mockedApi.mockRejectedValueOnce(new Error("history failed"));
    await saveRow("config.rpgsave")
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("history failed");

    mockedApi.mockResolvedValueOnce({ revisions } as never);
    await saveRow("config.rpgsave")
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    mockedApi.mockRejectedValueOnce(new Error("restore rev failed"));
    await dialogWith("历史版本 · config.rpgsave")
      .findAll(".el-table__row")
      .find((r) => r.text().includes("v2"))!
      .findAll("button")
      .find((b) => b.text().includes("恢复此版本"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("restore rev failed");

    mockedApi.mockRejectedValueOnce(new Error("snapshot restore failed"));
    await snapRow("Locked Snap")
      .findAll("button")
      .find((b) => b.text().includes("回滚"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("snapshot restore failed");

    mockedApi.mockRejectedValueOnce(new Error("snapshot delete failed"));
    await snapRow("Locked Snap")
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("snapshot delete failed");

    mockedApi.mockRejectedValueOnce(new Error("save delete failed"));
    await saveRow("config.rpgsave")
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("save delete failed");
  });

  it("handles empty games, load errors and detail errors", async () => {
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    mockedApi.mockRejectedValueOnce(new Error("saves down"));
    const failing = mount(AdminUserSavesView, { global: globalConfig });
    await flushPromises();
    expect(failing.text()).toContain("读取用户存档失败");
    expect(failing.text()).toContain("saves down");
    mockedApi.mockResolvedValueOnce({ user: adminUser, games: [] } as never);
    await failing
      .findAll("button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(failing.text()).toContain("服务器上还没有登记游戏。");

    // Detail API failure surfaces an error message but keeps the page.
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/admin/users/7/games") return { user: adminUser, games: adminGames } as any;
      if (path.startsWith("/admin/users/7/games/2/saves?")) throw new Error("detail broken");
      throw new Error("unexpected " + path);
    });
    const detailFail = mount(AdminUserSavesView, { global: globalConfig });
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("detail broken");
    expect(detailFail.text()).toContain("用户存档 · player1");
  });

  it("ignores stale responses when switching games and retries detail errors inline", async () => {
    vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const game2 = deferred<any>();
    const game1Detail = detailData({
      game: { id: 1, key: "no-saves", name: "No Saves", engine: "mv" },
      saves: [save({ id: 31, name: "fresh-game1.rpgsave" })],
      snapshots: [snapshot({ id: 41, name: "Game1 Snap" })],
    });
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/admin/users/7/games") return { user: adminUser, games: adminGames } as any;
      if (path.startsWith("/admin/users/7/games/2/saves?")) return game2.promise as any;
      if (path.startsWith("/admin/users/7/games/1/saves?")) return game1Detail as any;
      throw new Error("unexpected " + path);
    });
    const SelectStub = {
      name: "ElSelect",
      props: ["modelValue"],
      emits: ["update:modelValue", "change"],
      template: '<div class="game-select-stub"><slot /></div>',
    };
    const wrapper = mount(AdminUserSavesView, {
      global: {
        ...globalConfig,
        stubs: { ...globalConfig.stubs, ElSelect: SelectStub },
      },
    });
    await flushPromises();
    expect(wrapper.text()).toContain("正在读取");
    const select = wrapper.findComponent({ name: "ElSelect" });
    select.vm.$emit("update:modelValue", 1);
    select.vm.$emit("change", 1);
    await flushPromises();
    expect(wrapper.text()).toContain("fresh-game1.rpgsave");
    expect(wrapper.text()).toContain("Game1 Snap");
    game2.resolve(detailData({ saves: [save({ id: 99, name: "stale-game2.rpgsave" })], snapshots: [] }));
    await flushPromises();
    expect(wrapper.text()).not.toContain("stale-game2.rpgsave");
    expect(wrapper.text()).toContain("fresh-game1.rpgsave");

    // Detail failure shows an inline error panel with retry instead of a blank page.
    const retryDetail = deferred<any>();
    let detailCalls = 0;
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/admin/users/7/games") return { user: adminUser, games: adminGames } as any;
      if (path.startsWith("/admin/users/7/games/2/saves?")) {
        detailCalls++;
        if (detailCalls === 1) throw new Error("detail down");
        return retryDetail.promise as any;
      }
      throw new Error("unexpected " + path);
    });
    const failing = mount(AdminUserSavesView, { global: globalConfig });
    await flushPromises();
    expect(failing.text()).toContain("读取存档列表失败");
    expect(failing.text()).toContain("detail down");
    await failing
      .findAll("button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    retryDetail.resolve(detailData({ saves: [save({ id: 77, name: "retried.rpgsave" })] }));
    await flushPromises();
    expect(failing.text()).not.toContain("detail down");
    expect(failing.text()).toContain("retried.rpgsave");
  });

  it("ignores stale history responses and renders history errors with retry", async () => {
    vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const slowHistory = deferred<any>();
    const gameHistory = deferred<any>();
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/admin/users/7/games") return { user: adminUser, games: adminGames } as any;
      if (path.startsWith("/admin/users/7/games/2/saves?")) return detailData() as any;
      if (path === "/admin/users/7/games/2/saves/11/revisions") return slowHistory.promise as any;
      if (path === "/admin/users/7/games/2/saves/13/revisions") return gameHistory.promise as any;
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(AdminUserSavesView, { global: globalConfig });
    await flushPromises();
    const table = wrapper.findAll(".panel-pad .el-table")[0];
    const row = (name: string) => table.findAll(".el-table__row").find((r) => r.text().includes(name))!;
    await row("file1.rpgsave")
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await row("config.rpgsave")
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    gameHistory.resolve({ revisions: [revision({ version: 9, reason: "restore" })] });
    await flushPromises();
    const dialog = () => wrapper.findAll(".el-dialog").find((d) => d.text().includes("历史版本 · config.rpgsave"))!;
    expect(dialog().text()).toContain("v9");
    slowHistory.resolve({ revisions: [revision({ version: 1, reason: "game" })] });
    await flushPromises();
    expect(dialog().text()).toContain("v9");
    expect(dialog().text()).not.toContain("v1");

    // History load error shows inline error and retry succeeds.
    mockedApi.mockRejectedValueOnce(new Error("history down"));
    await row("file1.rpgsave")
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("history down");
    mockedApi.mockResolvedValueOnce({ revisions: [revision({ version: 5, reason: "snapshot" })] } as never);
    await wrapper
      .findAll(".history-error button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("v5");
  });

  it("handles batch delete failures and empty batch selection", async () => {
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/admin/users/7/games") return { user: adminUser, games: adminGames } as any;
      if (path.startsWith("/admin/users/7/games/2/saves?")) return detailData() as any;
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(AdminUserSavesView, { global: globalConfig });
    await flushPromises();
    const tables = wrapper.findAllComponents({ name: "ElTable" });
    tables[0].vm.$emit("selection-change", [save({ id: 11 })]);
    await flushPromises();
    mockedApi.mockRejectedValueOnce(new Error("batch saves failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量删除"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("batch saves failed");

    tables[1].vm.$emit("selection-change", [snapshot({ id: 21 })]);
    await flushPromises();
    mockedApi.mockRejectedValueOnce(new Error("batch snapshots failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量删除"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("batch snapshots failed");
  });
});
