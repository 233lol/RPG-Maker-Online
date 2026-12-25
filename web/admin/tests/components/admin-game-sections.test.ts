import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage, ElMessageBox } from "element-plus";
import GameSavesSection from "../../src/components/game-detail/GameSavesSection.vue";
import GameSnapshotsSection from "../../src/components/game-detail/GameSnapshotsSection.vue";
import { api } from "../../src/api";
import { setLocale } from "../../src/i18n";
import type { GameDetail, Revision, SaveMeta, Snapshot } from "../../src/types";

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
    id: 1,
    name: "file1.rpgsave",
    size: 2048,
    sha256: "a",
    version: 2,
    deleted: false,
    created_at: 1700000000,
    updated_at: 1700000100,
    ...overrides,
  };
}

function snapshot(overrides: Partial<Snapshot> = {}): Snapshot {
  return {
    id: 10,
    name: "Recent Snapshot",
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

function detailData(overrides: Partial<GameDetail> = {}): GameDetail {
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
      created_at: 1,
      updated_at: 1,
    },
    favorite: false,
    last_played_at: null,
    play_count: 0,
    saves: [],
    snapshots: [],
    snapshot_limit: 20,
    history_keep: 10,
    max_save_bytes: 10 * 1024 * 1024,
    is_admin: false,
    has_icon: false,
    ...overrides,
  } as GameDetail;
}

function captureAnchorClicks() {
  const clicked: string[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    clicked.push(this.getAttribute("href") || "");
  });
  return clicked;
}

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
  vi.restoreAllMocks();
});

describe("GameSavesSection", () => {
  const detail = detailData({
    history_file_max_bytes: 4 * 1024 * 1024,
    saves: [
      save({
        id: 1,
        name: "file1.rpgsave",
        kind: "slot",
        slot: 1,
        playtime: "1:02",
        location: "Forest",
        characters: ["Alice", "Bob"],
        version: 3,
      }),
      save({ id: 2, name: "file2.rpgsave", deleted: true, size: 50, kind: "slot", slot: 2 }),
      save({ id: 3, name: "global.rpgsave", kind: "global", size: 128 }),
    ],
  });

  it("renders saves, downloads, exports, imports and deletes files", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    const clicked = captureAnchorClicks();
    const revisions: Revision[] = [
      revision({ id: 3, version: 3, reason: "game", size: 2048 }),
      revision({ id: 2, version: 2, reason: "restore", size: 1500 }),
      revision({ id: 1, version: 1, reason: "import", size: 1000 }),
    ];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/games/5/saves" && method === "POST") return { imported: [{ name: "a.rpgsave" }], skipped: ["notes.txt"] } as any;
      if (path === "/games/5/saves/1/revisions") return { revisions } as any;
      if (path === "/games/5/saves/1/restore" && method === "POST") return { ok: true } as any;
      if (path === "/games/5/saves/1" && method === "DELETE") return { ok: true } as any;
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(GameSavesSection, {
      props: { id: 5, detail },
      global: globalConfig,
    });
    await flushPromises();
    expect(wrapper.text()).toContain("云端存档");
    expect(wrapper.text()).toContain("槽位 1");
    expect(wrapper.text()).toContain("1:02 · Forest · Alice / Bob");
    expect(wrapper.text()).toContain("已删除");
    expect(wrapper.text()).toContain("全局读档信息");
    expect(wrapper.text()).toContain("单文件历史版本总大小上限：4.00 MB。");
    expect(wrapper.findAll(".el-table__row").length).toBe(3);

    const rows = () => wrapper.findAll(".el-table__row");
    const activeRow = () => rows().find((r) => r.text().includes("file1.rpgsave"))!;
    const deletedRow = () => rows().find((r) => r.text().includes("file2.rpgsave"))!;

    // Download active save; deleted save download is disabled.
    await activeRow()
      .findAll("button")
      .find((b) => b.text().includes("下载"))!
      .trigger("click");
    expect(clicked).toContain("/api/v1/games/5/saves/1/download");
    const deletedDownload = deletedRow()
      .findAll("button")
      .find((b) => b.text().includes("下载"))!;
    expect((deletedDownload.element as HTMLButtonElement).disabled).toBe(true);

    // Export all saves.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("导出全部"))!
      .trigger("click");
    expect(clicked).toContain("/api/v1/games/5/saves/export");

    // Import a mix of files.
    const fileInput = wrapper.find('input[type="file"]');
    const files = [new File(["save"], "a.rpgsave"), new File(["txt"], "notes.txt")];
    Object.defineProperty(fileInput.element, "files", { value: files, configurable: true });
    await fileInput.trigger("change");
    await flushPromises();
    const importCall = mockedApi.mock.calls.find(([p, o]) => p === "/games/5/saves" && o?.method === "POST");
    expect(importCall).toBeTruthy();
    expect((importCall![1]!.body as FormData).getAll("files").length).toBe(2);
    expect(success).toHaveBeenCalledWith("已导入 1 个存档文件，跳过 1 个非存档文件");
    expect(wrapper.emitted("changed")).toHaveLength(1);

    // History dialog and revision actions.
    await activeRow()
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/saves/1/revisions");
    expect(wrapper.text()).toContain("历史版本 · file1.rpgsave");
    expect(wrapper.text()).toContain("游戏内保存");
    expect(wrapper.text()).toContain("历史恢复");
    expect(wrapper.text()).toContain("管理器导入");
    const dialogRows = () => wrapper.findAll(".el-dialog .el-table__row");
    expect(dialogRows().length).toBe(3);
    const firstDialogRow = dialogRows().find((r) => r.text().includes("v3"))!;

    // Download latest revision.
    await firstDialogRow
      .findAll("button")
      .find((b) => b.text().includes("下载"))!
      .trigger("click");
    expect(clicked).toContain("/api/v1/games/5/saves/1/revisions/3/download");

    // Compare latest against the next older revision.
    await firstDialogRow
      .findAll("button")
      .find((b) => b.text().includes("对比"))!
      .trigger("click");
    expect(wrapper.emitted("compare")?.[0]).toEqual([{ title: "file1.rpgsave · v2 → v3", url: "/games/5/saves/1/diff?from=2&to=3" }]);

    // Restore a revision with confirmation.
    const secondDialogRow = dialogRows().find((r) => r.text().includes("v2"))!;
    await secondDialogRow
      .findAll("button")
      .find((b) => b.text().includes("恢复此版本"))!
      .trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/saves/1/restore", {
      method: "POST",
      body: { version: 2 },
    });
    expect(success).toHaveBeenCalledWith("已恢复到 v2");
    expect(wrapper.emitted("changed")).toHaveLength(2);

    // Delete active save.
    await activeRow()
      .findAll("button")
      .find((b) => b.text().includes("删除"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/saves/1", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("已删除存档，历史记录仍保留");
    expect(wrapper.emitted("changed")).toHaveLength(3);

    // Error paths: import, delete, history, restore.
    mockedApi.mockRejectedValueOnce(new Error("import failed"));
    const input2 = wrapper.find('input[type="file"]');
    Object.defineProperty(input2.element, "files", { value: [new File(["x"], "x.rpgsave")], configurable: true });
    await input2.trigger("change");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("import failed");

    mockedApi.mockRejectedValueOnce(new Error("delete failed"));
    await activeRow()
      .findAll("button")
      .find((b) => b.text().includes("删除"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("delete failed");

    mockedApi.mockRejectedValueOnce(new Error("no history"));
    await activeRow()
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("no history");

    mockedApi.mockResolvedValueOnce({ revisions } as never);
    await activeRow()
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    mockedApi.mockRejectedValueOnce(new Error("restore failed"));
    const restoreRow = wrapper.findAll(".el-dialog .el-table__row").find((r) => r.text().includes("v2"))!;
    await restoreRow
      .findAll("button")
      .find((b) => b.text().includes("恢复此版本"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("restore failed");
  });

  it("ignores stale history responses and resets state when the game changes", async () => {
    vi.spyOn(ElMessage, "error").mockImplementation(msg);
    let resolveFirst!: (value: any) => void;
    const firstHistory = new Promise<any>((r) => {
      resolveFirst = r;
    });
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/games/5/saves/1/revisions") return firstHistory as any;
      if (path === "/games/5/saves/3/revisions") return { revisions: [revision({ version: 4, reason: "restore", size: 512 })] } as any;
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(GameSavesSection, {
      props: { id: 5, detail },
      global: globalConfig,
    });
    await flushPromises();
    const row = (name: string) =>
      wrapper
        .findAll(".el-table__row")
        .find((r) => r.text().includes(name))!;
    await row("file1.rpgsave")
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await row("global.rpgsave")
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("v4");
    resolveFirst({ revisions: [revision({ version: 1, reason: "game", size: 100 })] });
    await flushPromises();
    expect(wrapper.find(".el-dialog").text()).toContain("global.rpgsave");
    expect(wrapper.find(".el-dialog").text()).toContain("v4");

    // Switching props resets the open history dialog and selections.
    await wrapper.setProps({
      id: 6,
      detail: detailData({ game: { id: 6, key: "other", name: "Other", engine: "mv" }, saves: [save({ id: 1, name: "other.rpgsave" })] }),
    });
    await flushPromises();
    const dialogAfter = wrapper.find(".el-dialog");
    if (dialogAfter.exists()) {
      expect(dialogAfter.text()).not.toContain("global.rpgsave");
      expect(dialogAfter.text()).not.toContain("v4");
    }

    // History failure renders an inline error with retry rather than an empty state.
    mockedApi.mockRejectedValueOnce(new Error("history failed"));
    const otherRow = wrapper
      .findAll(".el-table__row")
      .find((r) => r.text().includes("other.rpgsave"))!;
    await otherRow
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.find(".history-error").text()).toContain("history failed");
    expect(wrapper.find(".el-dialog").text()).not.toContain("暂无历史版本");
    mockedApi.mockResolvedValueOnce({ revisions: [revision({ version: 7, reason: "snapshot", size: 256 })] } as never);
    await wrapper.find(".history-error button").trigger("click");
    await flushPromises();
    expect(wrapper.find(".history-error").exists()).toBe(false);
    expect(wrapper.find(".el-dialog").text()).toContain("v7");
  });

  it("shows empty state and handles empty history and unreadable files", async () => {
    vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const wrapper = mount(GameSavesSection, {
      props: { id: 5, detail: detailData({ saves: [] }) },
      global: globalConfig,
    });
    expect(wrapper.text()).toContain("还没有云端存档");
    const exportAll = wrapper.findAll("button").find((b) => b.text().includes("导出全部"))!;
    expect((exportAll.element as HTMLButtonElement).disabled).toBe(true);

    // Selecting files is a no-op when empty.
    const input = wrapper.find('input[type="file"]');
    Object.defineProperty(input.element, "files", { value: [], configurable: true });
    await input.trigger("change");
    expect(mockedApi).not.toHaveBeenCalled();

    // History with no revisions.
    mockedApi.mockResolvedValue({ revisions: [] } as never);
    const withSave = mount(GameSavesSection, {
      props: { id: 5, detail: detailData({ saves: [save({ id: 4, name: "only.rpgsave" })] }) },
      global: globalConfig,
    });
    await flushPromises();
    await withSave
      .findAll("button")
      .find((b) => b.text().includes("历史"))!
      .trigger("click");
    await flushPromises();
    expect(withSave.text()).toContain("暂无历史版本");

    // Import error with default message.
    mockedApi.mockRejectedValueOnce({});
    const input2 = withSave.find('input[type="file"]');
    Object.defineProperty(input2.element, "files", { value: [new File(["x"], "x.rpgsave")], configurable: true });
    await input2.trigger("change");
    await flushPromises();
    expect(ElMessage.error).toHaveBeenCalledWith("导入失败");
  });
});

describe("GameSnapshotsSection", () => {
  const snaps = [
    snapshot({ id: 10, name: "Recent Snapshot", auto: true, note: "before boss", created_at: 1700000200 }),
    snapshot({ id: 9, name: "Older Snapshot", locked: true, note: "", created_at: 1700000100, file_count: 1, total_size: 512 }),
  ];
  const detail = detailData({
    auto_snapshot_max_bytes: 8 * 1024 * 1024,
    saves: [save({ id: 1 }), save({ id: 2, deleted: true })],
    snapshots: snaps,
  });

  it("creates, compares, edits, locks, restores, downloads, imports and deletes snapshots", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    const clicked = captureAnchorClicks();
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/games/5/snapshots" && method === "POST") return { snapshot: snapshot({ id: 11 }) } as any;
      if (path === "/games/5/snapshots/10" && method === "PATCH") return { ok: true } as any;
      if (path === "/games/5/snapshots/9" && method === "PATCH") return { ok: true } as any;
      if (path === "/games/5/snapshots/10/restore" && method === "POST") {
        return { restored: ["file1.rpgsave", "global.rpgsave"], removed: ["extra.rpgsave"] } as any;
      }
      if (path === "/games/5/snapshots/9?force=1" && method === "DELETE") return { ok: true } as any;
      if (path === "/games/5/snapshots/10" && method === "DELETE") return { ok: true } as any;
      if (path === "/games/5/snapshots/import" && method === "POST") return { snapshot: { name: "Imported Snap" } } as any;
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(GameSnapshotsSection, {
      props: { id: 5, detail },
      global: globalConfig,
    });
    await flushPromises();
    expect(wrapper.text()).toContain("存档快照");
    expect(wrapper.text()).toContain("自动快照总大小上限：8.00 MB");
    expect(wrapper.text()).toContain("Recent Snapshot");
    expect(wrapper.text()).toContain("自动");
    expect(wrapper.text()).toContain("已锁定");
    expect(wrapper.text()).toContain("before boss");
    expect(wrapper.findAll(".el-table__row").length).toBe(2);

    const rows = () => wrapper.findAll(".el-table__row");
    const recentRow = () => rows().find((r) => r.text().includes("Recent Snapshot"))!;
    const olderRow = () => rows().find((r) => r.text().includes("Older Snapshot"))!;

    // Top compare button uses the first two snapshots.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("对比快照"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("选择两个快照");
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().includes("开始对比"))!
      .trigger("click");
    expect(wrapper.emitted("compare")?.[0]).toEqual([
      { title: "Older Snapshot → Recent Snapshot", url: "/games/5/snapshots/diff?from=9&to=10" },
    ]);

    // Per-row compare opens with the adjacent snapshot.
    await recentRow()
      .findAll("button")
      .find((b) => b.text().includes("对比"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.findAll(".el-dialog").length).toBeGreaterThan(0);
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().trim() === "取消")
      .trigger("click");

    // Create snapshot dialog.
    await wrapper
      .findAll("button")
      .find((b) => b.text().trim() === "创建快照")!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("创建存档快照");
    const nameInput = wrapper.find('.el-dialog input[maxlength="120"]');
    await nameInput.setValue("Checkpoint");
    await wrapper.find(".el-dialog textarea").setValue("Before final dungeon");
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().trim() === "创建快照")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/snapshots", {
      method: "POST",
      body: { name: "Checkpoint", note: "Before final dungeon" },
    });
    expect(success).toHaveBeenCalledWith("快照已创建");
    expect(wrapper.emitted("changed")).toHaveLength(1);

    // Edit snapshot name and validation.
    await recentRow()
      .findAll("button")
      .find((b) => b.text().includes("编辑"))!
      .trigger("click");
    await flushPromises();
    const editInput = wrapper.find('.el-dialog input[maxlength="120"]');
    await editInput.setValue("");
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().trim() === "保存")!
      .trigger("click");
    expect(warning).toHaveBeenCalledWith("请输入快照名称");
    await editInput.setValue("Renamed Snapshot");
    await wrapper.find(".el-dialog textarea").setValue("Updated note");
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().trim() === "保存")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/snapshots/10", {
      method: "PATCH",
      body: { name: "Renamed Snapshot", note: "Updated note", locked: false },
    });
    expect(success).toHaveBeenCalledWith("快照已更新");
    expect(wrapper.emitted("changed")).toHaveLength(2);

    // Lock toggle (older snapshot is locked => unlocking).
    await olderRow()
      .findAll("button")
      .find((b) => b.text().trim() === "解锁")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/snapshots/9", { method: "PATCH", body: { locked: false } });
    expect(success).toHaveBeenCalledWith("已解锁快照");
    expect(wrapper.emitted("changed")).toHaveLength(3);

    await recentRow()
      .findAll("button")
      .find((b) => b.text().trim() === "锁定")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/snapshots/10", { method: "PATCH", body: { locked: true } });
    expect(success).toHaveBeenCalledWith("已锁定快照");

    // Download snapshot.
    await recentRow()
      .findAll("button")
      .find((b) => b.text().includes("下载"))!
      .trigger("click");
    expect(clicked).toContain("/api/v1/games/5/snapshots/10/download");

    // Restore snapshot with removed files summary.
    await recentRow()
      .findAll("button")
      .find((b) => b.text().trim() === "回滚")!
      .trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/snapshots/10/restore", { method: "POST" });
    expect(success).toHaveBeenCalledWith("已回滚快照：恢复 2 个文件，移除 1 个快照之后新增的文件");
    expect(wrapper.emitted("changed")).toHaveLength(5);

    // Delete locked snapshot uses force=1.
    await olderRow()
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/snapshots/9?force=1", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("快照已删除");
    expect(wrapper.emitted("changed")).toHaveLength(6);

    // Delete normal snapshot.
    await recentRow()
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/snapshots/10", { method: "DELETE" });

    // Import snapshot zip.
    const importInput = wrapper.find('input[type="file"]');
    const zip = new File(["zip"], "snap.zip", { type: "application/zip" });
    Object.defineProperty(importInput.element, "files", { value: [zip], configurable: true });
    await importInput.trigger("change");
    await flushPromises();
    const importCall = mockedApi.mock.calls.find(([p, o]) => p === "/games/5/snapshots/import" && o?.method === "POST");
    expect(importCall).toBeTruthy();
    expect((importCall![1]!.body as FormData).get("file")).toBeTruthy();
    expect(success).toHaveBeenCalledWith("已导入快照：Imported Snap");

    // Error paths: restore, delete, edit, import.
    mockedApi.mockRejectedValueOnce(new Error("restore failed"));
    await recentRow()
      .findAll("button")
      .find((b) => b.text().trim() === "回滚")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("restore failed");

    mockedApi.mockRejectedValueOnce(new Error("delete failed"));
    await olderRow()
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("delete failed");

    mockedApi.mockRejectedValueOnce(new Error("edit failed"));
    await recentRow()
      .findAll("button")
      .find((b) => b.text().includes("编辑"))!
      .trigger("click");
    await flushPromises();
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().trim() === "保存")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("edit failed");

    mockedApi.mockRejectedValueOnce(new Error("import failed"));
    const importInput2 = wrapper.find('input[type="file"]');
    Object.defineProperty(importInput2.element, "files", { value: [zip], configurable: true });
    await importInput2.trigger("change");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("import failed");
  });

  it("renders the empty snapshot state and disables creation without active saves", async () => {
    const wrapper = mount(GameSnapshotsSection, {
      props: { id: 5, detail: detailData({ saves: [], snapshots: [] }) },
      global: globalConfig,
    });
    expect(wrapper.text()).toContain("还没有存档快照");
    const create = wrapper.findAll("button").find((b) => b.text().trim() === "创建快照")!;
    expect((create.element as HTMLButtonElement).disabled).toBe(true);
    expect(wrapper.findAll("button").some((b) => b.text().includes("对比快照"))).toBe(false);

    // Empty snapshot import is a no-op.
    const input = wrapper.find('input[type="file"]');
    Object.defineProperty(input.element, "files", { value: [], configurable: true });
    await input.trigger("change");
    expect(mockedApi).not.toHaveBeenCalled();
  });

  it("shows restore summary without removed files", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    mockedApi.mockResolvedValue({ restored: ["one"], removed: [] } as never);
    const wrapper = mount(GameSnapshotsSection, {
      props: { id: 5, detail: detailData({ saves: [save()], snapshots: [snapshot()] }) },
      global: globalConfig,
    });
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().trim() === "回滚")!
      .trigger("click");
    await flushPromises();
    expect(success).toHaveBeenCalledWith("已回滚快照：恢复 1 个文件");
  });
});

describe("Game sections batch operations", () => {
  it("exports and batch deletes selected saves with confirmation and errors", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    const clicked = captureAnchorClicks();
    const active = save({ id: 1, name: "file1.rpgsave" });
    const deleted = save({ id: 2, name: "file2.rpgsave", deleted: true });
    mockedApi.mockResolvedValue({ deleted: ["file1.rpgsave"], skipped: [] } as never);
    const wrapper = mount(GameSavesSection, {
      props: { id: 5, detail: detailData({ saves: [active, deleted] }) },
      global: globalConfig,
    });
    await flushPromises();
    const table = wrapper.findComponent({ name: "ElTable" });
    table.vm.$emit("selection-change", [active, deleted]);
    await flushPromises();
    expect(wrapper.text()).toContain("导出所选 (1)");
    expect(wrapper.text()).toContain("删除所选 (1)");

    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("导出所选"))!
      .trigger("click");
    expect(clicked).toContain("/api/v1/games/5/saves/export?ids=1");

    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除所选"))!
      .trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/saves/batch-delete", {
      method: "POST",
      body: { ids: [1] },
    });
    expect(success).toHaveBeenCalledWith("已删除 1 个存档");
    expect(wrapper.emitted("changed")).toHaveLength(1);

    // Selecting only deleted files hides the batch actions.
    table.vm.$emit("selection-change", [deleted]);
    await flushPromises();
    expect(wrapper.findAll("button").some((b) => b.text().includes("删除所选"))).toBe(false);

    // Error and cancelled paths.
    table.vm.$emit("selection-change", [active]);
    await flushPromises();
    mockedApi.mockRejectedValueOnce(new Error("batch failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除所选"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("batch failed");

    const callsBefore = mockedApi.mock.calls.length;
    confirm.mockRejectedValueOnce("cancel" as any);
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除所选"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi.mock.calls.length).toBe(callsBefore);
  });

  it("batch deletes selected snapshots with locked warnings and errors", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    const unlocked = snapshot({ id: 10, name: "Recent Snapshot", locked: false });
    const locked = snapshot({ id: 9, name: "Older Snapshot", locked: true });
    mockedApi.mockResolvedValueOnce({ deleted: [10], locked: [9] } as never).mockResolvedValueOnce({ deleted: [10], locked: [] } as never);
    const wrapper = mount(GameSnapshotsSection, {
      props: { id: 5, detail: detailData({ saves: [save()], snapshots: [unlocked, locked] }) },
      global: globalConfig,
    });
    await flushPromises();
    const table = wrapper.findComponent({ name: "ElTable" });
    table.vm.$emit("selection-change", [unlocked, locked]);
    await flushPromises();
    expect(wrapper.text()).toContain("删除所选 (2)");

    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除所选"))!
      .trigger("click");
    await flushPromises();
    expect(String(confirm.mock.calls[0][0])).toContain("选中的快照中有 1 个已锁定");
    expect(mockedApi).toHaveBeenCalledWith("/games/5/snapshots/batch-delete", {
      method: "POST",
      body: { ids: [10, 9], force: false },
    });
    expect(warning).toHaveBeenCalledWith("已删除 1 个快照，跳过 1 个已锁定快照");
    expect(wrapper.emitted("changed")).toHaveLength(1);
    expect(wrapper.findAll("button").some((b) => b.text().includes("删除所选"))).toBe(false);

    table.vm.$emit("selection-change", [unlocked]);
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除所选"))!
      .trigger("click");
    await flushPromises();
    expect(success).toHaveBeenCalledWith("已删除 1 个快照");
    expect(wrapper.emitted("changed")).toHaveLength(2);

    table.vm.$emit("selection-change", [unlocked]);
    await flushPromises();
    mockedApi.mockRejectedValueOnce(new Error("batch failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除所选"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("batch failed");

    const callsBefore = mockedApi.mock.calls.length;
    confirm.mockRejectedValueOnce("cancel" as any);
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除所选"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi.mock.calls.length).toBe(callsBefore);
  });
});
