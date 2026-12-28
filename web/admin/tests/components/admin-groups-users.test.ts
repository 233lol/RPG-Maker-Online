import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage, ElMessageBox } from "element-plus";
import AdminGroupsView from "../../src/views/AdminGroupsView.vue";
import AdminUsersView from "../../src/views/AdminUsersView.vue";
import { auth, api } from "../../src/api";
import { setLocale } from "../../src/i18n";
import type { User, UserGroup } from "../../src/types";

const routerMock = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }));
vi.mock("vue-router", () => ({
  useRouter: () => routerMock,
  useRoute: () => ({ query: {}, params: {}, path: "/", name: "admin-users" }),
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

function user(overrides: Partial<User> = {}): User {
  return {
    id: 1,
    username: "admin",
    role: "admin",
    disabled: false,
    quota_bytes: 0,
    created_at: 1700000000,
    save_count: 1,
    save_bytes: 100,
    total_bytes: 200,
    revision_count: 2,
    revision_bytes: 50,
    snapshot_count: 1,
    snapshot_bytes: 10,
    plugin_count: 1,
    plugin_bytes: 5,
    ...overrides,
  };
}

function group(overrides: Partial<UserGroup> = {}): UserGroup {
  return {
    id: 1,
    name: "Family",
    note: "close friends",
    member_ids: [1, 2, 99],
    created_at: 1700000000,
    updated_at: 1700000100,
    ...overrides,
  };
}

beforeEach(() => {
  setLocale("zh");
  mockedApi.mockReset();
  routerMock.push.mockReset();
  routerMock.replace.mockReset();
  auth.user = user({ id: 1, username: "admin", role: "admin" });
  auth.passwordMinLength = 8;
  vi.restoreAllMocks();
});

describe("AdminGroupsView", () => {
  it("lists groups with members, creates, edits, updates members and deletes", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    let groups = [
      group({ id: 1, name: "Family", member_ids: [1, 2, 99] }),
      group({ id: 2, name: "Empty Group", note: "", member_ids: [] }),
      group({ id: 3, name: "Big Group", note: "six", member_ids: [1, 2, 3, 4, 5, 6] }),
    ];
    const users = [
      user({ id: 1, username: "admin", role: "admin" }),
      user({ id: 2, username: "bob", role: "user", disabled: true }),
      user({ id: 3, username: "alice", role: "user" }),
    ];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path === "/admin/groups" && method === "GET") return { groups } as any;
      if (path === "/admin/users" && method === "GET") return { users } as any;
      if (path === "/admin/groups" && method === "POST") {
        const created = group({ id: 4, ...opts.body });
        groups = [...groups, created];
        return { group: created } as any;
      }
      if (path === "/admin/groups/1" && method === "PATCH") {
        groups = groups.map((g) => (g.id === 1 ? { ...g, ...opts.body } : g));
        return { group: groups[0] } as any;
      }
      if (path === "/admin/groups/1/members" && method === "PUT") {
        return { ok: true } as any;
      }
      if (path === "/admin/groups/1" && method === "DELETE") {
        groups = groups.filter((g) => g.id !== 1);
        return { ok: true } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(AdminGroupsView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("用户分组");
    expect(wrapper.text()).toContain("Family");
    expect(wrapper.text()).toContain("close friends");
    expect(wrapper.text()).toContain("3 名成员");
    expect(wrapper.text()).toContain("#99");
    expect(wrapper.text()).toContain("Empty Group");
    expect(wrapper.text()).toContain("暂无成员");
    expect(wrapper.text()).toContain("+1");

    const rows = () => wrapper.findAll(".el-table__row");
    const familyRow = () => rows().find((r) => r.text().includes("Family"))!;
    const dialogWith = (title: string) => wrapper.findAll(".el-dialog").find((d) => d.text().includes(title))!;

    // Create validation and submission.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("新建分组"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("新建用户分组");
    const createDialog = () => dialogWith("新建用户分组");
    await createDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "保存")!
      .trigger("click");
    expect(warning).toHaveBeenCalledWith("请输入分组名称");
    await createDialog().find('input[placeholder*="家人"]').setValue("Team");
    await createDialog().find("textarea").setValue("Squad note");
    await createDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "保存")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/groups", {
      method: "POST",
      body: { name: "Team", note: "Squad note" },
    });
    expect(success).toHaveBeenCalledWith("分组已创建");
    expect(wrapper.text()).toContain("Team");

    // Edit group.
    await familyRow()
      .findAll("button")
      .find((b) => b.text().includes("编辑"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("编辑用户分组");
    const editDialog = () => dialogWith("编辑用户分组");
    const editInput = editDialog().find('input[placeholder*="家人"]');
    expect((editInput.element as HTMLInputElement).value).toBe("Family");
    await editInput.setValue("Renamed Family");
    await editDialog().find("textarea").setValue("updated note");
    await editDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "保存")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/groups/1", {
      method: "PATCH",
      body: { name: "Renamed Family", note: "updated note" },
    });
    expect(success).toHaveBeenCalledWith("分组已更新");
    expect(wrapper.text()).toContain("Renamed Family");

    // Manage members (keep existing ids).
    await rows()
      .find((r) => r.text().includes("Renamed Family"))!
      .findAll("button")
      .find((b) => b.text().includes("成员"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("管理分组成员");
    await dialogWith("管理分组成员")
      .findAll("button")
      .find((b) => b.text().includes("保存成员"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/groups/1/members", {
      method: "PUT",
      body: { user_ids: [1, 2, 99] },
    });
    expect(success).toHaveBeenCalledWith("分组成员已更新");

    // Delete group with confirmation.
    await rows()
      .find((r) => r.text().includes("Renamed Family"))!
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/admin/groups/1", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("分组已删除");
    expect(rows().every((r) => !r.text().includes("Renamed Family"))).toBe(true);

    // Cancelled delete and API failures.
    confirm.mockRejectedValueOnce("cancel" as any);
    await rows()
      .find((r) => r.text().includes("Empty Group"))!
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();

    mockedApi.mockRejectedValueOnce(new Error("save failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("新建分组"))!
      .trigger("click");
    await flushPromises();
    const failingDialog = () => wrapper.findAll(".el-dialog").find((d) => d.text().includes("新建用户分组"))!;
    await failingDialog().find('input[placeholder*="家人"]').setValue("Broken");
    await failingDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "保存")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("save failed");

    mockedApi.mockRejectedValueOnce(new Error("members failed"));
    await rows()
      .find((r) => r.text().includes("Empty Group"))!
      .findAll("button")
      .find((b) => b.text().includes("成员"))!
      .trigger("click");
    await flushPromises();
    await wrapper
      .findAll(".el-dialog")
      .find((d) => d.text().includes("管理分组成员"))!
      .findAll("button")
      .find((b) => b.text().includes("保存成员"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("members failed");

    confirm.mockResolvedValueOnce("ok" as any);
    mockedApi.mockRejectedValueOnce(new Error("delete failed"));
    await rows()
      .find((r) => r.text().includes("Empty Group"))!
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("delete failed");
  });

  it("shows empty state and error retry with default messages", async () => {
    vi.spyOn(ElMessage, "error").mockImplementation(msg);
    mockedApi.mockRejectedValueOnce(new Error("groups down"));
    const wrapper = mount(AdminGroupsView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("读取分组失败");
    expect(wrapper.text()).toContain("groups down");
    mockedApi.mockResolvedValueOnce({ groups: [], users: [] } as any);
    // load() uses Promise.all for both calls.
    mockedApi.mockResolvedValueOnce({ users: [] } as any);
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("还没有用户分组");
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("新建分组"))!
      .trigger("click");
    expect(wrapper.text()).toContain("新建用户分组");
  });
});

describe("AdminUsersView", () => {
  it("lists users and creates, resets passwords, edits quota, toggles state and removes users", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(msg);
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    let users = [
      user({ id: 1, username: "admin", role: "admin" }),
      user({
        id: 2,
        username: "other",
        role: "admin",
        totp_enabled: true,
        quota_bytes: 512 * 1024 * 1024,
        save_bytes: 2048,
        save_count: 2,
        total_bytes: 4096,
      }),
      user({ id: 3, username: "bob", role: "user", disabled: true, quota_bytes: 0 }),
    ];
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      const method = opts?.method || "GET";
      if (path.startsWith("/admin/users?") && method === "GET") return { users, total: users.length } as any;
      if (path === "/admin/users" && method === "POST") {
        const created = user({ id: 4, username: opts.body.username, role: opts.body.role });
        users = [...users, created];
        return { user: created } as any;
      }
      if (path === "/admin/users/import" && method === "POST") return { count: 2 } as any;
      if (path === "/admin/users/batch" && method === "POST") return { updated: 2 } as any;
      if (path === "/admin/users/2/logout" && method === "POST") return { ok: true } as any;
      if (path === "/admin/users/3/logout" && method === "POST") return { ok: true } as any;
      if (path.startsWith("/admin/users/") && method === "PATCH") {
        const id = Number(path.split("/").pop());
        const target = users.find((u) => u.id === id)!;
        const updated = { ...target, ...opts.body };
        if (opts.body.password) delete (updated as any).password;
        users = users.map((u) => (u.id === id ? updated : u));
        return { user: updated } as any;
      }
      if (path.startsWith("/admin/users/") && method === "DELETE") {
        const id = Number(path.split("/").pop());
        users = users.filter((u) => u.id !== id);
        return { ok: true } as any;
      }
      throw new Error("unexpected " + method + " " + path);
    });
    const wrapper = mount(AdminUsersView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("用户管理");
    expect(wrapper.text()).toContain("admin");
    expect(wrapper.text()).toContain("当前账号");
    expect(wrapper.text()).toContain("2FA");
    expect(wrapper.text()).toContain("100 B / 不限");
    expect(wrapper.text()).toContain("512.00 MB");
    expect(wrapper.text()).toContain("1 个云端存档");
    expect(wrapper.text()).toContain("全生命周期 200 B");
    expect(wrapper.text()).toContain("已禁用");
    expect(wrapper.text()).toContain("正常");

    const rows = () => wrapper.findAll(".el-table__row");
    const rowFor = (name: string) => rows().find((r) => r.text().includes(name))!;
    const dialogWith = (title: string) => wrapper.findAll(".el-dialog").find((d) => d.text().includes(title))!;

    // Current user cannot be deleted/disabled/force-logged-out.
    expect(rowFor("admin").text()).not.toContain("强制下线");
    expect(rowFor("admin").text()).not.toContain("重置两步验证");
    expect(rowFor("other").text()).toContain("重置两步验证");
    expect(rowFor("bob").text()).toContain("启用");

    // Create user validation and submission.
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("新建用户"))!
      .trigger("click");
    await flushPromises();
    const addDialog = () => dialogWith("新建用户");
    const createBtn = () =>
      addDialog()
        .findAll("button")
        .find((b) => b.text().trim() === "创建用户")!;
    await createBtn().trigger("click");
    expect(warning).toHaveBeenCalledWith("请填写用户名和密码");
    await addDialog().find('input[placeholder*="3-32"]').setValue("newbie");
    await addDialog().find('input[placeholder="至少 8 位"]').setValue("short");
    await createBtn().trigger("click");
    expect(warning).toHaveBeenCalledWith("密码至少需要 8 位");
    await addDialog().find('input[placeholder="至少 8 位"]').setValue("password123");
    await createBtn().trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users", {
      method: "POST",
      body: { username: "newbie", password: "password123", role: "user" },
    });
    expect(success).toHaveBeenCalledWith("用户已创建");
    expect(wrapper.text()).toContain("newbie");

    // Reset password flow.
    await rowFor("other")
      .findAll("button")
      .find((b) => b.text().includes("重置密码"))!
      .trigger("click");
    await flushPromises();
    const resetDialog = () => dialogWith("重置密码 · other");
    const saveReset = () =>
      resetDialog()
        .findAll("button")
        .find((b) => b.text().includes("保存新密码"))!;
    await saveReset().trigger("click");
    expect(warning).toHaveBeenCalledWith("请输入新密码");
    await resetDialog().find('input[placeholder="至少 8 位"]').setValue("short");
    await saveReset().trigger("click");
    expect(warning).toHaveBeenCalledWith("密码至少需要 8 位");
    await resetDialog().find('input[placeholder="至少 8 位"]').setValue("newpass123");
    await saveReset().trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/2", {
      method: "PATCH",
      body: { password: "newpass123" },
    });
    expect(success).toHaveBeenCalledWith("密码已重置");

    // Quota dialog shows usage breakdown and saves MB as bytes.
    await rowFor("other")
      .findAll("button")
      .find((b) => b.text().includes("配额"))!
      .trigger("click");
    await flushPromises();
    const quotaDialog = () => dialogWith("存档配额 · other");
    expect(quotaDialog().text()).toContain("历史版本");
    expect(quotaDialog().text()).toContain("逻辑占用合计");
    expect(quotaDialog().text()).toContain("2 · 50 B");
    const quotaInput = quotaDialog().find(".el-input-number input");
    await quotaInput.setValue("64");
    await quotaInput.trigger("change");
    await quotaDialog()
      .findAll("button")
      .find((b) => b.text().includes("保存配额"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/2", {
      method: "PATCH",
      body: { quota_bytes: 64 * 1024 * 1024 },
    });
    expect(success).toHaveBeenCalledWith("配额已设为 64.00 MB");

    // Clearing quota (0) shows the cleared message.
    await rowFor("other")
      .findAll("button")
      .find((b) => b.text().includes("配额"))!
      .trigger("click");
    await flushPromises();
    await quotaDialog().find(".el-input-number input").setValue("0");
    await quotaDialog().find(".el-input-number input").trigger("change");
    await quotaDialog()
      .findAll("button")
      .find((b) => b.text().includes("保存配额"))!
      .trigger("click");
    await flushPromises();
    expect(success).toHaveBeenCalledWith("已取消该用户的存储配额限制");

    // Disable requires confirmation and patches the row.
    await rowFor("other")
      .findAll("button")
      .find((b) => b.text().trim() === "禁用")!
      .trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/2", { method: "PATCH", body: { disabled: true } });
    expect(success).toHaveBeenCalledWith("用户已禁用");
    expect(rowFor("other").text()).toContain("启用");

    // Enable is immediate.
    await rowFor("other")
      .findAll("button")
      .find((b) => b.text().trim() === "启用")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/2", { method: "PATCH", body: { disabled: false } });
    expect(success).toHaveBeenCalledWith("用户已启用");

    // Reset TOTP.
    await rowFor("other")
      .findAll("button")
      .find((b) => b.text().includes("重置两步验证"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/2", { method: "PATCH", body: { reset_totp: true } });
    expect(success).toHaveBeenCalledWith("已重置该用户的两步验证");

    // Force logout.
    await rowFor("other")
      .findAll("button")
      .find((b) => b.text().includes("强制下线"))!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/2/logout", { method: "POST" });
    expect(success).toHaveBeenCalledWith("已强制该用户所有设备下线");

    // Delete user.
    await rowFor("bob")
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/3", { method: "DELETE" });
    expect(success).toHaveBeenCalledWith("用户已删除");
    expect(wrapper.text()).not.toContain("bob");

    // Import users dialog.
    confirm.mockClear();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量导入"))!
      .trigger("click");
    await flushPromises();
    const importDialog = () => dialogWith("批量导入用户");
    const startImport = () =>
      importDialog()
        .findAll("button")
        .find((b) => b.text().includes("开始导入"))!;
    expect((importDialog().find("textarea").element as HTMLTextAreaElement).value).toBe("");
    await importDialog().find("textarea").setValue("");
    await startImport().trigger("click");
    expect(warning).toHaveBeenCalledWith("请粘贴要导入的用户数据");
    expect(confirm).not.toHaveBeenCalled();
    await importDialog().find("textarea").setValue("alice,password123,user,0");
    await startImport().trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalledWith(expect.stringContaining("将创建以下 1 个用户：alice"), "确认导入用户", expect.anything());
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/import", {
      method: "POST",
      body: { text: "alice,password123,user,0" },
    });
    expect(success).toHaveBeenCalledWith("已导入 2 个用户");

    // Importing an admin account explicitly warns about the admin role.
    confirm.mockClear();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量导入"))!
      .trigger("click");
    await flushPromises();
    await importDialog().find("textarea").setValue("bob,password123,admin,0");
    await startImport().trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalledWith(expect.stringContaining("其中管理员账号：bob"), "确认导入用户", expect.anything());

    // Batch operations via table selection.
    const table = wrapper.findComponent({ name: "ElTable" });
    table.vm.$emit("selection-change", [users[1], users[2]]);
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量操作"))!
      .trigger("click");
    await flushPromises();
    const batchDialog = () => dialogWith("批量编辑用户");
    expect(batchDialog().exists()).toBe(true);
    await batchDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "应用修改")!
      .trigger("click");
    expect(warning).toHaveBeenCalledWith("没有需要修改的内容");
    const groups = batchDialog().findAll(".el-radio-group");
    await groups[0].findAll("input")[2].setValue(true);
    await groups[2].findAll("input")[2].setValue(true);
    await batchDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "应用修改")!
      .trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/admin/users/batch", {
      method: "POST",
      body: { ids: [2, 4], disabled: true, quota_bytes: 0 },
    });
    expect(success).toHaveBeenCalledWith("已更新 2 个用户");

    // Batch including self asks for confirmation.
    table.vm.$emit("selection-change", [users[0], users[1]]);
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量操作"))!
      .trigger("click");
    await flushPromises();
    const groups2 = batchDialog().findAll(".el-radio-group");
    await groups2[0].findAll("input")[2].setValue(true);
    confirm.mockRejectedValueOnce("cancel" as any);
    await batchDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "应用修改")!
      .trigger("click");
    await flushPromises();
    // no new batch call after cancelled confirm
    const batchCalls = mockedApi.mock.calls.filter(([p]) => p === "/admin/users/batch");
    expect(batchCalls.length).toBe(1);
    await batchDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "取消")!
      .trigger("click");
    await flushPromises();

    // Failure paths surface errors and reload lists.
    mockedApi.mockRejectedValueOnce(new Error("patch failed"));
    await rowFor("newbie")
      .findAll("button")
      .find((b) => b.text().trim() === "禁用")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("patch failed");
    expect(wrapper.text()).toContain("newbie");

    // Cancel force logout and delete.
    confirm.mockRejectedValueOnce("cancel" as any);
    await rowFor("newbie")
      .findAll("button")
      .find((b) => b.text().includes("强制下线"))!
      .trigger("click");
    await flushPromises();
    confirm.mockRejectedValueOnce("cancel" as any);
    await rowFor("newbie")
      .findAll("button")
      .find((b) => b.text().trim() === "删除")!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("newbie");
  });

  it("shows empty state, load errors with retry, and dialog API errors", async () => {
    const errorToast = vi.spyOn(ElMessage, "error").mockImplementation(msg);
    vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    mockedApi.mockRejectedValueOnce(new Error("users down"));
    const wrapper = mount(AdminUsersView, { global: globalConfig });
    await flushPromises();
    expect(wrapper.text()).toContain("读取用户列表失败");
    expect(wrapper.text()).toContain("users down");
    mockedApi.mockResolvedValueOnce({ users: [] } as never);
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("重试"))!
      .trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("还没有用户");

    // Reload one user to exercise dialog failure paths.
    mockedApi.mockResolvedValueOnce({ users: [user({ id: 2, username: "other", role: "admin" })] } as never);
    await wrapper.find(".head-actions button[aria-label]").trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("other");
    const dialogWith = (title: string) => wrapper.findAll(".el-dialog").find((d) => d.text().includes(title))!;

    mockedApi.mockRejectedValueOnce(new Error("create failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("新建用户"))!
      .trigger("click");
    await flushPromises();
    const addDialog = () => dialogWith("新建用户");
    await addDialog().find('input[placeholder*="3-32"]').setValue("x");
    await addDialog().find('input[placeholder="至少 8 位"]').setValue("password123");
    await addDialog()
      .findAll("button")
      .find((b) => b.text().trim() === "创建用户")!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("create failed");

    mockedApi.mockRejectedValueOnce(new Error("quota failed"));
    await wrapper
      .findAll(".el-table__row")[0]
      .findAll("button")
      .find((b) => b.text().includes("配额"))!
      .trigger("click");
    await flushPromises();
    const quotaDialog = () => dialogWith("存档配额 · other");
    await quotaDialog()
      .findAll("button")
      .find((b) => b.text().includes("保存配额"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("quota failed");

    mockedApi.mockRejectedValueOnce(new Error("reset failed"));
    await wrapper
      .findAll(".el-table__row")[0]
      .findAll("button")
      .find((b) => b.text().includes("重置密码"))!
      .trigger("click");
    await flushPromises();
    const resetDialog = () => dialogWith("重置密码 · other");
    await resetDialog().find('input[placeholder="至少 8 位"]').setValue("newpass123");
    await resetDialog()
      .findAll("button")
      .find((b) => b.text().includes("保存新密码"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("reset failed");

    mockedApi.mockRejectedValueOnce(new Error("import failed"));
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量导入"))!
      .trigger("click");
    await flushPromises();
    const importDialog = () => dialogWith("批量导入用户");
    await importDialog().find("textarea").setValue("alice,pw,user");
    await importDialog()
      .findAll("button")
      .find((b) => b.text().includes("开始导入"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("import failed");

    // Force logout / delete failure paths.
    mockedApi.mockRejectedValueOnce(new Error("logout failed"));
    await wrapper
      .findAll(".el-table__row")[0]
      .findAll("button")
      .find((b) => b.text().includes("强制下线"))!
      .trigger("click");
    await flushPromises();
    expect(errorToast).toHaveBeenCalledWith("logout failed");
  });

  it("validates cleared quota and batch quota inputs instead of treating them as zero", async () => {
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(msg);
    const target = user({ id: 2, username: "other", role: "user" });
    mockedApi.mockImplementation(async (path: string) => {
      if (path.startsWith("/admin/users?")) return { users: [target], total: 1 } as any;
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(AdminUsersView, { global: globalConfig });
    await flushPromises();

    await wrapper
      .findAll(".el-table__row")[0]
      .findAll("button")
      .find((b) => b.text().includes("配额"))!
      .trigger("click");
    await flushPromises();
    const quotaInput = wrapper.find(".el-dialog .el-input-number input");
    await quotaInput.setValue("");
    await quotaInput.trigger("change");
    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().includes("保存配额"))!
      .trigger("click");
    await flushPromises();
    expect(warning).toHaveBeenCalledWith("请输入有效的配额");
    expect(mockedApi.mock.calls.some(([p, o]) => p === "/admin/users/2" && o?.method === "PATCH")).toBe(false);

    await wrapper
      .findAll(".el-dialog button")
      .find((b) => b.text().trim() === "取消")!
      .trigger("click");
    await flushPromises();
    const table = wrapper.findComponent({ name: "ElTable" });
    table.vm.$emit("selection-change", [target]);
    await flushPromises();
    await wrapper
      .findAll("button")
      .find((b) => b.text().includes("批量操作"))!
      .trigger("click");
    await flushPromises();
    const batchDialog = wrapper.findAll(".el-dialog").find((d) => d.text().includes("批量编辑用户"))!;
    const groups = batchDialog.findAll(".el-radio-group");
    await groups[2].findAll("input")[1].setValue(true);
    await flushPromises();
    const batchInput = batchDialog.find(".el-input-number input");
    await batchInput.setValue("");
    await batchInput.trigger("change");
    await batchDialog
      .findAll("button")
      .find((b) => b.text().trim() === "应用修改")!
      .trigger("click");
    await flushPromises();
    expect(warning).toHaveBeenCalledWith("请输入有效的配额");
    expect(mockedApi.mock.calls.some(([p]) => p === "/admin/users/batch")).toBe(false);
  });
});
