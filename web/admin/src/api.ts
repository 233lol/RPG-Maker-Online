import { reactive } from "vue";
import { locale, t } from "./i18n";
import type { User } from "./types";

export const auth = reactive({
  user: null as User | null,
  needsSetup: false,
  allowRegistration: false,
  registerInviteRequired: false,
  passwordMinLength: 8,
  ready: false,
});

let unauthorizedHandler: (() => void) | null = null;
export function setUnauthorizedHandler(fn: () => void) {
  unauthorizedHandler = fn;
}

interface StatusResponse {
  needs_setup: boolean;
  user: User | null;
  allow_registration: boolean;
  register_invite_required?: boolean;
  password_min_length?: number;
}

export async function refreshStatus(force = false): Promise<void> {
  if (auth.ready && !force) return;
  const res = await fetch("/api/v1/status", { credentials: "same-origin" });
  if (!res.ok) throw new Error(t("无法连接服务器"));
  const data = (await res.json()) as StatusResponse;
  auth.needsSetup = data.needs_setup;
  auth.user = data.user;
  auth.allowRegistration = data.allow_registration;
  auth.registerInviteRequired = data.register_invite_required === true;
  if (typeof data.password_min_length === "number") auth.passwordMinLength = data.password_min_length;
  auth.ready = true;
}

type ApiOptions = Omit<RequestInit, "body"> & { body?: any };

export async function api<T>(path: string, opts: ApiOptions = {}): Promise<T> {
  const headers = new Headers(opts.headers || {});
  headers.set("Accept-Language", locale.value === "en" ? "en" : locale.value === "zh-TW" ? "zh-TW" : "zh-CN");
  let body: BodyInit | undefined = opts.body;
  if (
    body &&
    !(body instanceof FormData) &&
    !(body instanceof Blob) &&
    !(body instanceof ArrayBuffer) &&
    !ArrayBuffer.isView(body) &&
    typeof body !== "string"
  ) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(body);
  }
  let res: Response;
  try {
    res = await fetch("/api/v1" + path, {
      credentials: "same-origin",
      ...opts,
      headers,
      body,
    });
  } catch {
    throw new Error(t("无法连接服务器，请检查网络或服务是否运行"));
  }
  const text = await res.text();
  let data: any = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = text;
    }
  }
  if (!res.ok) {
    if (res.status === 401 && path !== "/login" && path !== "/login/totp") {
      auth.user = null;
      unauthorizedHandler?.();
    }
    const err = new Error((data && data.error) || t("请求失败 ({status})", { status: res.status })) as Error & {
      code?: string;
      status?: number;
    };
    err.code = data && data.code;
    err.status = res.status;
    throw err;
  }
  return data as T;
}

export function onUnauthorized(fn: () => void) {
  setUnauthorizedHandler(fn);
}
