<script setup lang="ts">
import { reactive, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { api } from "../../api";
import { t } from "../../i18n";
import { numberInputValue } from "../../numeric_input";

const props = defineProps<{ selectedIds: number[]; selfId?: number }>();
const emit = defineEmits<{ done: [] }>();
const visible = defineModel<boolean>({ required: true });

const saving = ref(false);
const form = reactive({
  disabledMode: "keep" as "keep" | "enable" | "disable",
  roleMode: "keep" as "keep" | "user" | "admin",
  quotaMode: "keep" as "keep" | "set" | "clear",
  quotaMb: 0,
});

watch(visible, (open) => {
  if (!open) return;
  form.disabledMode = "keep";
  form.roleMode = "keep";
  form.quotaMode = "keep";
  form.quotaMb = 0;
});

async function submitBatch() {
  if (form.disabledMode === "keep" && form.roleMode === "keep" && form.quotaMode === "keep") {
    ElMessage.warning(t("没有需要修改的内容"));
    return;
  }
  let batchQuotaBytes: number | null = null;
  if (form.quotaMode === "set") {
    const mb = numberInputValue(form.quotaMb);
    if (mb === null) {
      ElMessage.warning(t("请输入有效的配额"));
      return;
    }
    if (mb < 0) {
      ElMessage.warning(t("配额不能为负数"));
      return;
    }
    batchQuotaBytes = Math.round(mb * 1024 * 1024);
  }
  if ((form.disabledMode === "disable" || form.roleMode === "user") && props.selectedIds.includes(props.selfId ?? -1)) {
    try {
      await ElMessageBox.confirm(t("选中项包含当前登录账号，禁用或降级时会被拒绝，是否继续？"), t("批量操作"), {
        type: "warning",
        confirmButtonText: t("继续"),
        cancelButtonText: t("取消"),
      });
    } catch {
      return;
    }
  }
  saving.value = true;
  try {
    const body: Record<string, unknown> = { ids: props.selectedIds };
    if (form.disabledMode !== "keep") body.disabled = form.disabledMode === "disable";
    if (form.roleMode !== "keep") body.role = form.roleMode;
    if (form.quotaMode === "clear") body.quota_bytes = 0;
    else if (form.quotaMode === "set" && batchQuotaBytes !== null) body.quota_bytes = batchQuotaBytes;
    const res = await api<{ updated: number }>("/admin/users/batch", { method: "POST", body });
    ElMessage.success(t("已更新 {n} 个用户", { n: res.updated }));
    visible.value = false;
    emit("done");
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量更新失败"));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="t('批量编辑用户')" width="min(520px, 96vw)" append-to-body>
    <p class="batch-tip">{{ t("将对选中的 {n} 个用户应用以下修改。", { n: selectedIds.length }) }}</p>
    <el-form label-position="top">
      <el-form-item :label="t('账号状态')">
        <el-radio-group v-model="form.disabledMode">
          <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
          <el-radio-button value="enable">{{ t("启用") }}</el-radio-button>
          <el-radio-button value="disable">{{ t("禁用") }}</el-radio-button>
        </el-radio-group>
      </el-form-item>
      <el-form-item :label="t('角色')">
        <el-radio-group v-model="form.roleMode">
          <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
          <el-radio-button value="user">{{ t("玩家") }}</el-radio-button>
          <el-radio-button value="admin">{{ t("管理员") }}</el-radio-button>
        </el-radio-group>
      </el-form-item>
      <el-form-item :label="t('存储配额')">
        <el-radio-group v-model="form.quotaMode">
          <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
          <el-radio-button value="set">{{ t("设为") }}</el-radio-button>
          <el-radio-button value="clear">{{ t("不限") }}</el-radio-button>
        </el-radio-group>
        <el-input-number v-if="form.quotaMode === 'set'" v-model="form.quotaMb" :min="0" :precision="2" style="margin-left: 10px" />
        <span v-if="form.quotaMode === 'set'" style="margin-left: 6px; color: var(--muted)">MB</span>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="visible = false">{{ t("取消") }}</el-button>
      <el-button type="primary" :loading="saving" @click="submitBatch">{{ t("应用修改") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.batch-tip {
  margin: 0 0 12px;
  color: var(--muted);
  line-height: 1.6;
}
</style>
