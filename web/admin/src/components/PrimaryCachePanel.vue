<script setup lang="ts">
import { onMounted, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Delete, Refresh, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { PrimaryCacheEntry, PrimaryCacheState } from "../types";
import { t } from "../i18n";
import { formatBytes, formatDateTime } from "../format";
import { numberInputValue } from "../numeric_input";

const props = defineProps<{ backendId: number }>();
const emit = defineEmits<{ (e: "changed"): void }>();

const state = ref<PrimaryCacheState | null>(null);
const loading = ref(false);
const error = ref("");
const saving = ref(false);
const clearing = ref(false);
const busyKey = ref("");

const autoCache = ref(false);
const maxMB = ref(1024);

function applyState(next: PrimaryCacheState) {
  state.value = next;
  autoCache.value = next.auto_cache;
  maxMB.value = next.max_mb;
}

async function load() {
  loading.value = true;
  error.value = "";
  try {
    const res = await api<PrimaryCacheState>("/admin/primary-cache");
    applyState(res);
  } catch (e: any) {
    error.value = e?.message || t("读取主存储缓存失败");
  } finally {
    loading.value = false;
  }
}

async function saveSettings() {
  const limitMb = numberInputValue(maxMB.value);
  if (limitMb === null || limitMb < 0) {
    ElMessage.warning(t("请输入有效的缓存上限"));
    return;
  }
  saving.value = true;
  try {
    const res = await api<PrimaryCacheState>("/admin/primary-cache/settings", {
      method: "PUT",
      body: { auto_cache: autoCache.value, max_mb: Math.floor(limitMb) },
    });
    applyState(res);
    ElMessage.success(t("缓存设置已保存"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存缓存设置失败"));
  } finally {
    saving.value = false;
  }
}

async function clearAutoCache() {
  try {
    await ElMessageBox.confirm(t("确定清理所有自动缓存吗？手动指定的缓存不会被删除。"), t("清理自动缓存"), {
      type: "warning",
      confirmButtonText: t("清理"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  clearing.value = true;
  try {
    const res = await api<{ state: PrimaryCacheState }>("/admin/primary-cache", { method: "DELETE" });
    applyState(res.state);
    ElMessage.success(t("自动缓存已清理"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("清理自动缓存失败"));
  } finally {
    clearing.value = false;
  }
}

async function removeEntry(entry: PrimaryCacheEntry) {
  try {
    await ElMessageBox.confirm(
      t("确定移除“{name}”的本地缓存吗？移除后主存储不可访问时将无法从本地缓存游玩。", { name: entry.game_name || entry.game_key }),
      t("移除本地缓存"),
      { type: "warning", confirmButtonText: t("移除"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  busyKey.value = entry.game_key || String(entry.game_id);
  try {
    await api(`/admin/games/${entry.game_id}/primary-cache`, { method: "DELETE" });
    await load();
    ElMessage.success(t("本地缓存已移除"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("移除本地缓存失败"));
  } finally {
    busyKey.value = "";
  }
}

function kindLabel(entry: PrimaryCacheEntry): string {
  if (entry.archive) return t("压缩包");
  if (entry.storage_kind === "smb") return t("SMB 共享");
  if (entry.storage_kind === "s3") return t("对象存储");
  if (entry.storage_kind === "remote") return t("远程存储节点");
  if (entry.storage_kind === "local") return t("本地目录");
  return entry.storage_kind.toUpperCase();
}

onMounted(() => void load());
watch(
  () => props.backendId,
  () => void load()
);
</script>

<template>
  <section class="panel cache-panel">
    <div class="section-head">
      <div>
        <h2>{{ t("主存储本地缓存") }}</h2>
        <p>
          {{
            t(
              "主存储为 SMB 或对象存储时，可把游戏文件缓存到本地磁盘以降低延迟，并在主存储暂时不可访问时继续游玩。自动缓存按访问按需缓存并受容量上限控制；手动指定会把整个游戏完整缓存到本地且不会被自动清理。"
            )
          }}
        </p>
      </div>
      <el-button :loading="loading" @click="load">
        <el-icon><Refresh /></el-icon>
        <span>{{ t("刷新") }}</span>
      </el-button>
    </div>

    <div v-if="error" class="cache-error" role="alert">
      <el-icon><Warning /></el-icon>
      <span>{{ error }}</span>
      <el-button size="small" @click="load">{{ t("重试") }}</el-button>
    </div>

    <template v-else>
      <div class="cache-settings">
        <div class="cache-setting">
          <label>{{ t("自动缓存") }}</label>
          <el-switch v-model="autoCache" :aria-label="t('自动缓存')" />
          <span class="cache-setting-hint">{{ t("访问游戏文件时自动写入本地缓存") }}</span>
        </div>
        <div class="cache-setting">
          <label>{{ t("自动缓存最大占用（MB）") }}</label>
          <el-input-number v-model="maxMB" :min="0" :max="1048576" size="small" controls-position="right" />
          <span class="cache-setting-hint">{{ t("0 表示不限制；手动指定的缓存不计入自动清理") }}</span>
        </div>
        <el-button type="primary" :loading="saving" @click="saveSettings">{{ t("保存缓存设置") }}</el-button>
        <el-button :loading="clearing" @click="clearAutoCache">{{ t("清理自动缓存") }}</el-button>
      </div>

      <div v-if="state" class="cache-stats">
        <span
          >{{ t("总占用") }} <strong>{{ formatBytes(state.total_bytes) }}</strong></span
        >
        <span
          >{{ t("自动缓存") }} <strong>{{ formatBytes(state.auto_bytes) }}</strong></span
        >
        <span
          >{{ t("手动指定") }} <strong>{{ formatBytes(state.pinned_bytes) }}</strong></span
        >
        <span class="cache-dir"
          >{{ t("缓存目录") }}: <code>{{ state.cache_dir }}</code></span
        >
      </div>

      <div v-if="loading && !state" class="cache-state">
        <el-icon class="is-loading" :size="22"><Refresh /></el-icon>
        <span>{{ t("正在读取主存储缓存…") }}</span>
      </div>
      <div v-else-if="!state || state.entries.length === 0" class="cache-state">
        <span>{{ t("还没有缓存任何游戏") }}</span>
      </div>
      <div v-else class="cache-list">
        <div v-for="entry in state.entries" :key="entry.game_key || entry.game_id" class="cache-row">
          <div class="cache-main">
            <div class="cache-line">
              <router-link v-if="entry.game_id" :to="`/games/${entry.game_id}`" class="cache-game">
                {{ entry.game_name || entry.game_key }}
              </router-link>
              <span v-else class="cache-game">{{ entry.game_name || entry.game_key }}</span>
              <span class="cache-tag" :class="{ pinned: entry.pinned }">{{ entry.pinned ? t("手动指定") : t("自动缓存") }}</span>
              <span class="cache-tag">{{ kindLabel(entry) }}</span>
            </div>
            <div class="cache-meta">
              {{ t("{n} 个文件", { n: entry.files }) }} · {{ formatBytes(entry.bytes) }}
              <template v-if="entry.updated_at"> · {{ formatDateTime(entry.updated_at) }}</template>
            </div>
            <div class="cache-path mono">{{ entry.root_path }}</div>
          </div>
          <el-button
            size="small"
            type="danger"
            plain
            :loading="busyKey === (entry.game_key || String(entry.game_id))"
            @click="removeEntry(entry)"
          >
            <el-icon><Delete /></el-icon>
            <span>{{ t("移除缓存") }}</span>
          </el-button>
        </div>
      </div>
    </template>
  </section>
</template>

<style scoped>
.cache-panel {
  padding: 22px 24px 24px;
  margin-top: 18px;
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 14px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.section-head h2 {
  margin: 0;
  font-size: 17px;
}
.section-head p {
  margin: 5px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
}
.cache-settings {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px 18px;
  padding: 12px 14px;
  margin-bottom: 10px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: var(--surface-1);
}
.cache-setting {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 13px;
  color: var(--text);
}
.cache-setting label {
  font-weight: 600;
}
.cache-setting-hint {
  color: var(--faint);
  font-size: 11.5px;
}
.cache-stats {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 18px;
  margin-bottom: 10px;
  color: var(--muted);
  font-size: 12.5px;
}
.cache-stats strong {
  color: var(--text);
}
.cache-dir {
  color: var(--faint);
  font-size: 11.5px;
  overflow-wrap: anywhere;
}
.cache-state {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  min-height: 90px;
  color: var(--muted);
  font-size: 13px;
}
.cache-error {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--danger-text);
  font-size: 13px;
}
.cache-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.cache-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  padding: 9px 12px;
  border-radius: 10px;
  border: 1px solid var(--line);
  background: var(--surface-1);
}
.cache-main {
  min-width: 0;
  flex: 1;
}
.cache-line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.cache-game {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
a.cache-game {
  color: var(--tag-text);
}
.cache-tag {
  font-size: 10.5px;
  padding: 1px 6px;
  border-radius: 99px;
  border: 1px solid var(--line-strong);
  background: var(--surface-3);
  color: var(--muted);
  font-weight: 600;
}
.cache-tag.pinned {
  color: var(--success);
  border-color: var(--success-border);
  background: var(--success-soft);
}
.cache-meta {
  margin-top: 3px;
  color: var(--muted);
  font-size: 11.5px;
}
.cache-path {
  margin-top: 2px;
  color: var(--faint);
  font-size: 11.5px;
  word-break: break-all;
}
@media (max-width: 700px) {
  .cache-panel {
    padding: 18px 16px;
  }
}
</style>
