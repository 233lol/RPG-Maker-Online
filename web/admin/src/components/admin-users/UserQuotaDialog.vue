<script setup lang="ts">
import { ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { api } from "../../api";
import type { User } from "../../types";
import { t } from "../../i18n";
import { formatBytes } from "../../format";
import { numberInputValue } from "../../numeric_input";

const props = defineProps<{ target: User | null }>();
const emit = defineEmits<{ saved: [] }>();
const visible = defineModel<boolean>({ required: true });

const saving = ref(false);
const quotaMb = ref(0);

watch(visible, (open) => {
  if (!open || !props.target) return;
  quotaMb.value = props.target.quota_bytes > 0 ? Math.round((props.target.quota_bytes / (1024 * 1024)) * 100) / 100 : 0;
});

async function saveQuota() {
  if (!props.target) return;
  const mb = numberInputValue(quotaMb.value);
  if (mb === null) {
    ElMessage.warning(t("请输入有效的配额"));
    return;
  }
  if (mb < 0) {
    ElMessage.warning(t("配额不能为负数"));
    return;
  }
  saving.value = true;
  try {
    const quotaBytes = Math.round(mb * 1024 * 1024);
    await api(`/admin/users/${props.target.id}`, { method: "PATCH", body: { quota_bytes: quotaBytes } });
    ElMessage.success(quotaBytes > 0 ? t("配额已设为 {size}", { size: formatBytes(quotaBytes) }) : t("已取消该用户的存储配额限制"));
    visible.value = false;
    emit("saved");
  } catch (e: any) {
    ElMessage.error(e?.message || t("设置配额失败"));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="`${t('存档配额')} · ${target?.username || ''}`" width="min(420px, 94vw)" append-to-body>
    <el-form label-position="top" @submit.prevent>
      <el-form-item :label="t('配额上限（MB，0 表示不限制）')">
        <el-input-number
          v-model="quotaMb"
          :min="0"
          :max="1048576"
          :step="64"
          :precision="0"
          controls-position="right"
          style="width: 100%"
        />
      </el-form-item>
    </el-form>
    <p class="dialog-hint">
      {{
        t("当前已用 {n}（{c} 个云端存档）。超出配额后，游戏内新存档、导入与历史恢复会被拒绝；已有存档与快照不受影响。", {
          n: formatBytes(target?.save_bytes || 0),
          c: target?.save_count || 0,
        })
      }}
    </p>
    <div v-if="target" class="usage-breakdown">
      <div>
        <span>{{ t("历史版本") }}</span><strong>{{ target.revision_count || 0 }} · {{ formatBytes(target.revision_bytes || 0) }}</strong>
      </div>
      <div>
        <span>{{ t("存档快照") }}</span><strong>{{ target.snapshot_count || 0 }} · {{ formatBytes(target.snapshot_bytes || 0) }}</strong>
      </div>
      <div>
        <span>{{ t("插件存储") }}</span><strong>{{ target.plugin_count || 0 }} · {{ formatBytes(target.plugin_bytes || 0) }}</strong>
      </div>
      <div class="total">
        <span>{{ t("逻辑占用合计") }}</span><strong>{{ formatBytes(target.total_bytes || 0) }}</strong>
      </div>
    </div>
    <template #footer>
      <el-button @click="visible = false">{{ t("取消") }}</el-button>
      <el-button type="primary" :loading="saving" @click="saveQuota">{{ t("保存配额") }}</el-button>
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
.usage-breakdown {
  display: flex;
  flex-direction: column;
  gap: 7px;
  margin-top: 12px;
  padding: 11px 12px;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--surface-sunken);
}
.usage-breakdown > div {
  display: flex;
  justify-content: space-between;
  gap: 10px;
  color: var(--muted);
  font-size: 12px;
}
.usage-breakdown strong {
  color: var(--text);
  font-weight: 600;
}
.usage-breakdown .total {
  padding-top: 7px;
  border-top: 1px solid var(--line);
  color: var(--text);
}
</style>
