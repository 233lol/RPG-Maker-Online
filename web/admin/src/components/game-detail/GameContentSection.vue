<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { api } from "../../api";
import type { GameContentCheck, GameContentListResponse, GameContentVersion, GameDetail } from "../../types";
import { t } from "../../i18n";
import { formatBytes, formatDateTime } from "../../format";

const props = defineProps<{ id: number; detail: GameDetail }>();
const emit = defineEmits<{ (e: "changed"): void }>();

const versions = ref<GameContentVersion[]>([]);
const gameVersion = ref("");
const loading = ref(true);
const checking = ref(false);
const applying = ref(false);
const error = ref("");
const checkResult = ref<GameContentCheck | null>(null);

const changedDiff = computed(() => (checkResult.value?.diff || []).filter((d) => d.status !== "unchanged"));

function diffLabel(status: string): string {
  if (status === "added") return t("新增");
  if (status === "removed") return t("移除");
  if (status === "changed") return t("已修改");
  return status;
}

function reasonLabel(reason: string): string {
  if (reason === "baseline") return t("基线");
  if (reason === "update") return t("更新");
  return reason;
}

function shortFingerprint(fp: string): string {
  return fp ? fp.slice(0, 12) : "";
}

async function load() {
  loading.value = true;
  error.value = "";
  try {
    const res = await api<GameContentListResponse>(`/admin/games/${props.id}/content`);
    versions.value = res.versions || [];
    gameVersion.value = res.game_version || "";
  } catch (e: any) {
    error.value = e?.message || t("读取内容版本失败");
  } finally {
    loading.value = false;
  }
}

async function check() {
  if (checking.value) return;
  checking.value = true;
  try {
    const res = await api<GameContentCheck>(`/admin/games/${props.id}/content/check`, { method: "POST" });
    checkResult.value = res;
    if (res.status === "baseline") {
      ElMessage.success(t("已记录当前内容为基线版本"));
      await load();
    } else if (res.status === "changed") {
      ElMessage.warning(t("检测到源内容有变化，共 {n} 项变更", { n: changedDiff.value.length }));
    } else {
      ElMessage.success(t("源内容与已记录版本一致"));
    }
  } catch (e: any) {
    ElMessage.error(e?.message || t("检查更新失败"));
  } finally {
    checking.value = false;
  }
}

let previousGameVersion = "";

async function apply() {
  if (applying.value) return;
  applying.value = true;
  try {
    previousGameVersion = gameVersion.value;
    const res = await api<GameContentCheck>(`/admin/games/${props.id}/content/apply`, { method: "POST" });
    checkResult.value = res;
    await load();
    if (res.status === "baseline") {
      ElMessage.success(t("已记录当前内容为基线版本"));
    } else if (res.status === "recorded") {
      ElMessage.success(t("已记录新内容版本"));
    } else {
      ElMessage.success(t("已是最新记录"));
    }
    if (res.status === "recorded" || res.game_version !== previousGameVersion) emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("记录版本失败"));
  } finally {
    applying.value = false;
  }
}

onMounted(() => {
  void load();
});
watch(
  () => props.id,
  () => {
    checkResult.value = null;
    void load();
  }
);
</script>

<template>
  <section v-if="detail.is_admin" class="panel content-panel">
    <div class="content-head">
      <div>
        <h3>{{ t("内容版本") }}</h3>
        <p class="content-desc">
          {{ t("记录关键文件的指纹，用于检测游戏源内容是否更新并保留版本历史。") }}
          <span v-if="gameVersion">
            · {{ t("游戏版本") }} <code>{{ gameVersion }}</code>
          </span>
        </p>
      </div>
      <div class="content-actions">
        <el-button :loading="checking" @click="check">{{ t("检查更新") }}</el-button>
        <el-button type="primary" :loading="applying" @click="apply">{{ t("记录新版本") }}</el-button>
      </div>
    </div>

    <el-alert
      v-if="checkResult && checkResult.changed && changedDiff.length"
      type="warning"
      :closable="false"
      show-icon
      class="diff-alert"
      :title="t('以下为与最近记录版本的差异：')"
    >
      <ul class="diff-list">
        <li v-for="d in changedDiff" :key="d.path">
          <el-tag
            size="small"
            :type="d.status === 'added' ? 'success' : d.status === 'removed' ? 'danger' : 'warning'"
            effect="plain"
            >{{ diffLabel(d.status) }}</el-tag
          >
          <span class="mono">{{ d.path }}</span>
        </li>
      </ul>
    </el-alert>

    <el-table v-if="versions.length" :data="versions" size="small" style="width: 100%">
      <el-table-column :label="t('版本')" min-width="150">
        <template #default="{ row }">
          <span class="version-value">{{ row.version || "—" }}</span>
          <el-tag size="small" :type="row.reason === 'update' ? 'success' : 'info'" effect="plain" class="reason-tag">{{
            reasonLabel(row.reason)
          }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column :label="t('指纹')" min-width="130">
        <template #default="{ row }"><span class="mono">{{ shortFingerprint(row.fingerprint) }}</span></template>
      </el-table-column>
      <el-table-column :label="t('关键文件')" width="130">
        <template #default="{ row }">{{ t("{n} 个", { n: row.file_count }) }} · {{ formatBytes(row.total_bytes) }}</template>
      </el-table-column>
      <el-table-column :label="t('记录时间')" width="170">
        <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
      </el-table-column>
    </el-table>
    <div v-else-if="error" class="content-state error">{{ error }}</div>
    <div v-else-if="loading" class="content-state">{{ t("正在读取…") }}</div>
    <div v-else class="content-state">{{ t("还没有记录过内容版本，点击“检查更新”创建基线。") }}</div>
  </section>
</template>

<style scoped>
.content-panel {
  padding: 20px 24px;
  margin-bottom: 18px;
}
.content-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.content-head h3 {
  margin: 0;
  font-size: 15px;
}
.content-desc {
  margin: 5px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
}
.content-desc code {
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--surface-4);
  font-family: ui-monospace, Consolas, monospace;
  color: var(--muted-strong);
}
.content-actions {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
.diff-alert {
  margin-bottom: 12px;
}
.diff-list {
  margin: 6px 0 0;
  padding-left: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
}
.diff-list .mono {
  margin-left: 6px;
  word-break: break-all;
}
.version-value {
  font-weight: 600;
}
.reason-tag {
  margin-left: 6px;
}
.content-state {
  padding: 14px 0;
  color: var(--muted);
  font-size: 12.5px;
}
.content-state.error {
  color: var(--danger-text);
}
@media (max-width: 620px) {
  .content-panel {
    padding: 16px;
  }
}
</style>
