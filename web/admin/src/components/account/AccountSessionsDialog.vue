<script setup lang="ts">
import { ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { api } from "../../api";
import type { ManagerSession } from "../../types";
import { t } from "../../i18n";
import { formatDateTime } from "../../format";

const visible = defineModel<boolean>({ required: true });
const loading = ref(false);
const sessions = ref<ManagerSession[]>([]);
const revokingId = ref<string | null>(null);

watch(visible, async (open) => {
  if (!open) return;
  loading.value = true;
  try {
    const res = await api<{ sessions: ManagerSession[] }>("/me/sessions");
    sessions.value = res.sessions;
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取登录设备失败"));
  } finally {
    loading.value = false;
  }
});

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
  <el-dialog v-model="visible" :title="t('登录设备')" width="min(640px, 94vw)">
    <p class="dialog-hint sessions-hint">
      {{ t("以下为当前账号未过期的管理器登录会话。撤销后该设备需要重新登录；修改密码会退出其他全部设备及所有游戏运行会话。") }}
    </p>
    <div v-if="loading" class="sessions-empty">{{ t("正在读取…") }}</div>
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
            <span>{{ t("登录：") }}{{ formatDateTime(s.created_at, { fallback: t("未知") }) }}</span>
            <span>{{ t("最近活跃：") }}{{ formatDateTime(s.last_seen_at || s.created_at, { fallback: t("未知") }) }}</span>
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
      <el-button @click="visible = false">{{ t("关闭") }}</el-button>
    </template>
  </el-dialog>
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
