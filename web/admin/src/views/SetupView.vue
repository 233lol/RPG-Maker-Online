<script setup lang="ts">
import { computed, reactive, ref } from "vue";
import { useRouter } from "vue-router";
import { api, auth } from "../api";
import type { User } from "../types";
import { t } from "../i18n";

const router = useRouter();
const form = reactive({ username: "", password: "", confirm: "" });
const loading = ref(false);
const error = ref("");
const passwordPlaceholder = computed(() =>
  auth.passwordMinLength > 0 ? t("至少 {n} 位", { n: auth.passwordMinLength }) : t("请输入密码")
);

async function submit() {
  error.value = "";
  if (!form.username.trim() || !form.password) {
    error.value = t("请填写用户名和密码");
    return;
  }
  if (!form.password) {
    error.value = t("请输入密码");
    return;
  }
  if (auth.passwordMinLength > 0 && form.password.length < auth.passwordMinLength) {
    error.value = t("密码至少需要 {n} 位", { n: auth.passwordMinLength });
    return;
  }
  if (form.password !== form.confirm) {
    error.value = t("两次输入的密码不一致");
    return;
  }
  loading.value = true;
  try {
    const res = await api<{ user: User }>("/setup", {
      method: "POST",
      body: { username: form.username.trim(), password: form.password },
    });
    auth.user = res.user;
    auth.needsSetup = false;
    auth.ready = true;
    router.replace("/library");
  } catch (e: any) {
    error.value = e?.message || t("初始化失败");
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

    <h1>{{ t("初始化管理员账号") }}</h1>
    <p class="lead">{{ t("这是首次启动。创建一个管理员账号，用于管理游戏库、扫描游戏和创建其他玩家账号。") }}</p>

    <div v-if="error" class="auth-error" role="alert">{{ error }}</div>
    <el-form label-position="top" @submit.prevent="submit">
      <el-form-item :label="t('管理员用户名')">
        <el-input
          v-model="form.username"
          size="large"
          :placeholder="t('3-32 位字母、数字、下划线、横线或点')"
          autocomplete="username"
          autofocus
        />
      </el-form-item>
      <el-form-item :label="t('密码')">
        <el-input
          v-model="form.password"
          size="large"
          type="password"
          show-password
          :placeholder="passwordPlaceholder"
          autocomplete="new-password"
        />
      </el-form-item>
      <el-form-item :label="t('确认密码')">
        <el-input
          v-model="form.confirm"
          size="large"
          type="password"
          show-password
          :placeholder="t('再次输入密码')"
          autocomplete="new-password"
        />
      </el-form-item>
      <el-button type="primary" native-type="submit" :loading="loading">{{ t("创建并进入游戏库") }}</el-button>
    </el-form>
    <div class="auth-foot">{{ t("游戏原文件不会被修改，存档会保存在服务端数据库中。") }}</div>
  </div>
</template>
