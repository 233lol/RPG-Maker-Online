<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { Refresh } from "@element-plus/icons-vue";
import { api } from "../../api";
import type { SaveInspectResponse, SaveMeta } from "../../types";
import { t } from "../../i18n";

const props = defineProps<{
  id: number;
  save: SaveMeta;
}>();
const emit = defineEmits<{ (e: "changed"): void }>();
const visible = defineModel<boolean>({ required: true });

interface EditableField {
  path: string;
  type: "string" | "number" | "boolean";
  value: string | number | boolean;
}

const loading = ref(false);
const error = ref("");
const result = ref<SaveInspectResponse | null>(null);
const selectedPath = ref("");
const editValue = ref<string | number | boolean>("");
const saving = ref(false);

const documentPreviewState = computed(() => {
  const r = result.value;
  if (!r) return { text: "", truncated: false };
  if (r.format === "json") {
    // Very large documents switch to compact JSON to avoid spending time and
    // memory on indentation for a preview that is truncated anyway.
    const pretty = r.size <= 512 * 1024;
    const text = JSON.stringify(r.document, null, pretty ? 2 : 0);
    if (text.length > 200000) return { text: text.slice(0, 200000) + "\n…", truncated: true };
    return { text, truncated: false };
  }
  if (r.format === "text") return { text: r.text || "", truncated: !!r.truncated };
  return { text: r.hex_preview || "", truncated: !!r.truncated };
});
const documentPreview = computed(() => documentPreviewState.value.text);
const previewTruncated = computed(() => documentPreviewState.value.truncated);

function collectEditable(node: unknown, prefix: string, out: EditableField[], budget: { count: number }) {
  if (budget.count >= 500 || out.length >= 500) return;
  budget.count++;
  if (node === null) return;
  if (typeof node === "string" || typeof node === "number" || typeof node === "boolean") {
    let type: EditableField["type"] = typeof node === "string" ? "string" : typeof node === "number" ? "number" : "boolean";
    let val: string | number | boolean = node as any;
    if (typeof node === "number" && !Number.isFinite(node)) return;
    out.push({ path: prefix, type, value: val });
    return;
  }
  if (Array.isArray(node)) {
    const limit = Math.min(node.length, 200);
    for (let i = 0; i < limit; i++) collectEditable(node[i], prefix ? `${prefix}.${i}` : String(i), out, budget);
    return;
  }
  if (typeof node === "object") {
    for (const [key, val] of Object.entries(node as Record<string, unknown>)) {
      if (!key || key.startsWith("@") || key.includes(".")) continue;
      collectEditable(val, prefix ? `${prefix}.${key}` : key, out, budget);
      if (out.length >= 500) break;
    }
  }
}

const editableFields = computed<EditableField[]>(() => {
  const r = result.value;
  if (!r || r.format !== "json" || !r.editable) return [];
  const out: EditableField[] = [];
  collectEditable(r.document, "", out, { count: 0 });
  return out;
});

const currentField = computed(() => editableFields.value.find((f) => f.path === selectedPath.value) || null);

function fieldLabel(f: EditableField) {
  const preview = typeof f.value === "string" ? (f.value.length > 40 ? f.value.slice(0, 40) + "…" : f.value) : String(f.value);
  return `${f.path} = ${preview}`;
}

function onPathChange() {
  const f = currentField.value;
  if (f) editValue.value = f.value;
}

async function load() {
  loading.value = true;
  error.value = "";
  try {
    const res = await api<SaveInspectResponse>(`/games/${props.id}/saves/${props.save.id}/inspect`);
    result.value = res;
    if (!editableFields.value.some((f) => f.path === selectedPath.value)) {
      selectedPath.value = "";
      editValue.value = "";
    }
  } catch (e: any) {
    error.value = e?.message || t("读取存档内容失败");
  } finally {
    loading.value = false;
  }
}

async function saveEdit() {
  const f = currentField.value;
  const r = result.value;
  if (!f || !r) return;
  let value: string | number | boolean;
  if (f.type === "number") {
    const n = Number(editValue.value);
    if (!Number.isFinite(n)) {
      ElMessage.warning(t("请输入有效数字"));
      return;
    }
    value = n;
  } else if (f.type === "boolean") {
    value = !!editValue.value;
  } else {
    value = String(editValue.value ?? "");
    if (value.length > 10000) {
      ElMessage.warning(t("文本内容过长"));
      return;
    }
  }
  saving.value = true;
  try {
    await api(`/games/${props.id}/saves/${props.save.id}/edit`, {
      method: "POST",
      body: { path: f.path, value, version: r.version },
    });
    ElMessage.success(t("存档字段已保存"));
    emit("changed");
    await load();
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存存档编辑失败"));
  } finally {
    saving.value = false;
  }
}

watch(visible, (open) => {
  if (!open) return;
  selectedPath.value = "";
  editValue.value = "";
  void load();
});
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="`${t('存档查看器')} · ${save.name}`"
    width="min(900px, 96vw)"
    append-to-body
  >
    <div v-loading="loading && !result" class="inspect-body">
      <div v-if="error && !result" class="inspect-error" role="alert">
        <span>{{ error }}</span>
        <el-button size="small" @click="load">{{ t("重试") }}</el-button>
      </div>
      <template v-else-if="result">
        <div class="inspect-meta">
          <span>{{ t("格式：") }}{{ result.format }}</span>
          <span>{{ t("版本：") }}v{{ result.version }}</span>
          <span>{{ t("大小：") }}{{ result.size }} B</span>
          <el-button size="small" :loading="loading" @click="load">
            <el-icon><Refresh /></el-icon>
            <span>{{ t("刷新") }}</span>
          </el-button>
        </div>

        <template v-if="result.format === 'json' && result.editable">
          <div class="inspect-edit">
            <h3>{{ t("轻量编辑") }}</h3>
            <p class="inspect-hint">
              {{ t("仅支持修改已存在的字符串、数字或布尔标量字段，保存后生成新版本并保留历史记录。") }}
            </p>
            <div class="inspect-edit-row">
              <el-select
                v-model="selectedPath"
                filterable
                clearable
                size="small"
                :aria-label="t('选择要编辑的字段')"
                :placeholder="t('搜索并选择字段路径')"
                @change="onPathChange"
              >
                <el-option v-for="f in editableFields" :key="f.path" :value="f.path" :label="fieldLabel(f)" />
              </el-select>
              <template v-if="currentField">
                <el-switch v-if="currentField.type === 'boolean'" v-model="editValue" />
                <el-input
                  v-else
                  v-model="editValue"
                  size="small"
                  :type="currentField.type === 'number' ? 'number' : 'text'"
                  :aria-label="t('字段值')"
                />
                <el-button size="small" type="primary" :loading="saving" @click="saveEdit">{{ t("保存字段") }}</el-button>
              </template>
            </div>
          </div>
        </template>
        <p v-else-if="result.format !== 'json'" class="inspect-hint">{{ t("该存档不是可编辑的 JsonEx 存档，仅提供只读预览。") }}</p>

        <div class="inspect-preview">
          <div v-if="previewTruncated" class="inspect-hint">{{ t("内容过大，仅显示前 200000 个字符。") }}</div>
          <pre>{{ documentPreview }}</pre>
        </div>
      </template>
    </div>
    <template #footer>
      <el-button @click="visible = false">{{ t("关闭") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.inspect-body {
  min-height: 120px;
}
.inspect-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 16px;
  margin-bottom: 12px;
  font-size: 12.5px;
  color: var(--muted);
}
.inspect-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  color: var(--danger-text);
  padding: 12px 0;
}
.inspect-edit {
  padding: 12px 14px;
  margin-bottom: 12px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
}
.inspect-edit h3 {
  margin: 0 0 4px;
  font-size: 14px;
}
.inspect-hint {
  margin: 0 0 8px;
  color: var(--muted);
  font-size: 12px;
}
.inspect-edit-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.inspect-edit-row :deep(.el-select) {
  flex: 1;
  min-width: 220px;
}
.inspect-edit-row :deep(.el-input) {
  width: 200px;
}
.inspect-preview pre {
  margin: 0;
  padding: 12px;
  max-height: 50vh;
  overflow: auto;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--surface-sunken);
  font: 12px/1.55 ui-monospace, SFMono-Regular, Consolas, monospace;
  white-space: pre;
  word-break: normal;
}
</style>
