<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { api, auth } from "../../api";
import { t } from "../../i18n";

const visible = defineModel<boolean>({ required: true });
const saving = ref(false);
const form = reactive({ old_password: "", new_password: "", confirm: "" });
const passwordPlaceholder = computed(() =>
  auth.passwordMinLength > 0 ? t("至少 {n} 位", { n: auth.passwordMinLength }) : t("请输入密码")
);

watch(visible, (open) => {
  if (!open) return;
  form.old_password = "";
  form.new_password = "";
  form.confirm = "";
});

async function save() {
  if (!form.old_password || !form.new_password) {
    ElMessage.warning(t("请填写当前密码和新密码"));
    return;
  }
  if (auth.passwordMinLength > 0 && form.new_password.length < auth.passwordMinLength) {
    ElMessage.warning(t("密码至少需要 {n} 位", { n: auth.passwordMinLength }));
    return;
  }
  if (form.new_password !== form.confirm) {
    ElMessage.warning(t("两次输入的新密码不一致"));
    return;
  }
  saving.value = true;
  try {
    await api("/me/password", {
      method: "POST",
      body: { old_password: form.old_password, new_password: form.new_password },
    });
    ElMessage.success(t("密码已修改，其他设备与游戏会话已退出"));
    visible.value = false;
  } catch (e: any) {
    ElMessage.error(e?.message || t("修改密码失败"));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="t('修改密码')" width="min(420px, 94vw)" append-to-body>
    <el-form label-position="top" @submit.prevent="save">
      <el-form-item :label="t('当前密码')">
        <el-input v-model="form.old_password" type="password" show-password autocomplete="current-password" />
      </el-form-item>
      <el-form-item :label="t('新密码')">
        <el-input
          v-model="form.new_password"
          type="password"
          show-password
          autocomplete="new-password"
          :placeholder="passwordPlaceholder"
        />
      </el-form-item>
      <el-form-item :label="t('确认新密码')">
        <el-input v-model="form.confirm" type="password" show-password autocomplete="new-password" @keyup.enter="save" />
      </el-form-item>
    </el-form>
    <p class="dialog-hint">{{ t("修改密码后，其他设备上的管理器登录和所有游戏运行会话会被立即退出，当前设备保持登录。") }}</p>
    <template #footer>
      <el-button @click="visible = false">{{ t("取消") }}</el-button>
      <el-button type="primary" :loading="saving" @click="save">{{ t("保存新密码") }}</el-button>
    </template>
  </el-dialog>
</template>
