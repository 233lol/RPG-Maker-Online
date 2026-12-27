<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { ArrowUp, Folder, Refresh, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { StorageBrowseResult } from "../types";
import { t } from "../i18n";

const props = defineProps<{
  modelValue: boolean;
  source: "local" | "smb" | "s3" | "remote";
  backendId: number;
  initialPath?: string;
}>();

const emit = defineEmits<{
  (e: "update:modelValue", value: boolean): void;
  (e: "select", path: string): void;
}>();

const loading = ref(false);
const error = ref("");
const browse = ref<StorageBrowseResult | null>(null);
const pathInput = ref("");
const listEl = ref<HTMLElement | null>(null);
const activeIndex = ref(-1);
const entries = computed(() => browse.value?.entries || []);

const title = computed(() => {
  if (props.source === "s3") return t("浏览对象存储目录");
  if (props.source === "smb") return t("浏览 SMB 共享目录");
  if (props.source === "remote") return t("浏览远程存储节点目录");
  return t("浏览本地目录");
});

const inputPlaceholder = computed(() => {
  if (props.source === "s3") return t("输入桶内前缀后回车，或点击下方目录");
  if (props.source === "smb") return t("输入共享内相对目录后回车，或点击下方目录");
  if (props.source === "remote") return t("输入节点根目录内的相对目录后回车，或点击下方目录");
  return t("输入服务器目录路径后回车，或点击下方目录");
});

const emptyText = computed(() => {
  if (props.source === "local" && !browse.value?.path) return t("请从下方选择起始目录");
  return t("此目录下没有子目录");
});

const canSelect = computed(() => {
  if (loading.value || error.value || !browse.value) return false;
  if (props.source === "local" && !browse.value.path) return false;
  return true;
});

function optionId(index: number): string {
  return `rmo-browser-option-${index}`;
}

function scrollActiveIntoView() {
  void nextTick(() => {
    if (activeIndex.value < 0) return;
    const el = listEl.value?.querySelectorAll<HTMLElement>(".browser-entry")[activeIndex.value];
    el?.scrollIntoView({ block: "nearest" });
  });
}

function onListKeydown(event: KeyboardEvent) {
  const count = entries.value.length;
  if (loading.value || error.value || count === 0) return;
  switch (event.key) {
    case "ArrowDown":
      event.preventDefault();
      activeIndex.value = activeIndex.value < 0 ? 0 : Math.min(count - 1, activeIndex.value + 1);
      scrollActiveIntoView();
      break;
    case "ArrowUp":
      event.preventDefault();
      activeIndex.value = activeIndex.value < 0 ? count - 1 : Math.max(0, activeIndex.value - 1);
      scrollActiveIntoView();
      break;
    case "Home":
      event.preventDefault();
      activeIndex.value = 0;
      scrollActiveIntoView();
      break;
    case "End":
      event.preventDefault();
      activeIndex.value = count - 1;
      scrollActiveIntoView();
      break;
    case "Enter":
    case " ":
      if (activeIndex.value >= 0 && entries.value[activeIndex.value]) {
        event.preventDefault();
        enter(entries.value[activeIndex.value].path);
      }
      break;
  }
}

async function load(targetPath: string) {
  loading.value = true;
  error.value = "";
  activeIndex.value = -1;
  const params = new URLSearchParams();
  params.set("source", props.source);
  params.set("path", targetPath || "");
  if (props.backendId > 0) params.set("backend_id", String(props.backendId));
  try {
    const res = await api<{ browse: StorageBrowseResult }>(`/admin/storage-browse?${params.toString()}`);
    browse.value = res.browse;
    pathInput.value = res.browse.path || "";
  } catch (e: any) {
    browse.value = null;
    error.value = e?.message || t("无法访问该存储源");
  } finally {
    loading.value = false;
  }
}

function enter(entryPath: string) {
  if (loading.value) return;
  void load(entryPath);
}

function goUp() {
  if (!browse.value?.has_parent || loading.value) return;
  void load(browse.value.parent || "");
}

function chooseRoot(rootPath: string) {
  if (loading.value) return;
  void load(rootPath);
}

function selectCurrent() {
  if (!canSelect.value) return;
  emit("select", browse.value?.path || "");
  emit("update:modelValue", false);
}

function close() {
  emit("update:modelValue", false);
}

watch(
  () => props.modelValue,
  (open) => {
    if (open) {
      pathInput.value = props.initialPath || "";
      void load(pathInput.value);
    }
  }
);

watch(
  () => [props.source, props.backendId, props.initialPath] as const,
  () => {
    if (props.modelValue) {
      pathInput.value = props.initialPath || "";
      void load(pathInput.value);
    }
  }
);
</script>

<template>
  <el-dialog
    :model-value="modelValue"
    :title="title"
    width="min(720px, 95vw)"
    append-to-body
    @update:model-value="(v: boolean) => emit('update:modelValue', v)"
  >
    <div class="browser-body">
      <div class="browser-path-row">
        <el-input v-model="pathInput" :placeholder="inputPlaceholder" clearable :disabled="loading" @keyup.enter="load(pathInput)" />
        <el-button :loading="loading" @click="load(pathInput)">{{ t("前往") }}</el-button>
        <el-button :disabled="!browse?.has_parent || loading" @click="goUp">
          <el-icon><ArrowUp /></el-icon>
          <span>{{ t("上级目录") }}</span>
        </el-button>
      </div>

      <div v-if="browse?.roots?.length" class="browser-roots">
        <span class="browser-roots-label">{{ t("起始位置") }}</span>
        <el-button
          v-for="root in browse.roots"
          :key="root.path"
          size="small"
          plain
          :disabled="loading"
          :title="root.path"
          @click="chooseRoot(root.path)"
          >{{ root.name }}</el-button
        >
      </div>

      <div class="browser-current">
        <span>{{ t("当前目录") }}</span>
        <code>{{ browse?.path || "/" }}</code>
      </div>

      <div
        ref="listEl"
        class="browser-list"
        role="listbox"
        tabindex="0"
        :aria-label="title"
        :aria-busy="loading"
        :aria-activedescendant="activeIndex >= 0 ? optionId(activeIndex) : undefined"
        @keydown="onListKeydown"
      >
        <div v-if="loading" class="browser-state">
          <el-icon class="is-loading" :size="22"><Refresh /></el-icon>
          <span>{{ t("正在读取目录…") }}</span>
        </div>
        <div v-else-if="error" class="browser-state browser-error" role="alert">
          <el-icon :size="22"><Warning /></el-icon>
          <span class="browser-error-msg">{{ error }}</span>
          <el-button size="small" @click="load(pathInput)">{{ t("重试") }}</el-button>
        </div>
        <div v-else-if="!browse || browse.entries.length === 0" class="browser-state">
          <el-icon :size="22"><Folder /></el-icon>
          <span>{{ emptyText }}</span>
        </div>
        <template v-else>
          <button
            v-for="(entry, index) in browse.entries"
            :id="optionId(index)"
            :key="entry.path"
            type="button"
            class="browser-entry"
            :class="{ active: index === activeIndex }"
            role="option"
            :aria-selected="index === activeIndex"
            :tabindex="-1"
            :title="entry.path"
            @click="enter(entry.path)"
          >
            <el-icon class="browser-entry-icon"><Folder /></el-icon>
            <span class="browser-entry-name">{{ entry.name }}</span>
            <span class="browser-entry-path">{{ entry.path }}</span>
          </button>
        </template>
      </div>
    </div>

    <template #footer>
      <el-button @click="close">{{ t("取消") }}</el-button>
      <el-button type="primary" :disabled="!canSelect" @click="selectCurrent">{{ t("选择此目录") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.browser-body {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.browser-path-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.browser-path-row .el-input {
  flex: 1;
  min-width: 220px;
}
.browser-roots {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.browser-roots-label {
  color: var(--muted);
  font-size: 12px;
  margin-right: 2px;
}
.browser-current {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  color: var(--muted);
  font-size: 12px;
}
.browser-current code {
  color: var(--text);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.browser-list {
  min-height: 220px;
  max-height: 46vh;
  overflow: auto;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
  padding: 6px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.browser-state {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-wrap: wrap;
  gap: 8px;
  min-height: 180px;
  padding: 16px;
  color: var(--muted);
  font-size: 13px;
  text-align: center;
}
.browser-error {
  color: var(--danger-text);
}
.browser-error-msg {
  max-width: 460px;
  overflow-wrap: anywhere;
}
.browser-entry {
  display: grid;
  grid-template-columns: 20px auto minmax(0, 1fr);
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 9px 10px;
  border: 1px solid transparent;
  border-radius: 9px;
  background: transparent;
  color: var(--text);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.browser-entry:hover,
.browser-entry:focus-visible,
.browser-entry.active {
  background: var(--accent-tint);
  border-color: var(--accent-border);
  outline: none;
}
.browser-entry-icon {
  color: var(--warn-text);
}
.browser-entry-name {
  font-size: 13.5px;
  font-weight: 600;
  white-space: nowrap;
}
.browser-entry-path {
  color: var(--faint);
  font-size: 11.5px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
@media (max-width: 620px) {
  .browser-entry {
    grid-template-columns: 20px minmax(0, 1fr);
  }
  .browser-entry-path {
    display: none;
  }
}
</style>
