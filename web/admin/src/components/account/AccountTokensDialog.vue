<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { api, auth } from "../../api";
import type { AccessToken } from "../../types";
import { t } from "../../i18n";
import { formatDateTime } from "../../format";

const visible = defineModel<boolean>({ required: true });
const loading = ref(false);
const creating = ref(false);
const revokingId = ref<number | null>(null);
const tokens = ref<AccessToken[]>([]);
const createdToken = ref("");
const form = reactive({ name: "", scopes: [] as string[], expiresInDays: 0 });

const scopeOptions = computed(() => [
  { value: "read", label: t("只读") },
  { value: "write", label: t("读写") },
  { value: "admin", label: t("管理接口"), disabled: auth.user?.role !== "admin" },
]);

async function loadTokens() {
  loading.value = true;
  try {
    const res = await api<{ tokens: AccessToken[] }>("/me/tokens");
    tokens.value = res.tokens || [];
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取访问令牌失败"));
  } finally {
    loading.value = false;
  }
}

watch(visible, (open) => {
  if (!open) return;
  createdToken.value = "";
  form.name = "";
  form.scopes = ["read"];
  form.expiresInDays = 90;
  void loadTokens();
});

async function createToken() {
  const name = form.name.trim();
  if (!name) {
    ElMessage.warning(t("请填写令牌名称"));
    return;
  }
  creating.value = true;
  try {
    const res = await api<{ token: string; access_token: AccessToken }>("/me/tokens", {
      method: "POST",
      body: { name, scopes: form.scopes, expires_in_days: form.expiresInDays },
    });
    createdToken.value = res.token;
    form.name = "";
    await loadTokens();
  } catch (e: any) {
    ElMessage.error(e?.message || t("创建访问令牌失败"));
  } finally {
    creating.value = false;
  }
}

async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text);
    ElMessage.success(t("已复制"));
  } catch {
    ElMessage.warning(t("复制失败，请手动复制"));
  }
}

async function revokeToken(token: AccessToken) {
  try {
    await ElMessageBox.confirm(
      t("确定撤销访问令牌“{name}”吗？使用它的脚本或客户端将立即无法访问。", { name: token.name }),
      t("撤销访问令牌"),
      {
        type: "warning",
        confirmButtonText: t("撤销"),
        cancelButtonText: t("取消"),
      }
    );
  } catch {
    return;
  }
  revokingId.value = token.id;
  try {
    await api(`/me/tokens/${token.id}`, { method: "DELETE" });
    tokens.value = tokens.value.filter((x) => x.id !== token.id);
    ElMessage.success(t("访问令牌已撤销"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    revokingId.value = null;
  }
}

function scopeLabel(scope: string) {
  if (scope === "read") return t("只读");
  if (scope === "write") return t("读写");
  if (scope === "admin") return t("管理接口");
  return scope;
}
</script>

<template>
  <el-dialog v-model="visible" :title="t('访问令牌')" width="min(720px, 96vw)" append-to-body>
    <p class="dialog-hint">
      {{ t("个人访问令牌可用于脚本或外部工具，通过 Authorization: Bearer 请求管理器 API。令牌仅在创建时显示一次。") }}
    </p>

    <div v-if="createdToken" class="token-created" role="status">
      <strong>{{ t("请立即保存这个令牌，关闭后将无法再次查看。") }}</strong>
      <div class="token-value">
        <code>{{ createdToken }}</code>
        <el-button size="small" @click="copyText(createdToken)">{{ t("复制") }}</el-button>
      </div>
    </div>

    <el-form class="token-create-form" label-position="top" @submit.prevent="createToken">
      <div class="token-form-grid">
        <el-form-item :label="t('令牌名称')">
          <el-input v-model="form.name" maxlength="64" :placeholder="t('例如：CI 部署脚本')" />
        </el-form-item>
        <el-form-item :label="t('有效期')">
          <el-select v-model="form.expiresInDays">
            <el-option :value="0" :label="t('永不过期')" />
            <el-option :value="30" :label="t('30 天')" />
            <el-option :value="90" :label="t('90 天')" />
            <el-option :value="365" :label="t('365 天')" />
          </el-select>
        </el-form-item>
      </div>
      <el-form-item :label="t('权限范围')">
        <el-checkbox-group v-model="form.scopes">
          <el-checkbox v-for="opt in scopeOptions" :key="opt.value" :value="opt.value" :disabled="opt.disabled">
            {{ opt.label }}
          </el-checkbox>
        </el-checkbox-group>
      </el-form-item>
      <el-button type="primary" :loading="creating" @click="createToken">{{ t("创建令牌") }}</el-button>
    </el-form>

    <div v-if="loading" class="token-empty">{{ t("正在读取…") }}</div>
    <div v-else-if="!tokens.length" class="token-empty">{{ t("暂无访问令牌") }}</div>
    <div v-else class="token-list">
      <div v-for="token in tokens" :key="token.id" class="token-item" :class="{ expired: token.expired }">
        <div class="token-main">
          <div class="token-title">
            <strong>{{ token.name }}</strong>
            <code>{{ token.prefix }}…</code>
            <span v-for="scope in token.scopes" :key="scope" class="token-scope">{{ scopeLabel(scope) }}</span>
            <span v-if="token.expired" class="token-scope danger">{{ t("已过期") }}</span>
          </div>
          <div class="token-meta">
            <span>{{ t("创建：") }}{{ formatDateTime(token.created_at, { fallback: t("未知") }) }}</span>
            <span
              >{{ t("最近使用：")
              }}{{ token.last_used_at ? formatDateTime(token.last_used_at, { fallback: t("未知") }) : t("从未使用") }}</span
            >
            <span>{{ t("到期：") }}{{ token.expires_at ? formatDateTime(token.expires_at, { fallback: t("未知") }) : t("永不过期") }}</span>
          </div>
        </div>
        <el-button size="small" type="danger" plain :loading="revokingId === token.id" @click="revokeToken(token)">
          {{ t("撤销") }}
        </el-button>
      </div>
    </div>

    <template #footer>
      <el-button @click="visible = false">{{ t("关闭") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.token-created {
  padding: 12px 14px;
  margin-bottom: 16px;
  border: 1px solid var(--accent-border-strong);
  border-radius: 12px;
  background: var(--accent-soft);
}
.token-value {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-top: 8px;
}
.token-value code {
  display: block;
  min-width: 0;
  overflow-wrap: anywhere;
  font-size: 12.5px;
}
.token-create-form {
  padding-bottom: 14px;
  margin-bottom: 14px;
  border-bottom: 1px solid var(--line);
}
.token-form-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 180px;
  gap: 12px;
}
.token-form-grid :deep(.el-select) {
  width: 100%;
}
.token-empty {
  padding: 24px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
.token-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  max-height: 40vh;
  overflow-y: auto;
}
.token-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
}
.token-item.expired {
  opacity: 0.72;
}
.token-main {
  min-width: 0;
  flex: 1;
}
.token-title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: 13px;
}
.token-title code {
  color: var(--muted);
  font-size: 12px;
}
.token-scope {
  padding: 2px 7px;
  border-radius: 99px;
  font-size: 10.5px;
  font-weight: 700;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
}
.token-scope.danger {
  color: var(--danger, #c45656);
  background: transparent;
  border-color: currentColor;
}
.token-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
  margin-top: 5px;
  color: var(--muted);
  font-size: 12px;
}
@media (max-width: 560px) {
  .token-form-grid {
    grid-template-columns: 1fr;
  }
}
</style>
