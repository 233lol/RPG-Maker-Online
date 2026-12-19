<script setup lang="ts">
import { computed, reactive, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { api, auth, refreshStatus } from "../api";
import type { User } from "../types";
import { t } from "../i18n";

const route = useRoute();
const router = useRouter();
const mode = ref<"login" | "register">("login");
const form = reactive({ username: "", password: "" });
const loading = ref(false);
const error = ref("");
const showRegister = computed(() => auth.allowRegistration);

async function submit() {
  error.value = "";
  if (!form.username.trim() || !form.password) {
    error.value = t("请填写用户名和密码");
    return;
  }
  if (mode.value === "register" && !form.password) {
    error.value = t("请输入密码");
    return;
  }
  loading.value = true;
  try {
    const res = await api<{ user: User }>(mode.value === "login" ? "/login" : "/register", {
      method: "POST",
      body: { username: form.username.trim(), password: form.password },
    });
    auth.user = res.user;
    auth.needsSetup = false;
    await refreshStatus(true).catch(() => undefined);
    const redirect = typeof route.query.redirect === "string" && route.query.redirect.startsWith("/") ? route.query.redirect : "/library";
    router.replace(redirect);
  } catch (e: any) {
    error.value = e?.message || t("操作失败");
  } finally {
    loading.value = false;
  }
}
</script>

<template>
  <div class="auth-card">
    <div class="auth-brand">
      <span class="brand-mark">
        <svg viewBox="0 0 24 24" width="21" height="21" aria-hidden="true">
          <path
            d="M7.2 7.5h9.6a4.2 4.2 0 0 1 4.1 3.4l.7 4.1a2.8 2.8 0 0 1-4.9 2.2l-1.1-1.2H8.4l-1.1 1.2a2.8 2.8 0 0 1-4.9-2.2l.7-4.1a4.2 4.2 0 0 1 4.1-3.4Zm.3 3v1.6H5.9v1.7h1.6v1.6h1.7v-1.6h1.6v-1.7H9.2V10.5H7.5Zm8.5.2a1 1 0 1 0 0 2 1 1 0 0 0 0-2Zm-2.2 2.4a1 1 0 1 0 0 2 1 1 0 0 0 0-2Z"
            fill="currentColor"
          />
        </svg>
      </span>
      <div class="brand-text">
        <strong>RPG Maker Online</strong>
        <small>{{ t("云端游戏管理器") }}</small>
      </div>
    </div>

    <h1>{{ mode === "login" ? t("欢迎回来") : t("注册新账号") }}</h1>
    <p class="lead">
      {{ mode === "login" ? t("登录后即可在浏览器中运行 RPG Maker MV / MZ 游戏，并从任意设备继续你的云端存档。") : t("注册后即可游玩游戏库中的游戏，存档按账号隔离保存在服务端。") }}
    </p>

    <div v-if="error" class="auth-error">{{ error }}</div>
    <el-form label-position="top" @submit.prevent="submit">
      <el-form-item :label="t('用户名')">
        <el-input v-model="form.username" size="large" :placeholder="t('用户名')" autocomplete="username" autofocus />
      </el-form-item>
      <el-form-item :label="t('密码')">
        <el-input
          v-model="form.password"
          size="large"
          type="password"
          show-password
          :placeholder="mode === 'register' ? t('请输入密码') : t('密码')"
          :autocomplete="mode === 'login' ? 'current-password' : 'new-password'"
        />
      </el-form-item>
      <el-button type="primary" native-type="submit" :loading="loading">
        {{ mode === "login" ? t("登录") : t("注册并登录") }}
      </el-button>
    </el-form>

    <div v-if="showRegister" class="auth-switch">
      <template v-if="mode === 'login'">
        {{ t("还没有账号？") }}<a @click="mode = 'register'; error = ''">{{ t("立即注册") }}</a>
      </template>
      <template v-else>
        {{ t("已有账号？") }}<a @click="mode = 'login'; error = ''">{{ t("返回登录") }}</a>
      </template>
    </div>
    <div class="auth-foot">{{ t("存档自动保存到服务端数据库，换浏览器也能继续游玩。") }}</div>
  </div>
</template>
