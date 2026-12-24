import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage, ElMessageBox } from "element-plus";
import AdminStorageView from "../../src/views/AdminStorageView.vue";
import { api } from "../../src/api";
import { setLocale } from "../../src/i18n";
import type { StorageBackendView } from "../../src/types";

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
    ElSelect: { template: "<div class='el-select-stub'><slot /></div>" },
    ElOption: { props: ["label"], template: "<span>{{ label }}</span>" },
  },
};

function msg() {
  return { close: () => {} } as any;
}

function backend(overrides: Partial<StorageBackendView> = {}): StorageBackendView {
  return {
    id: 1,
    name: "Garage",
    kind: "s3",
    enabled: true,
    endpoint: "http://192.168.1.5:3900",
    region: "garage",
    bucket: "ol-test",
    prefix: "rmo/games",
    access_key: "ak",
    path_style: true,
    has_secret_key: true,
    game_count: 2,
    created_at: 1,
    updated_at: 1,
    ...overrides,
  };
}

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
  vi.restoreAllMocks();
});

describe("AdminStorageView", () => {
  it("lists storage backends, runs connection checks and deletes unused backends", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    let items = [
      backend(),
      backend({
        id: 2,
        name: "NAS",
        kind: "smb",
        endpoint: undefined,
        bucket: undefined,
        prefix: undefined,
        host: "192.168.1.6",
        port: 445,
        share: "games",
        base_path: "rmo",
        username: "reader",
        has_password: true,
        game_count: 0,
      }),
    ];
    let checkOk = true;
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/storage-backends" && method === "GET") return { backends: items } as any;
      if (path === "/admin/storage-backends/1/check" && method === "POST") {
        return checkOk ? { ok: true } : { ok: false, error: "auth failed" };
      }
      if (path === "/admin/storage-backends/2" && method === "DELETE") {
        items = items.filter((b) => b.id !== 2);
        return { ok: true } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(AdminStorageView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("存储后端");
    expect(wrapper.text()).toContain("Garage");
    expect(wrapper.text()).toContain("http://192.168.1.5:3900");
    expect(wrapper.text()).toContain("ol-test");
    expect(wrapper.text()).toContain("NAS");
    expect(wrapper.text()).toContain("\\\\192.168.1.6:445\\games/rmo");

    const rowFor = (text: string) => wrapper.findAll(".el-table__row").find((r) => r.text().includes(text))!;
    await rowFor("Garage")
      .findAll("button")
      .find((b) => b.text().includes("测试连接"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/storage-backends/1/check", { method: "POST" });
    expect(success).toHaveBeenCalledWith("连接测试成功");
    expect(rowFor("Garage").text()).toContain("连接正常");

    checkOk = false;
    await rowFor("Garage")
      .findAll("button")
      .find((b) => b.text().includes("测试连接"))!
      .trigger("click");
    await flushPromises();
    expect(warning).toHaveBeenCalledWith("auth failed");

    await rowFor("NAS")
      .findAll("button")
      .find((b) => b.text().includes("删除"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/storage-backends/2", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("存储后端已删除");
    expect(wrapper.text()).not.toContain("NAS");

    // Open the add dialog and verify it renders S3-specific fields.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("添加存储后端"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("Endpoint");
    expect(wrapper.text()).toContain("Secret Key");
  });
});
