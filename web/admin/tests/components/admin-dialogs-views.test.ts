import { describe, it, expect, vi, beforeEach } from "vitest";
import { mount, flushPromises } from "@vue/test-utils";
import ElementPlus, { ElMessage, ElMessageBox } from "element-plus";
import AccountSessionsDialog from "../../src/components/account/AccountSessionsDialog.vue";
import AccountTotpDialog from "../../src/components/account/AccountTotpDialog.vue";
import LoginView from "../../src/views/LoginView.vue";
import SetupView from "../../src/views/SetupView.vue";
import { auth, api, refreshStatus } from "../../src/api";
import { setLocale } from "../../src/i18n";

const replace = vi.fn();
const route = { query: {} as Record<string, unknown> };
vi.mock("vue-router", () => ({
  useRouter: () => ({ replace }),
  useRoute: () => route,
}));
vi.mock("../../src/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../src/api")>();
  return {
    ...actual,
    api: vi.fn(),
    refreshStatus: vi.fn(),
  };
});
const mockedApi = vi.mocked(api);
const mockedRefresh = vi.mocked(refreshStatus);

beforeEach(() => {
  setLocale("zh");
  auth.user = null;
  auth.needsSetup = false;
  auth.allowRegistration = false;
  auth.registerInviteRequired = false;
  auth.passwordMinLength = 8;
  auth.ready = false;
  mockedApi.mockReset();
  mockedRefresh.mockReset();
  mockedRefresh.mockResolvedValue(undefined);
  replace.mockReset();
  route.query = {};
  vi.restoreAllMocks();
});

describe("AccountSessionsDialog", () => {
  it("lists sessions and revokes a non-current device", async () => {
    const success = vi.spyOn(ElMessage, "success").mockImplementation(() => ({ close: () => {} }) as any);
    const confirm = vi.spyOn(ElMessageBox, "confirm").mockResolvedValue("confirm" as any);
    mockedApi.mockImplementation(async (path: string, opts?: any) => {
      if (path === "/me/sessions") {
        return {
          sessions: [
            {
              id: "current",
              created_at: 1700000000,
              expires_at: 1700003600,
              last_seen_at: 1700000000,
              ip: "127.0.0.1",
              user_agent: "Browser A",
              current: true,
            },
            {
              id: "other",
              created_at: 1700000000,
              expires_at: 1700003600,
              last_seen_at: 0,
              ip: "",
              user_agent: "",
              current: false,
            },
          ],
        } as any;
      }
      if (path === "/me/sessions/other" && opts?.method === "DELETE") return {} as any;
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(AccountSessionsDialog, {
      props: { modelValue: false },
      global: { plugins: [ElementPlus], stubs: { teleport: true } },
    });
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/me/sessions");
    expect(wrapper.text()).toContain("Browser A");
    expect(wrapper.text()).toContain("当前设备");
    expect(wrapper.text()).toContain("未知浏览器 / 客户端");
    expect(wrapper.text()).toContain("未知");

    const revoke = wrapper.findAll("button").find((b) => b.text().includes("退出该设备"));
    expect(revoke).toBeTruthy();
    await revoke!.trigger("click");
    await flushPromises();
    expect(confirm).toHaveBeenCalled();
    expect(mockedApi).toHaveBeenCalledWith("/me/sessions/other", { method: "DELETE" });
    expect(success).toHaveBeenCalled();
    expect(wrapper.text()).not.toContain("未知浏览器 / 客户端");
  });

  it("shows empty state and handles load errors", async () => {
    const error = vi.spyOn(ElMessage, "error").mockImplementation(() => ({ close: () => {} }) as any);
    mockedApi.mockResolvedValueOnce({ sessions: [] } as never);
    const wrapper = mount(AccountSessionsDialog, {
      props: { modelValue: false },
      global: { plugins: [ElementPlus], stubs: { teleport: true } },
    });
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    expect(wrapper.text()).toContain("暂无登录会话");

    mockedApi.mockRejectedValueOnce(new Error("boom"));
    await wrapper.setProps({ modelValue: false });
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    expect(error).toHaveBeenCalled();
  });
});

describe("AccountTotpDialog", () => {
  it("starts setup, validates code, enables TOTP, copies recovery codes and closes", async () => {
    auth.user = { id: 1, username: "admin", role: "admin", totp_enabled: false } as any;
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(() => ({ close: () => {} }) as any);
    const success = vi.spyOn(ElMessage, "success").mockImplementation(() => ({ close: () => {} }) as any);
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    mockedApi.mockImplementation(async (path: string) => {
      if (path === "/me/totp/setup") {
        return { secret: "SECRET", otpauth_url: "otpauth://x", issuer: "RMO", account: "admin" } as any;
      }
      if (path === "/me/totp/enable") {
        return { ok: true, recovery_codes: ["AAAA-1111", "BBBB-2222"] } as any;
      }
      throw new Error("unexpected " + path);
    });
    const wrapper = mount(AccountTotpDialog, {
      props: { modelValue: false },
      global: { plugins: [ElementPlus], stubs: { teleport: true } },
    });
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    const start = wrapper.findAll("button").find((b) => b.text().includes("开始设置"))!;
    await start.trigger("click");
    await flushPromises();
    expect(wrapper.text()).toContain("SECRET");
    const copySecret = wrapper.findAll("button").find((b) => b.text().includes("复制密钥"))!;
    await copySecret.trigger("click");
    await flushPromises();
    expect(writeText).toHaveBeenCalledWith("SECRET");
    expect(success).toHaveBeenCalled();
    const copyLink = wrapper.findAll("button").find((b) => b.text().includes("复制 otpauth 链接"))!;
    await copyLink.trigger("click");
    await flushPromises();
    expect(writeText).toHaveBeenCalledWith("otpauth://x");

    const enable = wrapper.findAll("button").find((b) => b.text().includes("验证并启用"))!;
    await enable.trigger("click");
    expect(warning).toHaveBeenCalled();
    const inputs = wrapper.findAll("input");
    const codeInput = inputs[inputs.length - 1];
    await codeInput.setValue("123456");
    await enable.trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/me/totp/enable", { method: "POST", body: { code: "123456" } });
    expect(wrapper.text()).toContain("AAAA-1111");
    expect(auth.user?.totp_enabled).toBe(true);
    const done = wrapper.findAll("button").find((b) => b.text().includes("我已保存恢复码"))!;
    await done.trigger("click");
    expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([false]);
  });

  it("disables TOTP with password confirmation", async () => {
    auth.user = { id: 1, username: "admin", role: "admin", totp_enabled: true } as any;
    const warning = vi.spyOn(ElMessage, "warning").mockImplementation(() => ({ close: () => {} }) as any);
    const success = vi.spyOn(ElMessage, "success").mockImplementation(() => ({ close: () => {} }) as any);
    mockedApi.mockResolvedValue({ ok: true } as never);
    const wrapper = mount(AccountTotpDialog, {
      props: { modelValue: false },
      global: { plugins: [ElementPlus], stubs: { teleport: true } },
    });
    await wrapper.setProps({ modelValue: true });
    await flushPromises();
    const disable = () => wrapper.findAll("button").find((b) => b.text().includes("关闭两步验证"))!;
    await disable().trigger("click");
    expect(warning).toHaveBeenCalled();
    await wrapper.find("input").setValue("current-pass");
    await disable().trigger("click");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/me/totp/disable", { method: "POST", body: { password: "current-pass" } });
    expect(auth.user?.totp_enabled).toBe(false);
    expect(success).toHaveBeenCalled();
    expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([false]);
  });
});

describe("LoginView", () => {
  it("validates login input, supports TOTP challenge and login redirect", async () => {
    mockedRefresh.mockResolvedValue(undefined);
    mockedApi.mockResolvedValueOnce({ totp_required: true, challenge: "chal" } as never);
    mockedApi.mockResolvedValueOnce({ user: { id: 1, username: "admin", role: "admin" } } as never);
    const wrapper = mount(LoginView, {
      props: {},
      global: { plugins: [ElementPlus] },
    });
    await wrapper.find("form").trigger("submit");
    expect(wrapper.text()).toContain("请填写用户名和密码");
    expect(wrapper.find(".auth-error").attributes("role")).toBe("alert");
    const inputs = wrapper.findAll("input");
    await inputs[0].setValue("admin");
    await inputs[1].setValue("password123");
    await wrapper.find("form").trigger("submit");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/login", {
      method: "POST",
      body: { username: "admin", password: "password123" },
    });
    expect(wrapper.text()).toContain("登录验证");
    await wrapper.find("form").trigger("submit");
    expect(wrapper.text()).toContain("请输入验证码");
    await wrapper.find("input").setValue("654321");
    route.query = { redirect: "/stats" };
    await wrapper.find("form").trigger("submit");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/login/totp", {
      method: "POST",
      body: { challenge: "chal", code: "654321" },
    });
    expect(replace).toHaveBeenCalledWith("/stats");
    expect(auth.user?.username).toBe("admin");
  });

  it("handles registration validation, invite codes, errors and switching modes", async () => {
    auth.allowRegistration = true;
    auth.registerInviteRequired = true;
    auth.passwordMinLength = 8;
    mockedApi.mockRejectedValueOnce(new Error("name taken"));
    const wrapper = mount(LoginView, {
      props: {},
      global: { plugins: [ElementPlus] },
    });
    const registerLink = wrapper.findAll("button").find((a) => a.text().includes("立即注册"))!;
    expect(registerLink.attributes("type")).toBe("button");
    expect(wrapper.findAll("a").some((a) => a.text().includes("立即注册"))).toBe(false);
    await registerLink.trigger("click");
    expect(wrapper.text()).toContain("注册新账号");
    const inputs = () => wrapper.findAll("input");
    await inputs()[0].setValue("newuser");
    await inputs()[1].setValue("short");
    await wrapper.find("form").trigger("submit");
    expect(wrapper.text()).toContain("密码至少需要");
    await inputs()[1].setValue("password123");
    await wrapper.find("form").trigger("submit");
    expect(wrapper.text()).toContain("请输入邀请码");
    await inputs()[2].setValue("INVITE");
    await wrapper.find("form").trigger("submit");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/register", {
      method: "POST",
      body: { username: "newuser", password: "password123", invite_code: "INVITE" },
    });
    expect(wrapper.text()).toContain("name taken");
    const back = wrapper.findAll("button").find((a) => a.text().includes("返回登录"))!;
    await back.trigger("click");
    expect(wrapper.text()).toContain("欢迎回来");
  });

  it("handles TOTP errors and back navigation", async () => {
    auth.allowRegistration = false;
    mockedApi.mockResolvedValueOnce({ totp_required: true, challenge: "c1" } as never);
    mockedApi.mockRejectedValueOnce(new Error("bad code"));
    const wrapper = mount(LoginView, { props: {}, global: { plugins: [ElementPlus] } });
    const inputs = wrapper.findAll("input");
    await inputs[0].setValue("admin");
    await inputs[1].setValue("password123");
    await wrapper.find("form").trigger("submit");
    await flushPromises();
    await wrapper.find("input").setValue("000000");
    await wrapper.find("form").trigger("submit");
    await flushPromises();
    expect(wrapper.text()).toContain("bad code");
    const back = wrapper.findAll("button").find((a) => a.text().includes("返回上一步"))!;
    await back.trigger("click");
    expect(wrapper.text()).toContain("欢迎回来");
    // Login error path and password-min-length placeholder.
    auth.passwordMinLength = 0;
    mockedApi.mockRejectedValueOnce(new Error("wrong password"));
    await wrapper.findAll("input")[0].setValue("admin");
    await wrapper.findAll("input")[1].setValue("wrong");
    await wrapper.find("form").trigger("submit");
    await flushPromises();
    expect(wrapper.text()).toContain("wrong password");
  });
});

describe("SetupView", () => {
  it("validates setup form and creates the administrator", async () => {
    mockedApi.mockResolvedValueOnce({ user: { id: 1, username: "admin", role: "admin" } } as never);
    const wrapper = mount(SetupView, { props: {}, global: { plugins: [ElementPlus] } });
    await wrapper.find("form").trigger("submit");
    expect(wrapper.text()).toContain("请填写用户名和密码");
    const inputs = wrapper.findAll("input");
    await inputs[0].setValue("admin");
    await inputs[1].setValue("short");
    await wrapper.find("form").trigger("submit");
    expect(wrapper.text()).toContain("密码至少需要");
    await inputs[1].setValue("password123");
    await inputs[2].setValue("different");
    await wrapper.find("form").trigger("submit");
    expect(wrapper.text()).toContain("两次输入的密码不一致");
    await inputs[2].setValue("password123");
    await wrapper.find("form").trigger("submit");
    await flushPromises();
    expect(mockedApi).toHaveBeenCalledWith("/setup", {
      method: "POST",
      body: { username: "admin", password: "password123" },
    });
    expect(replace).toHaveBeenCalledWith("/library");
    expect(auth.user?.username).toBe("admin");
    expect(auth.ready).toBe(true);
  });

  it("shows setup errors and handles disabled password minimum", async () => {
    auth.passwordMinLength = 0;
    mockedApi.mockRejectedValueOnce(new Error("setup failed"));
    const wrapper = mount(SetupView, { props: {}, global: { plugins: [ElementPlus] } });
    const inputs = wrapper.findAll("input");
    await inputs[0].setValue("admin");
    await inputs[1].setValue("x");
    await inputs[2].setValue("x");
    await wrapper.find("form").trigger("submit");
    await flushPromises();
    expect(wrapper.text()).toContain("setup failed");
    inputs[1].setValue("");
    await wrapper.find("form").trigger("submit");
    expect(wrapper.text()).toContain("请填写用户名和密码");
  });
});
