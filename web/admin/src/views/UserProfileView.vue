<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRoute } from "vue-router";
import { ElMessage } from "element-plus";
import { Refresh, Warning, Edit, Clock, VideoPlay, StarFilled, Files, Trophy, Upload, Delete } from "@element-plus/icons-vue";
import { api, auth } from "../api";
import type { UserProfile } from "../types";
import { t } from "../i18n";
import { formatDate, formatDateTime, formatDuration } from "../format";
import { gameStatusLabel, gameStatusTagType } from "../game_status";
import UserAchievements from "../components/UserAchievements.vue";

const route = useRoute();
const userId = Number(route.params.id);
const profile = ref<UserProfile | null>(null);
const loading = ref(true);
const error = ref("");
const editing = ref(false);
const bioDraft = ref("");
const displayNameDraft = ref("");
const savingBio = ref(false);
const failedIcons = ref<Record<number, boolean>>({});
const avatarInput = ref<HTMLInputElement | null>(null);
const avatarUploading = ref(false);

const isSelf = computed(() => auth.user?.id === userId);
const roleLabel = computed(() => (profile.value?.role === "admin" ? t("管理员") : t("玩家")));
const initial = computed(() => (profile.value?.display_name || profile.value?.username || "?").slice(0, 1).toUpperCase());

async function load() {
  loading.value = true;
  error.value = "";
  try {
    profile.value = await api<UserProfile>(`/users/${userId}/profile`);
  } catch (e: any) {
    error.value = e?.message || t("读取用户资料失败");
  } finally {
    loading.value = false;
  }
}

function startEditBio() {
  bioDraft.value = profile.value?.bio || "";
  displayNameDraft.value = profile.value?.display_name || "";
  editing.value = true;
}

function cancelEditBio() {
  editing.value = false;
}

async function saveBio() {
  savingBio.value = true;
  try {
    const res = await api<{ user: { bio: string; display_name?: string } }>("/me/profile", {
      method: "PATCH",
      body: { bio: bioDraft.value, display_name: displayNameDraft.value },
    });
    if (profile.value) {
      profile.value.bio = res.user.bio;
      profile.value.display_name = res.user.display_name || "";
    }
    if (auth.user) {
      auth.user.bio = res.user.bio;
      auth.user.display_name = res.user.display_name || "";
    }
    editing.value = false;
    ElMessage.success(t("个人简介已保存"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存个人简介失败"));
  } finally {
    savingBio.value = false;
  }
}

function pickAvatar() {
  avatarInput.value?.click();
}

async function uploadAvatar(event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  if (file.size > 1024 * 1024) {
    ElMessage.error(t("头像图片不能超过 1 MB"));
    return;
  }
  const fd = new FormData();
  fd.append("avatar", file, file.name);
  avatarUploading.value = true;
  try {
    const res = await api<{ user: { avatar_updated_at?: number } }>("/me/avatar", { method: "POST", body: fd });
    const ts = res.user?.avatar_updated_at || Date.now();
    if (profile.value) profile.value.avatar_updated_at = ts;
    if (auth.user) auth.user.avatar_updated_at = ts;
    ElMessage.success(t("头像已更新"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("更新头像失败"));
  } finally {
    avatarUploading.value = false;
  }
}

async function removeAvatar() {
  avatarUploading.value = true;
  try {
    const res = await api<{ user: { avatar_updated_at?: number } }>("/me/avatar", { method: "DELETE" });
    const ts = res.user?.avatar_updated_at || Date.now();
    if (profile.value) profile.value.avatar_updated_at = ts;
    if (auth.user) auth.user.avatar_updated_at = ts;
    ElMessage.success(t("头像已移除"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("移除头像失败"));
  } finally {
    avatarUploading.value = false;
  }
}

onMounted(() => void load());
</script>

<template>
  <div class="page profile-page">
    <div class="page-head">
      <div>
        <p class="eyebrow">PROFILE</p>
        <h1>{{ t("用户资料") }}</h1>
        <p class="sub">{{ t("查看玩家的游玩统计、个人成就、游玩过的游戏与评价记录。") }}</p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()"
          ><el-icon><Refresh /></el-icon
        ></el-button>
      </div>
    </div>

    <div v-if="error && !profile" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取用户资料失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-else-if="loading && !profile" class="panel state-box">
      <el-icon class="is-loading" :size="28"><Refresh /></el-icon>
      <div class="muted">{{ t("正在读取…") }}</div>
    </div>

    <template v-else-if="profile">
      <section class="panel profile-header">
        <div class="profile-avatar-wrap">
          <span class="profile-avatar" aria-hidden="true">
            <img v-if="profile.avatar_updated_at" :src="`/api/v1/users/${profile.id}/avatar?v=${profile.avatar_updated_at}`" alt="" />
            <template v-else>{{ initial }}</template>
          </span>
          <template v-if="isSelf">
            <input
              ref="avatarInput"
              type="file"
              accept="image/png,image/jpeg,image/gif,image/webp"
              class="avatar-file-input"
              :aria-label="t('上传头像')"
              @change="uploadAvatar"
            />
            <div class="avatar-actions">
              <el-button size="small" :loading="avatarUploading" @click="pickAvatar">
                <el-icon><Upload /></el-icon>
                <span>{{ profile.avatar_updated_at ? t("更换头像") : t("上传头像") }}</span>
              </el-button>
              <el-button v-if="profile.avatar_updated_at" size="small" type="danger" plain :loading="avatarUploading" @click="removeAvatar">
                <el-icon><Delete /></el-icon>
                <span>{{ t("移除头像") }}</span>
              </el-button>
            </div>
          </template>
        </div>
        <div class="profile-main">
          <div class="profile-title">
            <h2>{{ profile.display_name || profile.username }}</h2>
            <span v-if="profile.display_name" class="profile-handle">@{{ profile.username }}</span>
            <span class="profile-role" :class="{ admin: profile.role === 'admin' }">{{ roleLabel }}</span>
            <span v-if="isSelf" class="profile-me">{{ t("这是你") }}</span>
          </div>
          <p class="profile-joined">{{ t("加入时间：{time}", { time: formatDate(profile.created_at) }) }}</p>
          <template v-if="!editing">
            <p v-if="profile.bio" class="profile-bio">{{ profile.bio }}</p>
            <p v-else class="profile-bio muted">{{ isSelf ? t("还没有填写个人简介。") : t("该玩家还没有填写个人简介。") }}</p>
            <el-button v-if="isSelf" size="small" @click="startEditBio">
              <el-icon><Edit /></el-icon>
              <span>{{ t("编辑简介") }}</span>
            </el-button>
          </template>
          <template v-else>
            <el-input
              v-model="displayNameDraft"
              maxlength="50"
              show-word-limit
              class="display-name-input"
              :aria-label="t('显示名称')"
              :placeholder="t('显示名称（可选，最多 50 个字符）')"
            />
            <el-input
              v-model="bioDraft"
              type="textarea"
              :rows="3"
              maxlength="500"
              show-word-limit
              :aria-label="t('个人简介')"
              :placeholder="t('介绍一下你自己…')"
            />
            <div class="bio-actions">
              <el-button size="small" :disabled="savingBio" @click="cancelEditBio">{{ t("取消") }}</el-button>
              <el-button size="small" type="primary" :loading="savingBio" @click="saveBio">{{ t("保存简介") }}</el-button>
            </div>
          </template>
        </div>
      </section>

      <section class="profile-stats">
        <div class="stat-card panel">
          <span class="stat-icon"
            ><el-icon><Clock /></el-icon
          ></span>
          <div>
            <div class="stat-value small">{{ formatDuration(profile.stats.total_playtime_seconds) }}</div>
            <div class="stat-label">{{ t("累计游玩") }}</div>
          </div>
        </div>
        <div class="stat-card panel">
          <span class="stat-icon green"
            ><el-icon><VideoPlay /></el-icon
          ></span>
          <div>
            <div class="stat-value">{{ profile.stats.games_played }}</div>
            <div class="stat-label">{{ t("玩过的游戏") }}</div>
          </div>
        </div>
        <div class="stat-card panel">
          <span class="stat-icon purple"
            ><el-icon><Trophy /></el-icon
          ></span>
          <div>
            <div class="stat-value">{{ profile.stats.games_completed }}</div>
            <div class="stat-label">{{ t("已通关") }}</div>
          </div>
        </div>
        <div class="stat-card panel">
          <span class="stat-icon amber"
            ><el-icon><StarFilled /></el-icon
          ></span>
          <div>
            <div class="stat-value">{{ profile.stats.favorites }}</div>
            <div class="stat-label">{{ t("收藏") }}</div>
          </div>
        </div>
        <div class="stat-card panel">
          <span class="stat-icon"
            ><el-icon><Files /></el-icon
          ></span>
          <div>
            <div class="stat-value">{{ profile.stats.reviews }}</div>
            <div class="stat-label">{{ t("游戏评价") }}</div>
          </div>
        </div>
        <div class="stat-card panel">
          <span class="stat-icon green"
            ><el-icon><Trophy /></el-icon
          ></span>
          <div>
            <div class="stat-value">{{ profile.stats.achievements_unlocked }} / {{ profile.stats.achievements_total }}</div>
            <div class="stat-label">{{ t("成就") }}</div>
          </div>
        </div>
      </section>

      <section class="panel profile-section">
        <h2>{{ t("常玩的游戏") }}</h2>
        <div v-if="!profile.games.length" class="profile-empty">{{ t("还没有可展示的游玩记录。") }}</div>
        <div v-else class="profile-games">
          <article v-for="g in profile.games" :key="g.id" class="profile-game">
            <router-link :to="`/games/${g.id}`" class="profile-game-cover" :class="`v${g.id % 5}`">
              <img
                v-if="g.has_icon && !failedIcons[g.id]"
                :src="`/api/v1/games/${g.id}/icon`"
                :alt="g.name"
                loading="lazy"
                @error="failedIcons[g.id] = true"
              />
              <span v-else aria-hidden="true">{{ g.name.slice(0, 1).toUpperCase() }}</span>
            </router-link>
            <div class="profile-game-main">
              <router-link :to="`/games/${g.id}`" class="profile-game-name">{{ g.name }}</router-link>
              <div class="profile-game-meta">
                <span class="engine-chip">{{ g.engine.toUpperCase() }}</span>
                <span v-if="g.status" class="status-chip" :class="gameStatusTagType(g.status)">{{ gameStatusLabel(g.status) }}</span>
                <span v-if="g.favorite" class="fav-mark" :title="t('已收藏')"
                  ><el-icon><StarFilled /></el-icon
                ></span>
                <span>{{ t("游玩") }} {{ formatDuration(g.playtime_seconds) }}</span>
                <span v-if="g.play_count">{{ t("启动") }} {{ g.play_count }}</span>
                <span v-if="g.last_played_at">{{ t("最近") }} {{ formatDateTime(g.last_played_at) }}</span>
              </div>
              <div v-if="g.status === 'completed' && g.status_updated_at" class="profile-game-sub">
                {{ t("通关时间：{time}", { time: formatDateTime(g.status_updated_at) }) }}
              </div>
            </div>
          </article>
        </div>
      </section>

      <UserAchievements :achievements="profile.achievements" />

      <section class="panel profile-section">
        <h2>{{ t("游戏评价") }}</h2>
        <div v-if="!profile.reviews.length" class="profile-empty">{{ t("还没有发表过游戏评价。") }}</div>
        <div v-else class="profile-reviews">
          <article v-for="rev in profile.reviews" :key="rev.game_id" class="profile-review">
            <div class="profile-review-head">
              <router-link :to="`/games/${rev.game_id}`" class="profile-game-name">{{ rev.game_name }}</router-link>
              <span class="review-stars" :aria-label="t('{n} 星评价', { n: rev.rating })"
                >{{ "★".repeat(rev.rating) }}{{ "☆".repeat(Math.max(0, 5 - rev.rating)) }}</span
              >
              <span class="review-date">{{ formatDateTime(rev.updated_at) }}</span>
            </div>
            <p v-if="rev.comment" class="review-text">{{ rev.comment }}</p>
          </article>
        </div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.profile-header {
  display: flex;
  gap: 18px;
  align-items: flex-start;
  padding: 22px;
  margin-bottom: 16px;
}
.profile-avatar-wrap {
  flex: none;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  width: 128px;
}
.profile-avatar {
  display: grid;
  place-items: center;
  width: 72px;
  height: 72px;
  border-radius: 50%;
  overflow: hidden;
  font-size: 30px;
  font-weight: 800;
  color: #fff;
  background: var(--cover-v0);
}
.profile-avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}
.avatar-file-input {
  display: none;
}
.avatar-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 6px;
}
.avatar-actions .el-button + .el-button {
  margin-left: 0;
}
.profile-main {
  flex: 1;
  min-width: 0;
}
.profile-title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.profile-title h2 {
  margin: 0;
  font-size: 22px;
  word-break: break-word;
}
.profile-role,
.profile-me {
  padding: 2px 8px;
  border-radius: 99px;
  font-size: 11.5px;
  font-weight: 600;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
}
.profile-role.admin {
  color: var(--rating);
  background: var(--warn-soft);
  border-color: var(--warn-border);
}
.profile-me {
  color: var(--success-text);
  background: var(--success-soft);
  border-color: var(--success-border);
}
.profile-joined {
  margin: 4px 0 10px;
  color: var(--muted);
  font-size: 12.5px;
}
.profile-bio {
  margin: 0 0 10px;
  white-space: pre-line;
  word-break: break-word;
  line-height: 1.65;
  font-size: 13.5px;
}
.profile-bio.muted {
  color: var(--muted);
}
.bio-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 10px;
}
.profile-stats {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 12px;
  margin-bottom: 16px;
}
.stat-card {
  display: flex;
  align-items: center;
  gap: 11px;
  padding: 14px;
  border-radius: 14px;
}
.stat-icon {
  display: grid;
  place-items: center;
  flex: none;
  width: 36px;
  height: 36px;
  border-radius: 10px;
  font-size: 16px;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
}
.stat-icon.green {
  color: var(--success-text);
  background: var(--success-soft);
  border-color: var(--success-border);
}
.stat-icon.amber {
  color: var(--rating);
  background: var(--warn-soft);
  border-color: var(--warn-border);
}
.stat-icon.purple {
  color: var(--purple);
  background: var(--purple-soft);
  border-color: var(--purple-border);
}
.stat-value {
  font-size: 20px;
  font-weight: 800;
  line-height: 1.25;
  white-space: nowrap;
}
.stat-value.small {
  font-size: 13px;
}
.stat-label {
  margin-top: 2px;
  color: var(--faint);
  font-size: 11.5px;
}
.profile-section {
  padding: 18px 20px;
  margin-top: 18px;
}
.profile-section h2 {
  margin: 0 0 12px;
  font-size: 17px;
}
.profile-empty {
  padding: 14px 0;
  color: var(--muted);
  font-size: 13px;
}
.profile-games {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
  gap: 12px;
}
.profile-game {
  display: flex;
  gap: 12px;
  padding: 10px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
}
.profile-game-cover {
  flex: none;
  display: grid;
  place-items: center;
  width: 58px;
  height: 58px;
  border-radius: 10px;
  overflow: hidden;
  color: #fff;
  font-size: 24px;
  font-weight: 800;
  background: var(--cover-v0);
}
.profile-game-cover.v1 {
  background: var(--cover-v1);
}
.profile-game-cover.v2 {
  background: var(--cover-v2);
}
.profile-game-cover.v3 {
  background: var(--cover-v3);
}
.profile-game-cover.v4 {
  background: var(--cover-v4);
}
.profile-game-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.profile-game-main {
  min-width: 0;
  flex: 1;
}
.profile-game-name {
  color: var(--text);
  font-weight: 700;
  font-size: 13.5px;
  text-decoration: none;
  word-break: break-word;
}
.profile-game-name:hover {
  color: var(--accent-2);
  text-decoration: underline;
}
.profile-game-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  margin-top: 5px;
  color: var(--muted);
  font-size: 11.5px;
}
.engine-chip,
.status-chip {
  padding: 1px 6px;
  border-radius: 6px;
  font-size: 10.5px;
  font-weight: 700;
  background: var(--accent-soft);
  color: var(--tag-text);
}
.status-chip.success {
  background: var(--success-soft);
  color: var(--success-text);
}
.status-chip.primary {
  background: var(--accent-soft);
  color: var(--tag-text);
}
.status-chip.warning {
  background: var(--warn-soft);
  color: var(--rating);
}
.fav-mark {
  color: var(--rating);
  display: inline-flex;
}
.profile-game-sub {
  margin-top: 4px;
  color: var(--muted);
  font-size: 11.5px;
}
.profile-reviews {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.profile-review {
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
}
.profile-review-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.review-stars {
  color: var(--rating);
  letter-spacing: 1px;
  font-size: 12px;
}
.review-date {
  margin-left: auto;
  color: var(--muted);
  font-size: 11.5px;
}
.review-text {
  margin: 7px 0 0;
  white-space: pre-line;
  word-break: break-word;
  font-size: 13px;
  line-height: 1.6;
}
@media (max-width: 1100px) {
  .profile-stats {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
@media (max-width: 640px) {
  .profile-header {
    flex-direction: column;
    gap: 12px;
    padding: 18px;
  }
  .profile-stats {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.profile-handle {
  color: var(--faint);
  font-size: 12.5px;
}
.display-name-input {
  margin-bottom: 8px;
}
</style>
