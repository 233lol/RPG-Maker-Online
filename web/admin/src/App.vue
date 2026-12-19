<script setup lang="ts">
import { computed } from "vue";
import { useRoute, useRouter } from "vue-router";
import { VideoPlay, Setting, User, SwitchButton } from "@element-plus/icons-vue";
import { auth, api } from "./api";

const route = useRoute();
const router = useRouter();
const bare = computed(() => !!route.meta.bare);

async function logout() {
  try {
    await api("/logout", { method: "POST" });
  } catch {
    /* ignore */
  }
  auth.user = null;
  router.replace("/login");
}
</script>

<template>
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
          <small>云端游戏管理器</small>
        </span>
      </router-link>

      <nav class="nav">
        <router-link to="/library" class="nav-link">
          <el-icon><VideoPlay /></el-icon>
          <span>游戏库</span>
        </router-link>
        <template v-if="auth.user?.role === 'admin'">
          <router-link to="/admin/games" class="nav-link">
            <el-icon><Setting /></el-icon>
            <span>游戏管理</span>
          </router-link>
          <router-link to="/admin/users" class="nav-link">
            <el-icon><User /></el-icon>
            <span>用户管理</span>
          </router-link>
        </template>
      </nav>

      <div class="topbar-right">
        <div class="user-chip" :title="auth.user?.role === 'admin' ? '管理员' : '玩家'">
          <span class="avatar">{{ auth.user?.username?.slice(0, 1).toUpperCase() }}</span>
          <span class="user-name">{{ auth.user?.username }}</span>
          <span v-if="auth.user?.role === 'admin'" class="role-tag">管理员</span>
        </div>
        <el-button text class="logout-btn" @click="logout">
          <el-icon><SwitchButton /></el-icon>
          <span>退出</span>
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
      RPG Maker Online · 原始游戏目录只读挂载 · 存档保存于服务端数据库
    </footer>
  </div>
</template>
