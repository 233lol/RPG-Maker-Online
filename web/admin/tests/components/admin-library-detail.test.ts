import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage } from "element-plus";
import LibraryView from "../../src/views/LibraryView.vue";
import GameDetailView from "../../src/views/GameDetailView.vue";
import { auth, api } from "../../src/api";
import { setLocale } from "../../src/i18n";
import type { GameDetail, GameSummary } from "../../src/types";

const routerMock = vi.hoisted(() => ({ replace: vi.fn(), push: vi.fn() }));
const routeState = vi.hoisted(() => ({
  query: {} as Record<string, any>,
  params: {} as Record<string, string>,
  path: "/library",
  name: "library",
}));

vi.mock("vue-router", () => ({
  useRoute: () => routeState,
  useRouter: () => routerMock,
  RouterLink: { props: ["to"], template: '<a class="router-link"><slot /></a>' },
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

function messageMock() {
  return { close: () => {} } as any;
}

function game(overrides: Partial<GameSummary> = {}): GameSummary {
  return {
    id: 1,
    key: "game-one",
    name: "Alpha Quest",
    engine: "mv",
    title: "",
    version: "1.0",
    description: "A fine adventure",
    tags: "rpg,fantasy",
    enabled: true,
    access_mode: "public",
    storage_kind: "local",
    has_icon: false,
    favorite: false,
    last_played_at: null,
    play_count: 0,
    playtime_seconds: 0,
    save_count: 0,
    save_bytes: 0,
    rating_avg: 0,
    rating_count: 0,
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
      version: "2.0",
      description: "Original description",
      tags: "rpg fantasy",
      enabled: true,
      access_mode: "public",
      storage_kind: "local",
      created_at: 1700000000,
      updated_at: 1700000000,
    },
    favorite: false,
    last_played_at: 1700000000,
    play_count: 3,
    playtime_seconds: 3600,
    saves: [{ id: 1, name: "file1.rpgsave", size: 2048, sha256: "a", version: 2, deleted: false, created_at: 1, updated_at: 1 }],
    snapshots: [],
    snapshot_limit: 20,
    history_keep: 10,
    max_save_bytes: 10 * 1024 * 1024,
    is_admin: true,
    has_icon: true,
    custom_cover: true,
    root_exists: true,
    ...overrides,
  } as GameDetail;
}

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
  routerMock.push.mockReset();
  routerMock.replace.mockReset();
  routeState.query = {};
  routeState.params = { id: "5" };
  routeState.path = "/library";
  routeState.name = "library";
  auth.user = { id: 1, username: "admin", role: "admin", disabled: false, created_at: 1 } as any;
  auth.ready = true;
  vi.restoreAllMocks();
});

describe("LibraryView", () => {
  it("renders games, filters by search/collect/played/tag and syncs query", async () => {
    const games = [
      game({
        id: 1,
        name: "Alpha Quest",
        favorite: true,
        last_played_at: 1700000000,
        playtime_seconds: 120,
        save_count: 2,
        save_bytes: 1024,
        rating_avg: 4.5,
        rating_count: 2,
        has_icon: true,
      }),
      game({
        id: 2,
        name: "Beta Story",
        engine: "mz",
        tags: "sci-fi",
        enabled: false,
        description: "",
        last_played_at: null,
        save_count: 0,
      }),
      game({ id: 3, name: "Gamma Tales", favorite: true, tags: "fantasy", last_played_at: 1700005000 }),
    ];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      if (path === "/games") return { games } as any;
      if (path === "/games/1/favorite" && opts?.method === "POST") return { favorite: false } as any;
      if (path === "/games/3/favorite" && opts?.method === "POST") return { favorite: true } as any;
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(LibraryView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("我的游戏库");
    expect(wrapper.text()).toContain("共 3 个游戏");
    expect(wrapper.text()).toContain("2 个收藏");
    expect(wrapper.text()).toContain("2 个玩过");
    expect(wrapper.text()).toContain("原始目录只读挂载");
    expect(wrapper.text()).toContain("Alpha Quest");
    expect(wrapper.text()).toContain("1.0 KB");
    expect(wrapper.text()).toContain("4.5 (2)");
    expect(wrapper.text()).toContain("在浏览器中直接运行，存档自动保存到云端数据库。");
    expect(wrapper.text()).toContain("已停用");
    expect(wrapper.text()).toContain("继续游玩");
    expect(wrapper.findAll(".continue-card").length).toBe(2);
    expect(wrapper.findAll(".game-card").length).toBe(3);

    // Admin can jump to game management.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("管理游戏"))!
      .trigger("click");
    expect(routerMock.push).toHaveBeenCalledWith("/admin/games");

    // Search filters games and updates the route query.
    const input = wrapper.find(".toolbar-search input");
    await input.setValue("Beta");
    await flushPromises();
    expect(wrapper.findAll(".game-card").length).toBe(1);
    expect(wrapper.find(".game-card").text()).toContain("Beta Story");
    expect(routerMock.replace).toHaveBeenCalledWith({ path: "/library", query: { q: "Beta" } });

    // Clearing search and using the favorite filter.
    await input.setValue("");
    await wrapper
      .findAll(".seg button")
      .find((b) => b.text().includes("收藏"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.findAll(".game-card").length).toBe(2);
    expect(wrapper.findAll(".game-card").every((c) => !c.text().includes("Beta Story"))).toBe(true);

    // Played filter narrows to games with last_played_at.
    await wrapper
      .findAll(".seg button")
      .find((b) => b.text().includes("玩过"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.findAll(".game-card").length).toBe(2);
    await wrapper
      .findAll(".seg button")
      .find((b) => b.text().includes("全部"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.findAll(".game-card").length).toBe(3);

    // Tag chips filter and clear.
    const fantasyChip = wrapper.findAll(".filter-chip").find((c) => c.text().includes("fantasy"))!;
    await fantasyChip.trigger("click");
    await flushPromises();
    expect(wrapper.findAll(".game-card").length).toBe(2);
    expect(wrapper.text()).toContain("清除标签");
    await wrapper.find(".filter-clear").trigger("click");
    await flushPromises();
    expect(wrapper.findAll(".game-card").length).toBe(3);

    // Favorite toggle posts and adopts the server value.
    const alphaCard = wrapper.findAll(".game-card").find((c) => c.text().includes("Alpha Quest"))!;
    expect(alphaCard.find(".fav-btn").classes()).toContain("active");
    await alphaCard.find(".fav-btn").trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/1/favorite", { method: "POST" });
    expect(alphaCard.find(".fav-btn").classes()).not.toContain("active");

    // Icon load failure falls back to the monogram.
    const img = wrapper.find(".cover-img");
    expect(img.exists()).toBe(true);
    await img.trigger("error");
    expect(wrapper.find(".cover-img").exists()).toBe(false);
    expect(wrapper.find(".monogram").exists()).toBe(true);
  });

  it("ignores stale library responses and shows refresh errors over cached data", async () => {
    function deferred<T>() {
      let resolve!: (value: T) => void;
      const promise = new Promise<T>((r) => {
        resolve = r;
      });
      return { promise, resolve };
    }
    const stale = deferred<any>();
    const oldGame = game({ id: 1, name: "Cached Game", favorite: true });
    const freshGame = game({ id: 2, name: "Fresh Game" });
    mockedApi
      .mockResolvedValueOnce({ games: [oldGame] } as never)
      .mockImplementationOnce(() => stale.promise as any)
      .mockResolvedValueOnce({ games: [freshGame] } as never);
    const wrapper = mount(LibraryView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("Cached Game");

    // Trigger a pending refresh, then a silent launch refresh that finishes first.
    await wrapper.find('.head-actions button[aria-label="刷新"]').trigger("click");
    await wrapper.find(".launch-form").trigger("submit");
    await new Promise((r) => setTimeout(r, 1450));
    await flushPromises();
    expect(wrapper.text()).toContain("Fresh Game");
    expect(wrapper.text()).not.toContain("Cached Game");

    // The older refresh response must not overwrite the newer result.
    stale.resolve({ games: [oldGame] } as any);
    await flushPromises();
    expect(wrapper.text()).toContain("Fresh Game");
    expect(wrapper.text()).not.toContain("Cached Game");

    // A failed refresh keeps the old grid and shows an inline banner with retry.
    mockedApi.mockRejectedValueOnce(new Error("library refresh down"));
    await wrapper.find('.head-actions button[aria-label="刷新"]').trigger("click");
    await flushPromises();
    expect(wrapper.find(".refresh-error").text()).toContain("刷新失败：library refresh down");
    expect(wrapper.find(".refresh-error").text()).toContain("当前显示上次加载的结果");
    expect(wrapper.find(".state-error").exists()).toBe(false);
    expect(wrapper.text()).toContain("Fresh Game");
    mockedApi.mockResolvedValueOnce({ games: [game({ id: 3, name: "Recovered Game" })] } as never);
    await wrapper
      .findAll(".refresh-error button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.find(".refresh-error").exists()).toBe(false);
    expect(wrapper.text()).toContain("Recovered Game");
    expect(wrapper.text()).not.toContain("Fresh Game");
  });

  it("applies initial query state and sorts games", async () => {
    routeState.query = { filter: "favorite", sort: "name", tag: "fantasy", q: "a" };
    const games = [
      game({ id: 1, name: "Zeta", favorite: true, tags: "fantasy", playtime_seconds: 10 }),
      game({ id: 2, name: "Alpha", favorite: true, tags: "fantasy", playtime_seconds: 999 }),
      game({ id: 3, name: "Beta", favorite: false, tags: "fantasy" }),
    ];
    mockedApi.mockResolvedValue({ games } as never);
    const wrapper = mount(LibraryView, { global: globalConfig });
    await flushPromises();
    const cards = wrapper.findAll(".game-card");
    expect(cards.length).toBe(2);
    expect(cards[0].text()).toContain("Alpha");
    expect(cards[1].text()).toContain("Zeta");
  });

  it("handles favorite errors, no-match reset, empty library and load retry", async () => {
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(messageMock);
    const games = [game({ id: 1, name: "Alpha Quest", favorite: true, has_icon: false })];
    const failFavorite = true;
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      if (path === "/games") return { games } as any;
      if (path === "/games/1/favorite" && opts?.method === "POST") {
        if (failFavorite) throw new Error("favorite failed");
        return { favorite: true } as any;
      }
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(LibraryView, { global: globalConfig });
    await flushPromises();
    await wrapper.find(".fav-btn").trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("favorite failed");
    expect(wrapper.find(".fav-btn").classes()).toContain("active");

    await wrapper.find(".toolbar-search input").setValue("no-such-game");
    await flushPromises();
    expect(wrapper.text()).toContain("没有找到匹配的游戏");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("清除筛选"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.findAll(".game-card").length).toBe(1);

    // Empty library for a regular user.
    auth.user = { id: 2, username: "player", role: "user", disabled: false, created_at: 1 } as any;
    mockedApi.mockResolvedValueOnce({ games: [] } as never);
    const empty = mount(LibraryView, { global: globalConfig });
    await flushPromises();
    expect(empty.text()).toContain("游戏库还是空的");
    expect(empty.text()).toContain("管理员还没有登记游戏");
    expect(empty.text()).not.toContain("管理游戏");

    // Load error with retry.
    mockedApi.mockRejectedValueOnce(new Error("library down"));
    const failing = mount(LibraryView, { global: globalConfig });
    await flushPromises();
    expect(failing.text()).toContain("游戏库加载失败");
    expect(failing.text()).toContain("library down");
    mockedApi.mockResolvedValueOnce({ games: [] } as never);
    await failing
      .findAll("button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(failing.text()).toContain("游戏库还是空的");
  });

  it("shows the admin empty-state shortcut and launch state", async () => {
    mockedApi.mockResolvedValue({ games: [] } as never);
    const emptyAdmin = mount(LibraryView, { global: globalConfig });
    await flushPromises();
    expect(emptyAdmin.text()).toContain("去添加游戏");
    await emptyAdmin
      .findAll("button")
      .find((b) => b.text().includes("去添加游戏"))!
      .trigger("click");
    expect(routerMock.push).toHaveBeenCalledWith("/admin/games");

    // Disabled game cannot be launched; enabled game can be submitted.
    const g = game({ id: 9, name: "Launch Me", enabled: false });
    mockedApi.mockResolvedValueOnce({ games: [g] } as never);
    const wrapper = mount(LibraryView, { global: globalConfig });
    await flushPromises();
    const play = wrapper.find(".card-actions .play-btn");
    expect((play.element as HTMLButtonElement).disabled).toBe(true);
  });
});

describe("GameDetailView", () => {
  function childStub(name: string) {
    return {
      name,
      props: ["id", "detail", "gameId"],
      emits: ["changed", "compare"],
      template: `<div class="${name}-stub" />`,
    };
  }

  const detailGlobal = {
    plugins: [ElementPlus],
    stubs: {
      teleport: true,
      transition: false,
      RouterLink: true,
      ElSelect: { template: "<div><slot /></div>" },
      ElOption: true,
      GameSavesSection: childStub("GameSavesSection"),
      GameSnapshotsSection: childStub("GameSnapshotsSection"),
      GameDetailReviews: childStub("GameDetailReviews"),
      GameAdminSection: childStub("GameAdminSection"),
    },
  };

  it("loads detail, toggles favorite, edits metadata and manages the cover", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(messageMock);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(messageMock);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(messageMock);
    let current = detailData();
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path.startsWith("/games/5?") && method === "GET") return current as any;
      if (path === "/games/5/favorite" && method === "POST") {
        current = { ...current, favorite: true };
        return { favorite: true } as any;
      }
      if (path === "/games/5" && method === "PATCH") {
        current = { ...current, game: { ...current.game, ...(opts.body as any) } };
        return { ok: true } as any;
      }
      if (path === "/admin/games/5/cover" && method === "DELETE") {
        current = { ...current, custom_cover: false };
        return { ok: true } as any;
      }
      if (path === "/admin/games/5/cover" && method === "POST") {
        return { ok: true } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(GameDetailView, { global: detailGlobal });
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith(expect.stringContaining("/games/5?"));
    expect(wrapper.text()).toContain("Example Quest");
    expect(wrapper.findComponent({ name: "GameSavesSection" }).exists()).toBe(true);
    expect(wrapper.findComponent({ name: "GameSnapshotsSection" }).exists()).toBe(true);
    expect(wrapper.findComponent({ name: "GameDetailReviews" }).exists()).toBe(true);
    expect(wrapper.findComponent({ name: "GameAdminSection" }).exists()).toBe(true);

    // Back link.
    await wrapper.find(".back-link").trigger("click");
    expect(routerMock.push).toHaveBeenCalledWith("/library");

    // Favorite toggle.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("收藏"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/favorite", { method: "POST" });
    expect(wrapper.text()).toContain("取消收藏");

    // Open edit dialog and validate empty name.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("编辑信息"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("编辑游戏信息");
    expect(wrapper.text()).toContain("当前使用上传的自定义封面");
    const nameInput = wrapper.find('.el-dialog input[maxlength="120"]');
    expect((nameInput.element as HTMLInputElement).value).toBe("Example Quest");
    await nameInput.setValue("");
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().trim() === "保存")!
      .trigger("click");
    expect(warning).toHaveBeenCalledWith("游戏名称不能为空");

    await nameInput.setValue("Updated Quest");
    const desc = wrapper.find(".el-dialog textarea");
    await desc.setValue("New description");
    const tagsInput = wrapper.find('.el-dialog input[placeholder="例如：RPG 奇幻 剧情"]');
    await tagsInput.setValue("new tag");
    await wrapper.find(".enable-switch .el-switch").trigger("click");
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().trim() === "保存")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5", {
      method: "PATCH",
      body: {
        name: "Updated Quest",
        description: "New description",
        tags: "new tag",
        developer: "",
        publisher: "",
        release_date: "",
        source_url: "",
        enabled: false,
      },
    });
    expect(success).toHaveBeenCalledWith("已保存");
    expect(mockedApi.mock.calls.filter(([p]) => String(p).startsWith("/games/5?")).length).toBeGreaterThanOrEqual(2);

    // Re-open edit dialog to exercise cover upload and removal.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("编辑信息"))!
      .trigger("click");
    await flushPromises();

    // Upload cover via hidden file input.
    const fileInput = wrapper.find('.el-dialog input[type="file"]');
    const file = new File(["png"], "cover.png", { type: "image/png" });
    Object.defineProperty(fileInput.element, "files", { value: [file], configurable: true });
    await fileInput.trigger("change");
    await flushPromises();
    const coverCall = mockedApi.mock.calls.find(([p, o]) => p === "/admin/games/5/cover" && o?.method === "POST");
    expect(coverCall).toBeTruthy();
    expect((coverCall![1]!.body as FormData).get("cover")).toBeTruthy();
    expect(success).toHaveBeenCalledWith("封面已更新");

    // Remove custom cover.
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().includes("移除自定义封面"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/games/5/cover", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("已移除自定义封面");

    // Cover error path.
    mockedApi.mockRejectedValueOnce(new Error("cover upload broken"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("编辑信息"))!
      .trigger("click");
    await flushPromises();
    const input2 = wrapper.find('.el-dialog input[type="file"]');
    Object.defineProperty(input2.element, "files", { value: [file], configurable: true });
    await input2.trigger("change");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("cover upload broken");
  });

  it("shows save diffs from child compare events and handles diff errors", async () => {
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(messageMock);
    const diff = {
      files: [
        {
          name: "file1.rpgsave",
          status: "changed",
          kind: "slot",
          slot: 1,
          size_from: 100,
          size_to: 200,
          from: { playtime: "1:00", location: "Town", characters: ["Alice"] },
          to: { playtime: "2:00", location: "Cave", characters: ["Alice", "Bob"] },
        },
        {
          name: "file2.rpgsave",
          status: "added",
          kind: "slot",
          size_from: 0,
          size_to: 300,
          to: { playtime: "0:10", location: "", characters: [], unparsed: true },
        },
        {
          name: "old.rpgsave",
          status: "removed",
          kind: "other",
          size_from: 50,
          size_to: 0,
          from: { location: "Old Place" },
        },
        {
          name: "same.rpgsave",
          status: "unchanged",
          kind: "config",
          size_from: 12,
          size_to: 12,
          to: { unparsed: true },
        },
      ],
      stats: { added: 1, removed: 1, changed: 1, unchanged: 1 },
    };
    let failDiff = false;
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/games/5?")) return detailData() as any;
      if (path.includes("/diff")) {
        if (failDiff) throw new Error("diff failed");
        return diff as any;
      }
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(GameDetailView, { global: detailGlobal });
    await flushPromises();
    wrapper.findComponent({ name: "GameSavesSection" }).vm.$emit("compare", {
      title: "file1.rpgsave · v1 → v2",
      url: "/games/5/saves/1/diff?from=1&to=2",
    });
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/5/saves/1/diff?from=1&to=2");
    expect(wrapper.text()).toContain("存档对比");
    expect(wrapper.text()).toContain("file1.rpgsave");
    expect(wrapper.text()).toContain("已修改");
    expect(wrapper.text()).toContain("游玩时间: 1:00 → 2:00");
    expect(wrapper.text()).toContain("地点: Town → Cave");
    expect(wrapper.text()).toContain("队伍: Alice → Alice、Bob");
    expect(wrapper.text()).toContain("未识别存档格式");
    expect(wrapper.text()).toContain("Old Place");
    expect(wrapper.text()).not.toContain("same.rpgsave");

    // Toggle showing unchanged files.
    await wrapper.find(".el-dialog .el-checkbox input").setValue(true);
    await flushPromises();
    expect(wrapper.text()).toContain("same.rpgsave");

    // Close dialog.
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().trim() === "关闭")!
      .trigger("click");

    // Diff error path.
    failDiff = true;
    wrapper.findComponent({ name: "GameSnapshotsSection" }).vm.$emit("compare", {
      title: "snap1 → snap2",
      url: "/games/5/snapshots/diff?from=1&to=2",
    });
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("diff failed");
    expect(wrapper.find(".diff-error").text()).toContain("diff failed");
    expect(wrapper.text()).not.toContain("两个版本的内容完全一致");

    // Retry the failed comparison in place.
    failDiff = false;
    await wrapper.find(".diff-error button").trigger("click");
    await flushPromises();
    expect(wrapper.find(".diff-error").exists()).toBe(false);
    expect(wrapper.text()).toContain("file1.rpgsave");

    // Identical snapshots message.
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/games/5?")) return detailData() as any;
      if (path.includes("/diff")) {
        return {
          files: [{ name: "same.rpgsave", status: "unchanged", kind: "config", size_from: 1, size_to: 1, to: {} }],
          stats: { added: 0, removed: 0, changed: 0, unchanged: 1 },
        } as any;
      }
      throw new Error("unexpected " + path);
    });
    wrapper.findComponent({ name: "GameSnapshotsSection" }).vm.$emit("compare", {
      title: "snapA → snapB",
      url: "/games/5/snapshots/diff?from=3&to=4",
    });
    await flushPromises();
    expect(wrapper.text()).toContain("两个版本的内容完全一致");
  });

  it("shows load error state and retries", async () => {
    mockedApi.mockRejectedValueOnce(new Error("detail down"));
    const wrapper = mount(GameDetailView, { global: detailGlobal });
    await flushPromises();
    expect(wrapper.text()).toContain("游戏详情加载失败");
    expect(wrapper.text()).toContain("detail down");
    mockedApi.mockResolvedValueOnce(detailData() as never);
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("Example Quest");
  });
});
