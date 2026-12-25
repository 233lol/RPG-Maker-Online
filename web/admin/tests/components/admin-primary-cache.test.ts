import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage } from "element-plus";
import PrimaryCachePanel from "../../src/components/PrimaryCachePanel.vue";
import { api } from "../../src/api";
import { setLocale } from "../../src/i18n";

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
  },
};

function state(maxMB = 1024) {
  return {
    auto_cache: true,
    max_mb: maxMB,
    total_bytes: 0,
    auto_bytes: 0,
    pinned_bytes: 0,
    cache_dir: "/tmp/cache",
    entries: [],
  };
}

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
  vi.restoreAllMocks();
});

describe("PrimaryCachePanel", () => {
  it("rejects a cleared max size input instead of saving unlimited cache", async () => {
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(() => ({ close: () => {} }) as any);
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      if (path === "/admin/primary-cache" && !opts?.method) return state() as any;
      if (path === "/admin/primary-cache/settings" && opts?.method === "PUT") {
        return { ...state(opts.body.max_mb), max_mb: opts.body.max_mb } as any;
      }
      throw new Error("unexpected " + (opts?.method || "GET") + " " + path);
    });
    const wrapper = mount(PrimaryCachePanel, { props: { backendId: 1 }, global: globalConfig });
    await flushPromises();
    const input = wrapper.find(".cache-setting .el-input-number input");
    await input.setValue("");
    await input.trigger("change");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("保存缓存设置"))!
      .trigger("click");
    await flushPromises();
    expect(warning).toHaveBeenCalledWith("请输入有效的缓存上限");
    expect(mockedApi.mock.calls.some(([p]) => p === "/admin/primary-cache/settings")).toBe(false);

    // Explicit 0 still means unlimited and is allowed.
    await input.setValue("0");
    await input.trigger("change");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("保存缓存设置"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/primary-cache/settings", {
      method: "PUT",
      body: { auto_cache: true, max_mb: 0 },
    });
  });
});
