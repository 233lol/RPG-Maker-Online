<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { ArrowDown, Key, Lock, Monitor, Search, VideoPlay, Setting, User, SwitchButton, Document, TrendCharts, Sunny, Moon, DataAnalysis, Bell, Close, Coin } from "@element-plus/icons-vue";
import zhCn from "element-plus/es/locale/lang/zh-cn";
import enLocale from "element-plus/es/locale/lang/en";
import { auth, api } from "./api";
import type { Announcement, ManagerSession, StorageUsage } from "./types";
import { t, locale, toggleLocale } from "./i18n";
import { theme, toggleTheme } from "./theme";
import CommandPalette from "./components/CommandPalette.vue";

const route = useRoute();
const router = useRouter();
const bare = computed(() => !!route.meta.bare);
const elLocale = computed(() => (locale.value === "en" ? enLocale : zhCn));
const commandPaletteOpen = ref(false);

const passwordVisible = ref(false);
const passwordSaving = ref(false);
const passwordForm = reactive({ old_password: "", new_password: "", confirm: "" });

function openPassword() {
  passwordForm.old_password = "";
  passwordForm.new_password = "";
  passwordForm.confirm = "";
  passwordVisible.value = true;
}

async function savePassword() {
  if (!passwordForm.old_password || !passwordForm.new_password) {
    ElMessage.warning(t("请填写当前密码和新密码"));
    return;
  }
  if (passwordForm.new_password !== passwordForm.confirm) {
    ElMessage.warning(t("两次输入的新密码不一致"));
    return;
  }
  passwordSaving.value = true;
  try {
    await api("/me/password", {
      method: "POST",
      body: { old_password: passwordForm.old_password, new_password: passwordForm.new_password },
    });
    ElMessage.success(t("密码已修改，其他设备与游戏会话已退出"));
    passwordVisible.value = false;
  } catch (e: any) {
    ElMessage.error(e?.message || t("修改密码失败"));
  } finally {
    passwordSaving.value = false;
  }
}

async function logout() {
  try {
    await api("/logout", { method: "POST" });
  } catch {
    /* ignore */
  }
  auth.user = null;
  router.replace("/login");
}

function onAccountCommand(command: string) {
  switch (command) {
    case "storage":
      void openStorage();
      break;
    case "sessions":
      void openSessions();
      break;
    case "password":
      openPassword();
      break;
    case "totp":
      openTOTP();
      break;
    case "logout":
      void logout();
      break;
  }
}

const totpVisible = ref(false);
const totpLoading = ref(false);
const totpSaving = ref(false);
const totpSetup = ref<{ secret: string; otpauth_url: string; issuer: string; account: string } | null>(null);
const totpCode = ref("");
const totpPassword = ref("");
const totpRecoveryCodes = ref<string[]>([]);

function resetTOTPState() {
  totpSetup.value = null;
  totpCode.value = "";
  totpPassword.value = "";
  totpRecoveryCodes.value = [];
}

function openTOTP() {
  resetTOTPState();
  totpVisible.value = true;
}

async function startTOTPSetup() {
  totpLoading.value = true;
  try {
    const res = await api<{ secret: string; otpauth_url: string; issuer: string; account: string }>("/me/totp/setup", { method: "POST" });
    totpSetup.value = res;
    totpCode.value = "";
    totpRecoveryCodes.value = [];
  } catch (e: any) {
    ElMessage.error(e?.message || t("生成密钥失败"));
  } finally {
    totpLoading.value = false;
  }
}

async function enableTOTP() {
  if (!totpCode.value.trim()) {
    ElMessage.warning(t("请输入验证码"));
    return;
  }
  totpSaving.value = true;
  try {
    const res = await api<{ ok: boolean; recovery_codes: string[] }>("/me/totp/enable", {
      method: "POST",
      body: { code: totpCode.value.trim() },
    });
    totpRecoveryCodes.value = res.recovery_codes || [];
    totpSetup.value = null;
    if (auth.user) auth.user.totp_enabled = true;
    ElMessage.success(t("两步验证已启用"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("启用失败"));
  } finally {
    totpSaving.value = false;
  }
}

async function disableTOTP() {
  if (!totpPassword.value) {
    ElMessage.warning(t("请输入当前密码"));
    return;
  }
  totpSaving.value = true;
  try {
    await api("/me/totp/disable", { method: "POST", body: { password: totpPassword.value } });
    if (auth.user) auth.user.totp_enabled = false;
    resetTOTPState();
    ElMessage.success(t("两步验证已关闭"));
    totpVisible.value = false;
  } catch (e: any) {
    ElMessage.error(e?.message || t("关闭失败"));
  } finally {
    totpSaving.value = false;
  }
}

async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text);
    ElMessage.success(t("已复制"));
  } catch {
    ElMessage.warning(t("复制失败，请手动复制"));
  }
}

const sessionsVisible = ref(false);
const sessionsLoading = ref(false);
const sessions = ref<ManagerSession[]>([]);
const revokingId = ref<string | null>(null);

async function openSessions() {
  sessionsVisible.value = true;
  sessionsLoading.value = true;
  try {
    const res = await api<{ sessions: ManagerSession[] }>("/me/sessions");
    sessions.value = res.sessions;
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取登录设备失败"));
  } finally {
    sessionsLoading.value = false;
  }
}

function formatSessionTime(ts: number): string {
  if (!ts) return t("未知");
  const d = new Date(ts * 1000);
  return d.toLocaleString(locale.value === "en" ? "en-US" : "zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

const storageVisible = ref(false);
const storageLoading = ref(false);
const storageUsage = ref<StorageUsage | null>(null);
const storageQuota = ref(0);

function formatBytes(n: number): string {
  if (!n) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(2)} MB`;
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

async function openStorage() {
  storageVisible.value = true;
  storageLoading.value = true;
  try {
    const res = await api<{ storage: StorageUsage; quota_bytes: number }>("/me/storage");
    storageUsage.value = res.storage;
    storageQuota.value = res.quota_bytes;
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取存储占用失败"));
  } finally {
    storageLoading.value = false;
  }
}

const DISMISSED_KEY = "rmo_dismissed_announcements";
const announcements = ref<Announcement[]>([]);
const dismissedAnnouncements = ref<Record<string, number>>({});

function loadDismissedAnnouncements() {
  try {
    const raw = localStorage.getItem(DISMISSED_KEY);
    if (raw) {
      const parsed = JSON.parse(raw);
      dismissedAnnouncements.value = parsed && typeof parsed === "object" ? parsed : {};
    }
  } catch {
    dismissedAnnouncements.value = {};
  }
}

function dismissAnnouncement(a: Announcement) {
  dismissedAnnouncements.value = { ...dismissedAnnouncements.value, [String(a.id)]: a.updated_at };
  try {
    localStorage.setItem(DISMISSED_KEY, JSON.stringify(dismissedAnnouncements.value));
  } catch {
    /* ignore */
  }
}

const visibleAnnouncements = computed(() =>
  announcements.value.filter((a) => dismissedAnnouncements.value[String(a.id)] !== a.updated_at)
);

async function loadAnnouncements() {
  if (!auth.user) {
    announcements.value = [];
    return;
  }
  try {
    const res = await api<{ announcements: Announcement[] }>("/announcements");
    announcements.value = res.announcements || [];
  } catch {
    /* announcements are an enhancement; ignore fetch failures */
  }
}

watch(
  () => auth.user?.id,
  (id) => {
    if (id) {
      loadDismissedAnnouncements();
      void loadAnnouncements();
    } else {
      announcements.value = [];
    }
  },
  { immediate: true }
);

async function revokeSession(s: ManagerSession) {
  try {
    await ElMessageBox.confirm(
      `${t("确定让该设备退出登录吗？撤销后需要重新输入账号密码。")}\nIP：${s.ip || t("未知")}`,
      t("退出该设备"),
      { type: "warning", confirmButtonText: t("退出该设备"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  revokingId.value = s.id;
  try {
    await api(`/me/sessions/${s.id}`, { method: "DELETE" });
    sessions.value = sessions.value.filter((x) => x.id !== s.id);
    ElMessage.success(t("该设备已退出登录"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    revokingId.value = null;
  }
}
</script>

<template>
  <el-config-provider :locale="elLocale">
    <div v-if="bare" class="bare-shell">
      <router-view />
    </div>
    <div v-else class="shell">
      <header class="topbar">
        <router-link to="/library" class="brand">
          <span class="brand-mark">
            <svg viewBox="0 0 24 24" width="21" height="21" aria-hidden="true">
              <path
                d="M7.2 7.5h9.6a4.2 4.2 0 0 1 4.1 3.4l.7 4.1a2.8 2.8 0 0 1-4.9 2.2l-1.1-1.2H8.4l-1.1 1.2a2.8 2.8 0 0 1-4.9-2.2l.7-4.1a4.2 4.2 0 0 1 4.1-3.4Zm.3 3v1.6H5.9v1.7h1.6v1.6h1.7v-1.6h1.6v-1.7H9.2V10.5H7.5Zm8.5.2a1 1 0 1 0 0 2 1 1 0 0 0 0-2Zm-2.2 2.4a1 1 0 1 0 0 2 1 1 0 0 0 0-2Z"
                fill="currentColor"
              />
            </svg>
          </span>
          <span class="brand-text">
            <strong>RPG Maker Online</strong>
            <small>{{ t("云端游戏管理器") }}</small>
          </span>
        </router-link>

        <nav class="nav">
          <router-link to="/library" class="nav-link">
            <el-icon><VideoPlay /></el-icon>
            <span>{{ t("游戏库") }}</span>
          </router-link>
          <router-link to="/stats" class="nav-link">
            <el-icon><TrendCharts /></el-icon>
            <span>{{ t("游玩统计") }}</span>
          </router-link>
          <template v-if="auth.user?.role === 'admin'">
            <router-link to="/admin/overview" class="nav-link">
              <el-icon><DataAnalysis /></el-icon>
              <span>{{ t("管理概览") }}</span>
            </router-link>
            <router-link to="/admin/games" class="nav-link">
              <el-icon><Setting /></el-icon>
              <span>{{ t("游戏管理") }}</span>
            </router-link>
            <router-link to="/admin/announcements" class="nav-link">
              <el-icon><Bell /></el-icon>
              <span>{{ t("公告管理") }}</span>
            </router-link>
            <router-link to="/admin/users" class="nav-link">
              <el-icon><User /></el-icon>
              <span>{{ t("用户管理") }}</span>
            </router-link>
            <router-link to="/admin/audit" class="nav-link">
              <el-icon><Document /></el-icon>
              <span>{{ t("审计日志") }}</span>
            </router-link>
          </template>
        </nav>

        <div class="topbar-right">
          <el-button
            text
            circle
            class="topbar-icon-btn"
            :title="t('快速跳转（Ctrl/⌘ + K）')"
            :aria-label="t('快速跳转')"
            @click="commandPaletteOpen = true"
          >
            <el-icon :size="17"><Search /></el-icon>
          </el-button>
          <el-button
            text
            circle
            class="topbar-icon-btn lang-btn"
            :title="t('切换界面语言')"
            :aria-label="t('切换界面语言')"
            @click="toggleLocale()"
          >
            <span class="lang-glyph">{{ locale === "zh" ? "EN" : "中" }}</span>
          </el-button>
          <el-button
            text
            circle
            class="topbar-icon-btn"
            :title="t('切换主题')"
            :aria-label="t('切换主题')"
            @click="toggleTheme()"
          >
            <el-icon :size="18"><Sunny v-if="theme === 'dark'" /><Moon v-else /></el-icon>
          </el-button>

          <el-dropdown trigger="click" popper-class="account-menu-popper" @command="onAccountCommand">
            <button type="button" class="account-trigger" :aria-label="t('账号菜单')">
              <span class="avatar">{{ auth.user?.username?.slice(0, 1).toUpperCase() }}</span>
              <span class="user-name">{{ auth.user?.username }}</span>
              <span v-if="auth.user?.role === 'admin'" class="role-tag">{{ t("管理员") }}</span>
              <el-icon class="account-caret"><ArrowDown /></el-icon>
            </button>
            <template #dropdown>
              <el-dropdown-menu>
                <div class="account-menu-head">
                  <span class="avatar">{{ auth.user?.username?.slice(0, 1).toUpperCase() }}</span>
                  <div class="account-menu-identity">
                    <strong>{{ auth.user?.username }}</strong>
                    <small>{{ auth.user?.role === "admin" ? t("管理员") : t("玩家") }}</small>
                  </div>
                </div>
                <el-dropdown-item command="storage">
                  <el-icon><Coin /></el-icon>
                  <span>{{ t("存储占用") }}</span>
                </el-dropdown-item>
                <el-dropdown-item command="sessions">
                  <el-icon><Monitor /></el-icon>
                  <span>{{ t("登录设备") }}</span>
                </el-dropdown-item>
                <el-dropdown-item command="password">
                  <el-icon><Key /></el-icon>
                  <span>{{ t("修改密码") }}</span>
                </el-dropdown-item>
                <el-dropdown-item command="totp">
                  <el-icon><Lock /></el-icon>
                  <span>{{ t("两步验证") }}</span>
                  <span v-if="auth.user?.totp_enabled" class="menu-state on">{{ t("已启用") }}</span>
                  <span v-else class="menu-state">{{ t("未启用") }}</span>
                </el-dropdown-item>
                <el-dropdown-item command="logout" divided>
                  <el-icon><SwitchButton /></el-icon>
                  <span>{{ t("退出") }}</span>
                </el-dropdown-item>
              </el-dropdown-menu>
            </template>
          </el-dropdown>
        </div>
      </header>

      <main class="main">
        <div v-if="visibleAnnouncements.length" class="announcement-stack">
          <div v-for="a in visibleAnnouncements" :key="a.id" class="announcement-banner" :class="a.level">
            <el-icon class="ann-icon"><Bell /></el-icon>
            <div class="ann-body">
              <strong>{{ a.title }}</strong>
              <p>{{ a.body }}</p>
            </div>
            <button class="ann-close" :title="t('关闭')" :aria-label="t('关闭')" @click="dismissAnnouncement(a)">
              <el-icon><Close /></el-icon>
            </button>
          </div>
        </div>
        <router-view v-slot="{ Component }">
          <transition name="page" mode="out-in">
            <component :is="Component" :key="route.path" />
          </transition>
        </router-view>
      </main>

      <footer class="footer">
        RPG Maker Online · {{ t("原始游戏目录只读挂载 · 存档保存于服务端数据库") }}
      </footer>

      <el-dialog v-model="passwordVisible" :title="t('修改密码')" width="min(420px, 94vw)">
        <el-form label-position="top" @submit.prevent="savePassword">
          <el-form-item :label="t('当前密码')">
            <el-input v-model="passwordForm.old_password" type="password" show-password autocomplete="current-password" />
          </el-form-item>
          <el-form-item :label="t('新密码')">
            <el-input v-model="passwordForm.new_password" type="password" show-password autocomplete="new-password" />
          </el-form-item>
          <el-form-item :label="t('确认新密码')">
            <el-input v-model="passwordForm.confirm" type="password" show-password autocomplete="new-password" @keyup.enter="savePassword" />
          </el-form-item>
        </el-form>
        <p class="dialog-hint">{{ t("修改密码后，其他设备上的管理器登录和所有游戏运行会话会被立即退出，当前设备保持登录。") }}</p>
        <template #footer>
          <el-button @click="passwordVisible = false">{{ t("取消") }}</el-button>
          <el-button type="primary" :loading="passwordSaving" @click="savePassword">{{ t("保存新密码") }}</el-button>
        </template>
      </el-dialog>

      <el-dialog v-model="totpVisible" :title="t('两步验证（TOTP）')" width="min(520px, 94vw)" @closed="resetTOTPState">
        <template v-if="totpRecoveryCodes.length">
          <p class="dialog-hint">{{ t("请妥善保存以下恢复码。它们只能显示这一次；丢失验证器时可用恢复码登录，每个恢复码只能使用一次。") }}</p>
          <div class="recovery-codes">
            <code v-for="c in totpRecoveryCodes" :key="c">{{ c }}</code>
          </div>
          <el-button size="small" @click="copyText(totpRecoveryCodes.join('\n'))">{{ t("复制") }}</el-button>
        </template>
        <template v-else-if="auth.user?.totp_enabled">
          <p class="dialog-hint">{{ t("两步验证已启用") }} · {{ t("开启后，登录时需要输入验证器中的 6 位验证码。") }}</p>
          <el-form label-position="top" @submit.prevent="disableTOTP">
            <el-form-item :label="t('当前密码')">
              <el-input v-model="totpPassword" type="password" show-password autocomplete="current-password" />
            </el-form-item>
          </el-form>
          <p class="dialog-hint">{{ t("关闭后登录只需要密码。需要输入当前密码确认。") }}</p>
        </template>
        <template v-else-if="totpSetup">
          <p class="dialog-hint">{{ t("在验证器应用中手动添加账号，或导入下面的密钥：") }}</p>
          <div class="totp-secret">
            <div><span>{{ t("账号") }}</span><code>{{ totpSetup.account }}</code></div>
            <div><span>{{ t("密钥") }}</span><code>{{ totpSetup.secret }}</code></div>
          </div>
          <div class="totp-copy-actions">
            <el-button size="small" @click="copyText(totpSetup.secret)">{{ t("复制密钥") }}</el-button>
            <el-button size="small" @click="copyText(totpSetup.otpauth_url)">{{ t("复制 otpauth 链接") }}</el-button>
          </div>
          <el-form label-position="top" @submit.prevent="enableTOTP">
            <el-form-item :label="t('验证码（6 位）')">
              <el-input v-model="totpCode" maxlength="6" inputmode="numeric" autocomplete="one-time-code" />
            </el-form-item>
          </el-form>
        </template>
        <template v-else>
          <p class="dialog-hint">{{ t("使用 Google Authenticator、Microsoft Authenticator、1Password 等验证器应用保护账号登录。") }}</p>
          <p class="dialog-hint">{{ t("开启后，登录时需要输入验证器中的 6 位验证码。") }}</p>
        </template>
        <template #footer>
          <template v-if="totpRecoveryCodes.length">
            <el-button type="primary" @click="totpVisible = false">{{ t("我已保存恢复码") }}</el-button>
          </template>
          <template v-else-if="auth.user?.totp_enabled">
            <el-button @click="totpVisible = false">{{ t("取消") }}</el-button>
            <el-button type="danger" :loading="totpSaving" @click="disableTOTP">{{ t("关闭两步验证") }}</el-button>
          </template>
          <template v-else-if="totpSetup">
            <el-button @click="totpSetup = null">{{ t("取消") }}</el-button>
            <el-button type="primary" :loading="totpSaving" @click="enableTOTP">{{ t("验证并启用") }}</el-button>
          </template>
          <template v-else>
            <el-button @click="totpVisible = false">{{ t("取消") }}</el-button>
            <el-button type="primary" :loading="totpLoading" @click="startTOTPSetup">{{ t("开始设置") }}</el-button>
          </template>
        </template>
      </el-dialog>

      <el-dialog v-model="storageVisible" :title="t('我的存储占用')" width="min(460px, 94vw)">
        <div v-if="storageLoading && !storageUsage" class="dialog-hint">{{ t("正在读取…") }}</div>
        <template v-else-if="storageUsage">
          <p class="dialog-hint">
            {{ t("配额按当前有效云端存档计算：{n} / {q}", { n: formatBytes(storageUsage.save_bytes), q: storageQuota > 0 ? formatBytes(storageQuota) : t("不限") }) }}
          </p>
          <div class="storage-rows">
            <div><span>{{ t("有效云端存档") }}</span><strong>{{ storageUsage.save_count }} · {{ formatBytes(storageUsage.save_bytes) }}</strong></div>
            <div><span>{{ t("历史版本") }}</span><strong>{{ storageUsage.revision_count }} · {{ formatBytes(storageUsage.revision_bytes) }}</strong></div>
            <div><span>{{ t("存档快照") }}</span><strong>{{ storageUsage.snapshot_count }} · {{ formatBytes(storageUsage.snapshot_bytes) }}</strong></div>
            <div><span>{{ t("插件存储") }}</span><strong>{{ storageUsage.plugin_count }} · {{ formatBytes(storageUsage.plugin_bytes) }}</strong></div>
            <div class="total"><span>{{ t("逻辑占用合计") }}</span><strong>{{ formatBytes(storageUsage.total_bytes) }}</strong></div>
          </div>
          <p class="dialog-hint">{{ t("历史版本、快照与插件存储按逻辑大小统计；相同内容块在数据库中只保存一份。") }}</p>
        </template>
        <template #footer>
          <el-button @click="storageVisible = false">{{ t("关闭") }}</el-button>
        </template>
      </el-dialog>

      <el-dialog v-model="sessionsVisible" :title="t('登录设备')" width="min(640px, 94vw)">
        <p class="dialog-hint sessions-hint">
          {{ t("以下为当前账号未过期的管理器登录会话。撤销后该设备需要重新登录；修改密码会退出其他全部设备及所有游戏运行会话。") }}
        </p>
        <div v-if="sessionsLoading" class="sessions-empty">{{ t("正在读取…") }}</div>
        <div v-else-if="!sessions.length" class="sessions-empty">{{ t("暂无登录会话") }}</div>
        <div v-else class="session-list">
          <div v-for="s in sessions" :key="s.id" class="session-item" :class="{ current: s.current }">
            <div class="session-main">
              <div class="session-title">
                <span class="session-ua">{{ s.user_agent || t("未知浏览器 / 客户端") }}</span>
                <span v-if="s.current" class="current-tag">{{ t("当前设备") }}</span>
              </div>
              <div class="session-meta">
                <span>{{ t("IP：") }}{{ s.ip || t("未知") }}</span>
                <span>{{ t("登录：") }}{{ formatSessionTime(s.created_at) }}</span>
                <span>{{ t("最近活跃：") }}{{ formatSessionTime(s.last_seen_at || s.created_at) }}</span>
              </div>
            </div>
            <el-button
              v-if="!s.current"
              size="small"
              type="danger"
              plain
              :loading="revokingId === s.id"
              @click="revokeSession(s)"
            >
              {{ t("退出该设备") }}
            </el-button>
          </div>
        </div>
        <template #footer>
          <el-button @click="sessionsVisible = false">{{ t("关闭") }}</el-button>
        </template>
      </el-dialog>
      <CommandPalette v-model="commandPaletteOpen" />
    </div>
  </el-config-provider>
</template>

<style scoped>
.announcement-stack {
  width: 100%;
  max-width: 1260px;
  margin: 0 auto;
  padding: 18px 28px 0;
  padding-left: max(28px, env(safe-area-inset-left));
  padding-right: max(28px, env(safe-area-inset-right));
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.announcement-banner {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 11px 13px;
  border-radius: 13px;
  border: 1px solid rgba(127, 143, 255, 0.28);
  background: rgba(127, 143, 255, 0.1);
  color: var(--text);
}
.announcement-banner.success {
  border-color: rgba(92, 201, 142, 0.32);
  background: rgba(92, 201, 142, 0.1);
}
.announcement-banner.warning {
  border-color: rgba(255, 182, 92, 0.34);
  background: rgba(255, 182, 92, 0.1);
}
.announcement-banner.error {
  border-color: rgba(255, 123, 134, 0.36);
  background: rgba(255, 123, 134, 0.11);
}
.ann-icon {
  flex: none;
  margin-top: 2px;
  color: var(--accent);
  font-size: 16px;
}
.announcement-banner.success .ann-icon {
  color: #6fd49a;
}
.announcement-banner.warning .ann-icon {
  color: var(--warn);
}
.announcement-banner.error .ann-icon {
  color: var(--danger);
}
.ann-body {
  flex: 1;
  min-width: 0;
}
.ann-body strong {
  display: block;
  font-size: 13.5px;
  line-height: 1.45;
}
.ann-body p {
  margin: 3px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.ann-close {
  flex: none;
  display: grid;
  place-items: center;
  width: 26px;
  height: 26px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--muted);
  cursor: pointer;
  transition: all 0.15s ease;
}
.ann-close:hover {
  color: var(--text);
  background: rgba(255, 255, 255, 0.08);
}
@media (max-width: 720px) {
  .announcement-stack {
    padding: 14px 14px 0;
  }
}
.sessions-hint {
  margin: 0 0 14px;
}
.sessions-empty {
  padding: 28px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
.session-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  max-height: 52vh;
  overflow-y: auto;
}
.session-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: rgba(8, 10, 18, 0.28);
}
.session-item.current {
  border-color: rgba(143, 162, 255, 0.45);
}
.session-main {
  min-width: 0;
  flex: 1;
}
.session-title {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.session-ua {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 13px;
  font-weight: 600;
}
.current-tag {
  flex: none;
  padding: 2px 7px;
  border-radius: 99px;
  font-size: 10.5px;
  font-weight: 700;
  color: #b8c4ff;
  background: rgba(143, 162, 255, 0.16);
  border: 1px solid rgba(143, 162, 255, 0.3);
}
.session-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
  margin-top: 5px;
  color: var(--muted);
  font-size: 12px;
}
.recovery-codes {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  margin: 14px 0;
  padding: 12px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: rgba(8, 10, 18, 0.28);
}
.recovery-codes code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13.5px;
  letter-spacing: 0.04em;
  text-align: center;
  user-select: all;
}
.totp-secret {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 12px 0 10px;
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: rgba(8, 10, 18, 0.28);
}
.totp-secret > div {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.totp-secret span {
  flex: none;
  width: 52px;
  color: var(--muted);
  font-size: 12px;
}
.totp-secret code {
  min-width: 0;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  word-break: break-all;
  user-select: all;
}
.totp-copy-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
}
.storage-rows {
  display: flex;
  flex-direction: column;
  gap: 9px;
  margin: 12px 0;
  padding: 13px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: rgba(8, 10, 18, 0.28);
}
.storage-rows > div {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  color: var(--muted);
  font-size: 12.5px;
}
.storage-rows strong {
  color: var(--text);
  font-weight: 600;
  text-align: right;
}
.storage-rows .total {
  padding-top: 9px;
  border-top: 1px solid var(--line);
  color: var(--text);
}
</style>
