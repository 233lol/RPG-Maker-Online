import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage } from "element-plus";
import GameDetailHero from "../../src/components/game-detail/GameDetailHero.vue";
import AccountPasswordDialog from "../../src/components/account/AccountPasswordDialog.vue";
import AccountStorageDialog from "../../src/components/account/AccountStorageDialog.vue";
import CommandPalette from "../../src/components/CommandPalette.vue";
import { auth, api } from "../../src/api";
import { setLocale } from "../../src/i18n";
import type { GameDetail } from "../../src/types";

vi.mock("vue-router", () => ({
  useRouter: () => ({ push: vi.fn() }),
  useRoute: () => ({ query: {}, path: "/library" }),
  RouterLink: { template: "<a><slot /></a>" },
}));
vi.mock("../../src/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../src/api")>();
  return {
    ...actual,
    api: vi.fn(),
  };
});

const mockedApi = vi.mocked(api);

function baseDetail(overrides: Partial<GameDetail> = {}): GameDetail {
  return {
    game: {
      id: 1,
      key: "gamekey",
      name: "Example Quest",
      engine: "mv",
      version: "1.2.3",
      description: "",
      tags: "RPG,fantasy",
      enabled: true,
      icon_path: "",
      root_path: "",
      web_root: "",
      created_at: 1,
      updated_at: 1,
    },
    saves: [
      { id: 1, name: "file1.rpgsave", size: 100, sha256: "a", version: 1, deleted: false, created_at: 1, updated_at: 1 },
      { id: 2, name: "file2.rpgsave", size: 50, sha256: "b", version: 1, deleted: true, created_at: 1, updated_at: 1 },
    ],
    snapshots: [],
    root_exists: true,
    has_icon: false,
    favorite: false,
    is_admin: false,
    playtime_seconds: 65,
    play_count: 2,
    last_played_at: 1,
    rating_avg: 4.5,
    rating_count: 2,
    my_review: null,
    reviews: [],
    snapshot_limit: 20,
    history_keep: 10,
    max_save_bytes: 10 * 1024 * 1024,
    ...overrides,
  } as unknown as GameDetail;
}

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
});

describe("GameDetailHero", () => {
  it("renders status badges, description fallback, active save stats and emits actions", async () => {
    const detail = baseDetail({ root_exists: false, favorite: true, is_admin: true });
    const wrapper = mount(GameDetailHero, {
      props: { id: 1, detail, iconFailed: false, coverStamp: 123 },
      global: { plugins: [ElementPlus] },
    });
    expect(wrapper.text()).toContain("Example Quest");
    expect(wrapper.text()).toContain("原目录丢失");
    expect(wrapper.text()).toContain("已收藏");
    expect(wrapper.text()).toContain("这个游戏还没有简介");
    expect(wrapper.text()).toContain("100 B");
    expect(wrapper.text()).toContain("1 分钟");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("取消收藏"))!
      .trigger("click");
    const editButton = wrapper.findAll("button").find((b) => b.text().includes("编辑信息"));
    expect(editButton).toBeTruthy();
    await editButton!.trigger("click");
    expect(wrapper.emitted("toggle-favorite")).toHaveLength(1);
    expect(wrapper.emitted("edit")).toHaveLength(1);
  });

  it("disables start for disabled games and hides admin edit for regular users", () => {
    const detail = baseDetail({
      game: { ...baseDetail().game, enabled: false },
    });
    const wrapper = mount(GameDetailHero, {
      props: { id: 1, detail, iconFailed: false, coverStamp: 0 },
      global: { plugins: [ElementPlus] },
    });
    expect(wrapper.text()).toContain("已停用");
    expect((wrapper.find("button.play-btn").element as HTMLButtonElement).disabled).toBe(true);
    expect(wrapper.text()).not.toContain("编辑信息");
  });
});

describe("AccountPasswordDialog", () => {
  it("validates confirmation and submits the new password", async () => {
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(() => ({ close: () => {} }) as any);
    const success = vi.spyOn(ElMessage, "success").mockImplementation(() => ({ close: () => {} }) as any);
    mockedApi.mockResolvedValue({} as never);
    const wrapper = mount(AccountPasswordDialog, {
      props: { modelValue: false },
      global: { plugins: [ElementPlus], stubs: { teleport: true } },
    });
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    const inputs = wrapper.findAll("input");
    expect(inputs.length).toBeGreaterThanOrEqual(3);
    await inputs[0].setValue("oldpass123");
    await inputs[1].setValue("newpass123");
    await inputs[2].setValue("different");
    const saveButton = () => wrapper.findAll("button").find((b) => b.text().includes("保存新密码"))!;
    await saveButton().trigger("click");
    expect(warning).toHaveBeenCalled();
    expect(mockedApi).not.toHaveBeenCalled();

    await inputs[2].setValue("newpass123");
    await saveButton().trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/me/password", {
      method: "POST",
      body: { old_password: "oldpass123", new_password: "newpass123" },
    });
    expect(success).toHaveBeenCalled();
    expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([false]);
  });
});

describe("AccountStorageDialog", () => {
  it("loads and renders storage usage when opened", async () => {
    mockedApi.mockResolvedValue({
      quota_bytes: 2048,
      storage: {
        save_count: 2,
        save_bytes: 1024,
        revision_count: 3,
        revision_bytes: 512,
        snapshot_count: 1,
        snapshot_bytes: 128,
        plugin_count: 4,
        plugin_bytes: 64,
        total_bytes: 1728,
      },
    } as never);
    const wrapper = mount(AccountStorageDialog, {
      props: { modelValue: false },
      global: { plugins: [ElementPlus], stubs: { teleport: true } },
    });
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/me/storage");
    expect(wrapper.text()).toContain("有效云端存档");
    expect(wrapper.text()).toContain("2 · 1.0 KB");
    expect(wrapper.text()).toContain("1.7 KB");
  });
});

describe("CommandPalette", () => {
  it("shows admin pages only for admins and filters games by query", async () => {
    auth.user = { id: 1, username: "admin", role: "admin", disabled: false, created_at: 1 } as any;
    mockedApi.mockResolvedValue({
      games: [
        {
          id: 10,
          name: "Alpha Adventure",
          engine: "mv",
          title: "",
          tags: "fantasy",
          description: "",
          version: "1.0",
          has_icon: false,
          favorite: false,
          enabled: true,
        },
        {
          id: 11,
          name: "Beta Story",
          engine: "mz",
          title: "",
          tags: "sci-fi",
          description: "",
          version: "1.0",
          has_icon: false,
          favorite: false,
          enabled: true,
        },
      ],
    } as never);
    const wrapper = mount(CommandPalette, {
      props: { modelValue: false },
      global: { plugins: [ElementPlus], stubs: { teleport: true, transition: false } },
    });
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    expect(wrapper.text()).toContain("管理概览");
    const input = wrapper.find("input");
    await input.setValue("Beta");
    await flushPromises();
    expect(wrapper.text()).toContain("Beta Story");
    expect(wrapper.text()).not.toContain("Alpha Adventure");
    await input.setValue("announcement");
    expect(wrapper.text()).toContain("公告管理");
  });
});

import GameDetailReviews from "../../src/components/game-detail/GameDetailReviews.vue";
import { ElMessageBox } from "element-plus";

describe("GameDetailReviews", () => {
  it("updates the current user's review and deletes it with confirmation", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(() => ({ close: () => {} }) as any);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    mockedApi.mockResolvedValue({} as never);
    const detail = baseDetail({
      my_review: {
        game_id: 1,
        user_id: 1,
        rating: 4,
        comment: "fun",
        created_at: 1,
        updated_at: 2,
      },
      reviews: [],
      rating_avg: 4,
      rating_count: 1,
    } as any);
    const wrapper = mount(GameDetailReviews, {
      props: { detail, gameId: 1 },
      global: { plugins: [ElementPlus] },
    });
    expect(wrapper.text()).toContain("我的评价");
    expect((wrapper.find("textarea").element as HTMLTextAreaElement).value).toBe("fun");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("更新评价"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/1/review", {
      method: "POST",
      body: { rating: 4, comment: "fun" },
    });
    expect(success).toHaveBeenCalled();
    expect(wrapper.emitted("changed")).toHaveLength(1);

    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除我的评价"))!
      .trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/games/1/review", { method: "DELETE" });
    expect(wrapper.emitted("changed")).toHaveLength(2);
  });

  it("lets admins moderate reviews and renders empty state", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(() => ({ close: () => {} }) as any);
    vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    mockedApi.mockResolvedValue({} as never);
    const detail = baseDetail({
      is_admin: true,
      my_review: null,
      rating_avg: 0,
      rating_count: 0,
      reviews: [
        {
          game_id: 1,
          user_id: 2,
          username: "",
          rating: 5,
          comment: "",
          created_at: 1,
          updated_at: 2,
        },
      ],
    } as any);
    const wrapper = mount(GameDetailReviews, {
      props: { detail, gameId: 1 },
      global: { plugins: [ElementPlus] },
    });
    expect(wrapper.text()).toContain("暂无评分");
    expect(wrapper.text()).toContain("该玩家只留下了评分。");
    expect(wrapper.text()).toContain("玩家");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除评价"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games/1/reviews/2", { method: "DELETE" });
    expect(success).toHaveBeenCalled();

    const empty = mount(GameDetailReviews, {
      props: { detail: baseDetail({ reviews: [] } as any), gameId: 1 },
      global: { plugins: [ElementPlus] },
    });
    expect(empty.text()).toContain("还没有玩家评价");
    expect(empty.text()).toContain("提交评价");
  });

  it("shows errors when saving or deleting fails", async () => {
    const error = vi.spyOn(ElMessage, "error").mockImplementation(() => ({ close: () => {} }) as any);
    vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    mockedApi.mockRejectedValueOnce(new Error("save failed")).mockRejectedValueOnce(new Error("delete failed"));
    const detail = baseDetail({
      my_review: { game_id: 1, user_id: 1, rating: 3, comment: "", created_at: 1, updated_at: 1 },
      reviews: [],
    } as any);
    const wrapper = mount(GameDetailReviews, {
      props: { detail, gameId: 1 },
      global: { plugins: [ElementPlus] },
    });
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("更新评价"))!
      .trigger("click");
    await flushPromises();
    expect(error).toHaveBeenCalledWith("save failed");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("删除我的评价"))!
      .trigger("click");
    await flushPromises();
    expect(error).toHaveBeenCalledWith("delete failed");
  });
});
