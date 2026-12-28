<script setup lang="ts">
import { ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { api } from "../../api";
import { t } from "../../i18n";
import { USER_IMPORT_EXAMPLE, userImportPreview } from "../../user_import";

const emit = defineEmits<{ done: [] }>();
const visible = defineModel<boolean>({ required: true });

const saving = ref(false);
const text = ref("");
const example = USER_IMPORT_EXAMPLE;

watch(visible, (open) => {
  if (open) text.value = "";
});

async function submitImport() {
  if (!text.value.trim()) {
    ElMessage.warning(t("请粘贴要导入的用户数据"));
    return;
  }
  const preview = userImportPreview(text.value);
  if (!preview.names.length) {
    ElMessage.warning(t("请粘贴要导入的用户数据"));
    return;
  }
  const parts = [t("将创建以下 {n} 个用户：{names}", { n: preview.names.length, names: preview.names.join(", ") })];
  if (preview.admins.length) parts.push(t("其中管理员账号：{names}", { names: preview.admins.join(", ") }));
  parts.push(t("确认继续？"));
  try {
    await ElMessageBox.confirm(parts.join(" "), t("确认导入用户"), {
      type: preview.admins.length ? "warning" : "info",
      confirmButtonText: t("开始导入"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  saving.value = true;
  try {
    const res = await api<{ count: number }>("/admin/users/import", { method: "POST", body: { text: text.value } });
    ElMessage.success(t("已导入 {n} 个用户", { n: res.count }));
    visible.value = false;
    emit("done");
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量导入失败"));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="t('批量导入用户')" width="min(560px, 96vw)" append-to-body>
    <p class="batch-tip">
      {{ t("每行一个用户：username,password,role,quota_mb。role 可省略（默认 user），quota_mb 为 0 或省略表示不限。首行表头可保留。") }}
    </p>
    <details class="import-example">
      <summary>{{ t("查看示例") }}</summary>
      <pre>{{ example }}</pre>
    </details>
    <el-input v-model="text" type="textarea" :rows="10" spellcheck="false" placeholder="username,password,role,quota_mb" />
    <template #footer>
      <el-button @click="visible = false">{{ t("取消") }}</el-button>
      <el-button type="primary" :loading="saving" @click="submitImport">{{ t("开始导入") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.batch-tip {
  margin: 0 0 12px;
  color: var(--muted);
  line-height: 1.6;
}
.import-example {
  margin-bottom: 10px;
  color: var(--muted);
  font-size: 12px;
}
.import-example summary {
  cursor: pointer;
  user-select: none;
}
.import-example pre {
  margin: 8px 0 0;
  padding: 10px 12px;
  overflow-x: auto;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: var(--surface-sunken);
  color: var(--text);
  font-size: 12px;
  line-height: 1.5;
}
</style>
