<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { api, auth } from "../../api";
import { t } from "../../i18n";

const visible = defineModel<boolean>({ required: true });
const emit = defineEmits<{ saved: [] }>();

const saving = ref(false);
const form = reactive({ username: "", password: "", role: "user" });
const passwordPlaceholder = computed(() =>
  auth.passwordMinLength > 0 ? t("至少 {n} 位", { n: auth.passwordMinLength }) : t("请输入密码")
);

watch(visible, (open) => {
  if (!open) return;
  form.username = "";
  form.password = "";
  form.role = "user";
});

async function createUser() {
  if (!form.username.trim() || !form.password) {
    ElMessage.warning(t("请填写用户名和密码"));
    return;
  }
  if (auth.passwordMinLength > 0 && form.password.length < auth.passwordMinLength) {
    ElMessage.warning(t("密码至少需要 {n} 位", { n: auth.passwordMinLength }));
    return;
  }
  saving.value = true;
  try {
    await api("/admin/users", {
      method: "POST",
      body: { username: form.username.trim(), password: form.password, role: form.role },
    });
    ElMessage.success(t("用户已创建"));
    visible.value = false;
    emit("saved");
  } catch (e: any) {
    ElMessage.error(e?.message || t("创建失败"));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="t('新建用户')" width="min(440px, 94vw)" append-to-body>
    <el-form label-position="top" @submit.prevent>
      <el-form-item :label="t('用户名')">
        <el-input v-model="form.username" :placeholder="t('3-32 位字母、数字、下划线、横线或点')" maxlength="32" autocomplete="off" />
      </el-form-item>
      <el-form-item :label="t('初始密码')">
        <el-input v-model="form.password" type="password" show-password :placeholder="passwordPlaceholder" autocomplete="new-password" />
      </el-form-item>
      <el-form-item :label="t('角色')">
        <el-radio-group v-model="form.role">
          <el-radio-button value="user">{{ t("玩家") }}</el-radio-button>
          <el-radio-button value="admin">{{ t("管理员") }}</el-radio-button>
        </el-radio-group>
      </el-form-item>
    </el-form>
    <p class="dialog-hint">
      {{ t("玩家可以查看游戏库、运行游戏并管理自己的存档；管理员还可以扫描 / 登记游戏、编辑游戏信息和管理用户。") }}
    </p>
    <template #footer>
      <el-button @click="visible = false">{{ t("取消") }}</el-button>
      <el-button type="primary" :loading="saving" @click="createUser">{{ t("创建用户") }}</el-button>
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
