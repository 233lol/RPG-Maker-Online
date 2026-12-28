import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus from "element-plus";
import CommandPalette from "../../src/components/CommandPalette.vue";
import { auth, api } from "../../src/api";
import { setLocale } from "../../src/i18n";

const routerMock = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }));
vi.mock("vue-router", () => ({
  useRouter: () => routerMock,
  useRoute: () => ({ query: {}, params: {}, path: "/library", name: "library" }),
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
  },
};

function game(id: number, name: string, engine: "mv" | "mz", extra: Record<string, unknown> = {}) {
  return {
    id,
    key: `game-${id}`,
    name,
    engine,
    title: "",
    tags: "",
    description: "",
    version: "1.0",
    has_icon: false,
    favorite: false,
    enabled: true,
    last_played_at: null,
    play_count: 0,
    save_count: 0,
    save_bytes: 0,
    ...extra,
  };
}

beforeEach(() => {
  setLocale("zh");
  routerMock.push.mockReset();
  mockedApi.mockReset();
  document.body.style.overflow = "";
  auth.user = { id: 2, username: "player", role: "user", disabled: false, created_at: 1 } as any;
  vi.restoreAllMocks();
});

describe("CommandPalette extended interactions", () => {
  it("navigates items with the keyboard, filters by keywords, selects and closes", async () => {
    mockedApi.mockResolvedValue({
      games: [
        game(10, "Alpha Adventure", "mv", { tags: "fantasy", title: "Hero Tale" }),
        game(11, "Beta Story", "mz", { tags: "sci-fi", description: "space opera" }),
      ],
    } as never);
    const wrapper = mount(CommandPalette, {
      props: { modelValue: false },
      global: globalConfig,
    });
    expect(wrapper.find(".palette-panel").exists()).toBe(false);
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/games");
    expect(document.body.style.overflow).toBe("hidden");
    expect(wrapper.find(".palette-panel").attributes("aria-label")).toBe("快速跳转");
    expect(wrapper.findAll(".palette-item").length).toBe(4);
    expect(wrapper.text()).not.toContain("管理概览");

    const input = wrapper.find("input");
    expect(input.attributes("aria-expanded")).toBe("true");
    expect(input.attributes("aria-activedescendant")).toBe("rmo-palette-page-library");
    await input.trigger("keydown", { key: "ArrowDown" });
    expect(input.attributes("aria-activedescendant")).toBe("rmo-palette-page-stats");
    await input.trigger("keydown", { key: "ArrowDown" });
    expect(input.attributes("aria-activedescendant")).toBe("rmo-palette-game-10");
    await input.trigger("keydown", { key: "ArrowUp" });
    expect(input.attributes("aria-activedescendant")).toBe("rmo-palette-page-stats");
    await input.trigger("keydown", { key: "ArrowUp" });
    await input.trigger("keydown", { key: "ArrowUp" });
    expect(input.attributes("aria-activedescendant")).toBe("rmo-palette-game-11");

    // Hovering updates the active item.
    await wrapper.findAll(".palette-item")[0].trigger("mouseenter");
    expect(wrapper.findAll(".palette-item")[0].attributes("aria-selected")).toBe("true");

    // Filter by tags/title keywords.
    await input.setValue("sci-fi");
    await flushPromises();
    expect(wrapper.findAll(".palette-item").length).toBe(1);
    expect(wrapper.text()).toContain("Beta Story");
    await input.setValue("hero tale");
    await flushPromises();
    expect(wrapper.findAll(".palette-item").length).toBe(1);
    expect(wrapper.text()).toContain("Alpha Adventure");

    // No matches state.
    await input.setValue("totally-missing");
    await flushPromises();
    expect(wrapper.text()).toContain("没有匹配结果");
    expect(wrapper.find("input").attributes("aria-activedescendant")).toBeUndefined();
    expect(wrapper.find("input").attributes("aria-expanded")).toBe("false");

    // Enter opens the active item and closes the palette.
    await input.setValue("Beta");
    await flushPromises();
    await input.trigger("keydown", { key: "Enter" });
    expect(routerMock.push).toHaveBeenCalledWith("/games/11");
    expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([false]);
    // Simulate the parent v-model closing the palette.
    await wrapper.setProps({ modelValue: false });
    await flushPromises();
    expect(document.body.style.overflow).toBe("");

    // Reopening resets the query and reuses cached games.
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    expect((wrapper.find("input").element as HTMLInputElement).value).toBe("");
    expect(mockedApi.mock.calls.filter(([p]) => p === "/games").length).toBe(1);

    // Clicking an item navigates.
    await wrapper.findAll(".palette-item")[1].trigger("click");
    expect(routerMock.push).toHaveBeenCalledWith("/stats");
    expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([false]);
    await wrapper.setProps({ modelValue: false });
    await flushPromises();

    // Escape closes via the window listener.
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    await flushPromises();
    expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([false]);
    await wrapper.setProps({ modelValue: false });
    await flushPromises();

    // Backdrop click closes.
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    await wrapper.find(".palette-backdrop").trigger("mousedown");
    expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([false]);
  });

  it("traps Tab focus inside the palette and restores focus after closing", async () => {
    mockedApi.mockRejectedValue(new Error("games unavailable"));
    const wrapper = mount(CommandPalette, {
      props: { modelValue: false },
      global: globalConfig,
      attachTo: document.body,
    });
    const outside = document.createElement("button");
    document.body.appendChild(outside);
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    const input = wrapper.find("input");
    const items = wrapper.findAll(".palette-item");
    const last = items[items.length - 1];
    expect(document.activeElement).toBe(input.element);

    last.element.focus();
    const forward = new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true });
    last.element.dispatchEvent(forward);
    expect(forward.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(input.element);

    const backward = new KeyboardEvent("keydown", { key: "Tab", shiftKey: true, bubbles: true, cancelable: true });
    input.element.dispatchEvent(backward);
    expect(backward.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(last.element);

    // Focus that somehow escaped is pulled back into the panel.
    outside.focus();
    const escaped = new KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true });
    last.element.dispatchEvent(escaped);
    expect(escaped.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(input.element);

    await wrapper.setProps({ modelValue: false });
    await flushPromises();
    wrapper.unmount();
    outside.remove();
  });

  it("shows admin destinations, handles game load failures and closes when unmounted open", async () => {
    auth.user = { id: 1, username: "admin", role: "admin", disabled: false, created_at: 1 } as any;
    mockedApi.mockRejectedValue(new Error("games unavailable"));
    const wrapper = mount(CommandPalette, {
      props: { modelValue: false },
      global: globalConfig,
    });
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    expect(wrapper.text()).toContain("管理概览");
    expect(wrapper.text()).toContain("任务中心");
    expect(wrapper.text()).toContain("用户分组");
    expect(wrapper.text()).toContain("存储后端");
    expect(wrapper.text()).toContain("审计日志");
    expect(wrapper.text()).toContain("事件流");
    expect(wrapper.findAll(".palette-item").length).toBe(11);

    // Searching the path hint finds an admin page.
    const input = wrapper.find("input");
    await input.setValue("/admin/groups");
    await flushPromises();
    expect(wrapper.findAll(".palette-item").length).toBe(1);
    await wrapper.findAll(".palette-item")[0].trigger("click");
    expect(routerMock.push).toHaveBeenCalledWith("/admin/groups");

    // Unmounting while open removes the body scroll lock.
    await wrapper.setProps({ modelValue: false });
    await flushPromises();
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    expect(document.body.style.overflow).toBe("hidden");
    wrapper.unmount();
    expect(document.body.style.overflow).toBe("");
  });
});
