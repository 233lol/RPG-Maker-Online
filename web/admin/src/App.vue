<script setup lang="ts">
import { computed, reactive, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { Key, Monitor, VideoPlay, Setting, User, SwitchButton, Document, TrendCharts, Sunny, Moon } from "@element-plus/icons-vue";
import zhCn from "element-plus/es/locale/lang/zh-cn";
import enLocale from "element-plus/es/locale/lang/en";
import { auth, api } from "./api";
import type { ManagerSession } from "./types";
import { t, locale, toggleLocale } from "./i18n";
import { theme, toggleTheme } from "./theme";

const route = useRoute();
const router = useRouter();
const bare = computed(() => !!route.meta.bare);
const elLocale = computed(() => (locale.value === "en" ? enLocale : zhCn));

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
            <router-link to="/admin/games" class="nav-link">
              <el-icon><Setting /></el-icon>
              <span>{{ t("游戏管理") }}</span>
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
          <div class="user-chip" :title="auth.user?.role === 'admin' ? t('管理员') : t('玩家')">
            <span class="avatar">{{ auth.user?.username?.slice(0, 1).toUpperCase() }}</span>
            <span class="user-name">{{ auth.user?.username }}</span>
            <span v-if="auth.user?.role === 'admin'" class="role-tag">{{ t("管理员") }}</span>
          </div>
          <el-button text class="pw-btn" :title="t('切换界面语言')" @click="toggleLocale()">
            <span>{{ locale === "zh" ? "EN" : "中文" }}</span>
          </el-button>
          <el-button text class="pw-btn" :title="t('切换主题')" @click="toggleTheme()">
            <el-icon><Sunny v-if="theme === 'dark'" /><Moon v-else /></el-icon>
            <span>{{ theme === "dark" ? t("浅色") : t("深色") }}</span>
          </el-button>
          <el-button text class="pw-btn device-btn" :title="t('登录设备')" @click="openSessions">
            <el-icon><Monitor /></el-icon>
            <span>{{ t("登录设备") }}</span>
          </el-button>
          <el-button text class="pw-btn" :title="t('修改密码')" @click="openPassword">
            <el-icon><Key /></el-icon>
            <span>{{ t("修改密码") }}</span>
          </el-button>
          <el-button text class="logout-btn" @click="logout">
            <el-icon><SwitchButton /></el-icon>
            <span>{{ t("退出") }}</span>
          </el-button>
        </div>
      </header>

      <main class="main">
        <router-view v-slot="{ Component }">
          <transition name="page" mode="out-in">
            <component :is="Component" :key="route.fullPath" />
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
    </div>
  </el-config-provider>
</template>

<style scoped>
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
</style>
