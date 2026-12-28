<script setup lang="ts">
import { ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { api, auth } from "../../api";
import { t } from "../../i18n";

const visible = defineModel<boolean>({ required: true });
const loading = ref(false);
const saving = ref(false);
const setup = ref<{ secret: string; otpauth_url: string; issuer: string; account: string } | null>(null);
const code = ref("");
const password = ref("");
const recoveryCodes = ref<string[]>([]);

function resetState() {
  setup.value = null;
  code.value = "";
  password.value = "";
  recoveryCodes.value = [];
}

watch(visible, (open) => {
  if (open) resetState();
});

async function startSetup() {
  loading.value = true;
  try {
    const res = await api<{ secret: string; otpauth_url: string; issuer: string; account: string }>("/me/totp/setup", { method: "POST" });
    setup.value = res;
    code.value = "";
    recoveryCodes.value = [];
  } catch (e: any) {
    ElMessage.error(e?.message || t("生成密钥失败"));
  } finally {
    loading.value = false;
  }
}

async function enable() {
  if (!code.value.trim()) {
    ElMessage.warning(t("请输入验证码"));
    return;
  }
  saving.value = true;
  try {
    const res = await api<{ ok: boolean; recovery_codes: string[] }>("/me/totp/enable", {
      method: "POST",
      body: { code: code.value.trim() },
    });
    recoveryCodes.value = res.recovery_codes || [];
    setup.value = null;
    if (auth.user) auth.user.totp_enabled = true;
    ElMessage.success(t("两步验证已启用"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("启用失败"));
  } finally {
    saving.value = false;
  }
}

async function disable() {
  if (!password.value) {
    ElMessage.warning(t("请输入当前密码"));
    return;
  }
  saving.value = true;
  try {
    await api("/me/totp/disable", { method: "POST", body: { password: password.value } });
    if (auth.user) auth.user.totp_enabled = false;
    resetState();
    ElMessage.success(t("两步验证已关闭"));
    visible.value = false;
  } catch (e: any) {
    ElMessage.error(e?.message || t("关闭失败"));
  } finally {
    saving.value = false;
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
</script>

<template>
  <el-dialog v-model="visible" :title="t('两步验证（TOTP）')" width="min(520px, 94vw)" @closed="resetState" append-to-body>
    <template v-if="recoveryCodes.length">
      <p class="dialog-hint">{{ t("请妥善保存以下恢复码。它们只能显示这一次；丢失验证器时可用恢复码登录，每个恢复码只能使用一次。") }}</p>
      <div class="recovery-codes">
        <code v-for="c in recoveryCodes" :key="c">{{ c }}</code>
      </div>
      <el-button size="small" @click="copyText(recoveryCodes.join('\n'))">{{ t("复制") }}</el-button>
    </template>
    <template v-else-if="auth.user?.totp_enabled">
      <p class="dialog-hint">{{ t("两步验证已启用") }} · {{ t("开启后，登录时需要输入验证器中的 6 位验证码。") }}</p>
      <el-form label-position="top" @submit.prevent="disable">
        <el-form-item :label="t('当前密码')">
          <el-input v-model="password" type="password" show-password autocomplete="current-password" />
        </el-form-item>
      </el-form>
      <p class="dialog-hint">{{ t("关闭后登录只需要密码。需要输入当前密码确认。") }}</p>
    </template>
    <template v-else-if="setup">
      <p class="dialog-hint">{{ t("在验证器应用中手动添加账号，或导入下面的密钥：") }}</p>
      <div class="totp-secret">
        <div>
          <span>{{ t("账号") }}</span><code>{{ setup.account }}</code>
        </div>
        <div>
          <span>{{ t("密钥") }}</span><code>{{ setup.secret }}</code>
        </div>
      </div>
      <div class="totp-copy-actions">
        <el-button size="small" @click="copyText(setup.secret)">{{ t("复制密钥") }}</el-button>
        <el-button size="small" @click="copyText(setup.otpauth_url)">{{ t("复制 otpauth 链接") }}</el-button>
      </div>
      <el-form label-position="top" @submit.prevent="enable">
        <el-form-item :label="t('验证码（6 位）')">
          <el-input v-model="code" maxlength="6" inputmode="numeric" autocomplete="one-time-code" />
        </el-form-item>
      </el-form>
    </template>
    <template v-else>
      <p class="dialog-hint">{{ t("使用 Google Authenticator、Microsoft Authenticator、1Password 等验证器应用保护账号登录。") }}</p>
      <p class="dialog-hint">{{ t("开启后，登录时需要输入验证器中的 6 位验证码。") }}</p>
    </template>
    <template #footer>
      <template v-if="recoveryCodes.length">
        <el-button type="primary" @click="visible = false">{{ t("我已保存恢复码") }}</el-button>
      </template>
      <template v-else-if="auth.user?.totp_enabled">
        <el-button @click="visible = false">{{ t("取消") }}</el-button>
        <el-button type="danger" :loading="saving" @click="disable">{{ t("关闭两步验证") }}</el-button>
      </template>
      <template v-else-if="setup">
        <el-button @click="setup = null">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="saving" @click="enable">{{ t("验证并启用") }}</el-button>
      </template>
      <template v-else>
        <el-button @click="visible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="loading" @click="startSetup">{{ t("开始设置") }}</el-button>
      </template>
    </template>
  </el-dialog>
</template>

<style scoped>
.recovery-codes {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  margin: 14px 0;
  padding: 12px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
}
.recovery-codes code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13.5px;
  letter-spacing: 0.04em;
  text-align: center;
  user-select: all;
}
.totp-secret {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 12px 0 10px;
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
}
.totp-secret > div {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.totp-secret span {
  flex: none;
  width: 52px;
  color: var(--muted);
  font-size: 12px;
}
.totp-secret code {
  min-width: 0;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  word-break: break-all;
  user-select: all;
}
.totp-copy-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
}
</style>
