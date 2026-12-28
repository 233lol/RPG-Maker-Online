<script setup lang="ts">
import { ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { api } from "../../api";
import type { StorageUsage } from "../../types";
import { t } from "../../i18n";
import { formatBytes } from "../../format";

const visible = defineModel<boolean>({ required: true });
const loading = ref(false);
const usage = ref<StorageUsage | null>(null);
const quota = ref(0);

watch(visible, async (open) => {
  if (!open) return;
  loading.value = true;
  try {
    const res = await api<{ storage: StorageUsage; quota_bytes: number }>("/me/storage");
    usage.value = res.storage;
    quota.value = res.quota_bytes;
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取存储占用失败"));
  } finally {
    loading.value = false;
  }
});
</script>

<template>
  <el-dialog v-model="visible" :title="t('我的存储占用')" width="min(460px, 94vw)" append-to-body>
    <div v-if="loading && !usage" class="dialog-hint">{{ t("正在读取…") }}</div>
    <template v-else-if="usage">
      <p class="dialog-hint">
        {{
          t("配额按当前有效云端存档计算：{n} / {q}", { n: formatBytes(usage.save_bytes), q: quota > 0 ? formatBytes(quota) : t("不限") })
        }}
      </p>
      <div class="storage-rows">
        <div>
          <span>{{ t("有效云端存档") }}</span><strong>{{ usage.save_count }} · {{ formatBytes(usage.save_bytes) }}</strong>
        </div>
        <div>
          <span>{{ t("历史版本") }}</span><strong>{{ usage.revision_count }} · {{ formatBytes(usage.revision_bytes) }}</strong>
        </div>
        <div>
          <span>{{ t("存档快照") }}</span><strong>{{ usage.snapshot_count }} · {{ formatBytes(usage.snapshot_bytes) }}</strong>
        </div>
        <div>
          <span>{{ t("插件存储") }}</span><strong>{{ usage.plugin_count }} · {{ formatBytes(usage.plugin_bytes) }}</strong>
        </div>
        <div class="total">
          <span>{{ t("逻辑占用合计") }}</span><strong>{{ formatBytes(usage.total_bytes) }}</strong>
        </div>
      </div>
      <p class="dialog-hint">{{ t("历史版本、快照与插件存储按逻辑大小统计；相同内容块在数据库中只保存一份。") }}</p>
    </template>
    <template #footer>
      <el-button @click="visible = false">{{ t("关闭") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.storage-rows {
  display: flex;
  flex-direction: column;
  gap: 9px;
  margin: 12px 0;
  padding: 13px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
}
.storage-rows > div {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  color: var(--muted);
  font-size: 12.5px;
}
.storage-rows strong {
  color: var(--text);
  font-weight: 600;
  text-align: right;
}
.storage-rows .total {
  padding-top: 9px;
  border-top: 1px solid var(--line);
  color: var(--text);
}
</style>
