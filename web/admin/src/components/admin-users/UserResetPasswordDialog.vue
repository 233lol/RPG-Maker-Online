<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { api, auth } from "../../api";
import type { User } from "../../types";
import { t } from "../../i18n";

const props = defineProps<{ target: User | null }>();
const visible = defineModel<boolean>({ required: true });

const saving = ref(false);
const password = ref("");
const passwordPlaceholder = computed(() =>
  auth.passwordMinLength > 0 ? t("至少 {n} 位", { n: auth.passwordMinLength }) : t("请输入密码")
);

watch(visible, (open) => {
  if (open) password.value = "";
});

async function saveReset() {
  if (!props.target) return;
  if (!password.value) {
    ElMessage.warning(t("请输入新密码"));
    return;
  }
  if (auth.passwordMinLength > 0 && password.value.length < auth.passwordMinLength) {
    ElMessage.warning(t("密码至少需要 {n} 位", { n: auth.passwordMinLength }));
    return;
  }
  saving.value = true;
  try {
    await api(`/admin/users/${props.target.id}`, { method: "PATCH", body: { password: password.value } });
    ElMessage.success(t("密码已重置"));
    visible.value = false;
  } catch (e: any) {
    ElMessage.error(e?.message || t("重置失败"));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="`${t('重置密码')} · ${target?.username || ''}`" width="min(420px, 94vw)" append-to-body>
    <el-form label-position="top" @submit.prevent>
      <el-form-item :label="t('新密码')">
        <el-input v-model="password" type="password" show-password :placeholder="passwordPlaceholder" autocomplete="new-password" />
      </el-form-item>
    </el-form>
    <p class="dialog-hint">
      {{ t("重置密码后，该用户在所有设备上的管理器登录会话与游戏运行会话都会被立即退出，需要使用新密码重新登录。") }}
    </p>
    <template #footer>
      <el-button @click="visible = false">{{ t("取消") }}</el-button>
      <el-button type="primary" :loading="saving" @click="saveReset">{{ t("保存新密码") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.dialog-hint {
  margin: 2px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.7;
}
</style>
