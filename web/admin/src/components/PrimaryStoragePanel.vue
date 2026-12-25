<script setup lang="ts">
import { onMounted, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { ArrowUp, Delete, Document, Edit, Folder, Refresh, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { PrimaryStorageEntry, PrimaryStorageListing } from "../types";
import { t } from "../i18n";
import { formatBytes, formatDateTime } from "../format";

const props = defineProps<{ backendId: number }>();
const emit = defineEmits<{ (e: "changed"): void }>();

const listing = ref<PrimaryStorageListing | null>(null);
const loading = ref(false);
const error = ref("");
const busy = ref(false);

async function load(path = "") {
  loading.value = true;
  error.value = "";
  try {
    const res = await api<{ listing: PrimaryStorageListing }>(`/admin/primary-storage?path=${encodeURIComponent(path)}`);
    listing.value = res.listing;
  } catch (e: any) {
    listing.value = null;
    error.value = e?.message || t("读取主存储文件失败");
  } finally {
    loading.value = false;
  }
}

function enter(entry: PrimaryStorageEntry) {
  if (entry.is_dir && !loading.value) void load(entry.path);
}

function goUp() {
  if (!listing.value?.has_parent || loading.value) return;
  void load(listing.value.parent || "");
}

async function moveEntry(entry: PrimaryStorageEntry) {
  let target: string;
  try {
    const res = await ElMessageBox.prompt(t("输入新的路径（相对主存储根目录）"), t("重命名 / 移动"), {
      inputValue: entry.path,
      confirmButtonText: t("确定"),
      cancelButtonText: t("取消"),
      inputValidator: (value: string) => !!value?.trim() || t("请输入目标路径"),
    });
    target = String((res as any).value || "").trim();
  } catch {
    return;
  }
  if (!target || target === entry.path) return;
  busy.value = true;
  try {
    await api("/admin/primary-storage/move", { method: "POST", body: { from: entry.path, to: target } });
    ElMessage.success(t("已移动文件"));
    await load(listing.value?.path || "");
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("移动文件失败"));
  } finally {
    busy.value = false;
  }
}

async function deleteEntry(entry: PrimaryStorageEntry) {
  try {
    await ElMessageBox.confirm(
      t("确定删除“{name}”吗？目录会连同其中所有文件一起删除，且无法恢复。", { name: entry.name }),
      t("删除主存储文件"),
      { type: "warning", confirmButtonText: t("删除"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  busy.value = true;
  try {
    await api(`/admin/primary-storage?path=${encodeURIComponent(entry.path)}`, { method: "DELETE" });
    ElMessage.success(t("已删除文件"));
    await load(listing.value?.path || "");
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除文件失败"));
  } finally {
    busy.value = false;
  }
}

function entryType(entry: PrimaryStorageEntry): string {
  return entry.is_dir ? t("目录") : t("文件");
}

onMounted(() => void load(""));
watch(
  () => props.backendId,
  () => void load("")
);
</script>

<template>
  <section class="panel primary-file-panel">
    <div class="section-head">
      <div>
        <h2>{{ t("主存储文件") }}</h2>
        <p>
          {{ t("管理主存储后端上的文件和目录；重命名或移动会自动更新关联游戏的路径，仍被游戏引用的路径不能删除。") }}
        </p>
      </div>
      <div class="file-actions">
        <el-button :disabled="!listing?.has_parent || loading" @click="goUp">
          <el-icon><ArrowUp /></el-icon>
          <span>{{ t("返回上级") }}</span>
        </el-button>
        <el-button :loading="loading" @click="load(listing?.path || '')">
          <el-icon><Refresh /></el-icon>
          <span>{{ t("刷新") }}</span>
        </el-button>
      </div>
    </div>

    <div class="file-path">
      <span>{{ t("当前目录") }}</span>
      <code>{{ listing ? listing.path || "/" : "/" }}</code>
      <span v-if="listing" class="file-backend">{{ listing.backend_name }} · {{ listing.backend_kind.toUpperCase() }}</span>
    </div>

    <div v-if="loading && !listing" class="file-state">
      <el-icon class="is-loading" :size="22"><Refresh /></el-icon>
      <span>{{ t("正在读取主存储文件…") }}</span>
    </div>
    <div v-else-if="error" class="file-state file-error" role="alert">
      <el-icon :size="22"><Warning /></el-icon>
      <span>{{ error }}</span>
      <el-button size="small" @click="load(listing?.path || '')">{{ t("重试") }}</el-button>
    </div>
    <div v-else-if="!listing || listing.entries.length === 0" class="file-state">
      <el-icon :size="22"><Folder /></el-icon>
      <span>{{ t("此目录为空") }}</span>
    </div>
    <div v-else class="file-list">
      <div v-for="entry in listing.entries" :key="entry.path" class="file-row" :class="{ dir: entry.is_dir }">
        <div class="file-main">
          <button v-if="entry.is_dir" type="button" class="file-name file-name-button" :title="entry.path" @click="enter(entry)">
            <el-icon><Folder /></el-icon>
            <span>{{ entry.name }}</span>
          </button>
          <span v-else class="file-name" :title="entry.path">
            <el-icon><Document /></el-icon>
            <span>{{ entry.name }}</span>
          </span>
          <span class="file-meta">
            {{ entryType(entry) }}
            <template v-if="!entry.is_dir && entry.size !== undefined"> · {{ formatBytes(entry.size) }}</template>
            <template v-if="entry.mod_time"> · {{ formatDateTime(entry.mod_time) }}</template>
          </span>
          <span class="file-path-text mono">{{ entry.path }}</span>
          <router-link v-if="entry.game_id" :to="`/games/${entry.game_id}`" class="file-game">
            {{ t("关联游戏") }}: {{ entry.game_name }}
          </router-link>
        </div>
        <div class="file-row-actions">
          <el-button size="small" :disabled="busy" @click="moveEntry(entry)">
            <el-icon><Edit /></el-icon>
            <span>{{ t("重命名 / 移动") }}</span>
          </el-button>
          <el-button size="small" type="danger" plain :disabled="busy" @click="deleteEntry(entry)">
            <el-icon><Delete /></el-icon>
            <span>{{ t("删除") }}</span>
          </el-button>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.primary-file-panel {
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
.file-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.file-path {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 10px;
  color: var(--muted);
  font-size: 12px;
}
.file-path code {
  color: var(--text);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.file-backend {
  margin-left: auto;
  color: var(--faint);
}
.file-state {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-wrap: wrap;
  gap: 8px;
  min-height: 120px;
  padding: 16px;
  color: var(--muted);
  font-size: 13px;
  text-align: center;
}
.file-error {
  color: var(--danger-text);
}
.file-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.file-row {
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
.file-main {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  flex: 1;
}
.file-name {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
  word-break: break-all;
}
.file-name-button {
  background: none;
  border: none;
  padding: 0;
  cursor: pointer;
  text-align: left;
  font: inherit;
  font-weight: 600;
  color: var(--tag-text);
}
.file-name-button:hover {
  text-decoration: underline;
}
.file-meta {
  color: var(--muted);
  font-size: 11.5px;
}
.file-path-text {
  color: var(--faint);
  font-size: 11.5px;
  word-break: break-all;
}
.file-game {
  color: var(--tag-text);
  font-size: 12px;
}
.file-row-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
@media (max-width: 700px) {
  .primary-file-panel {
    padding: 18px 16px;
  }
  .file-backend {
    margin-left: 0;
  }
}
</style>
