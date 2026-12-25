<script setup lang="ts">
import { computed, onMounted, reactive, ref } from "vue";
import { useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { Coin, Plus, Refresh, User as UserIcon, Key, Delete, Files, Warning } from "@element-plus/icons-vue";
import { api, auth } from "../api";
import type { User } from "../types";
import { t } from "../i18n";
import { formatBytes, formatDate } from "../format";
import { numberInputValue } from "../numeric_input";

const users = ref<User[]>([]);
const router = useRouter();
const loading = ref(false);
const error = ref("");
const busyId = ref<number | null>(null);

const addVisible = ref(false);
const addSaving = ref(false);
const addForm = reactive({ username: "", password: "", role: "user" });

const resetVisible = ref(false);
const resetSaving = ref(false);
const resetTarget = ref<User | null>(null);
const resetPassword = ref("");

const quotaVisible = ref(false);
const quotaSaving = ref(false);
const quotaTarget = ref<User | null>(null);
const quotaMb = ref(0);

const selectedUserIds = ref<number[]>([]);
const passwordPlaceholder = computed(() =>
  auth.passwordMinLength > 0 ? t("至少 {n} 位", { n: auth.passwordMinLength }) : t("请输入密码")
);
const batchVisible = ref(false);
const batchSaving = ref(false);
const batchForm = reactive({
  disabledMode: "keep" as "keep" | "enable" | "disable",
  roleMode: "keep" as "keep" | "user" | "admin",
  quotaMode: "keep" as "keep" | "set" | "clear",
  quotaMb: 0,
});

function onUserSelectionChange(rows: User[]) {
  selectedUserIds.value = rows.map((r) => r.id);
}

function openBatchDialog() {
  if (!selectedUserIds.value.length) {
    ElMessage.warning(t("请先勾选要操作的用户"));
    return;
  }
  batchForm.disabledMode = "keep";
  batchForm.roleMode = "keep";
  batchForm.quotaMode = "keep";
  batchForm.quotaMb = 0;
  batchVisible.value = true;
}

async function submitBatch() {
  if (batchForm.disabledMode === "keep" && batchForm.roleMode === "keep" && batchForm.quotaMode === "keep") {
    ElMessage.warning(t("没有需要修改的内容"));
    return;
  }
  let batchQuotaBytes: number | null = null;
  if (batchForm.quotaMode === "set") {
    const mb = numberInputValue(batchForm.quotaMb);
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
  if ((batchForm.disabledMode === "disable" || batchForm.roleMode === "user") && selectedUserIds.value.includes(auth.user?.id || -1)) {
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
  batchSaving.value = true;
  try {
    const body: Record<string, unknown> = { ids: selectedUserIds.value };
    if (batchForm.disabledMode !== "keep") body.disabled = batchForm.disabledMode === "disable";
    if (batchForm.roleMode !== "keep") body.role = batchForm.roleMode;
    if (batchForm.quotaMode === "clear") body.quota_bytes = 0;
    else if (batchForm.quotaMode === "set" && batchQuotaBytes !== null) body.quota_bytes = batchQuotaBytes;
    const res = await api<{ updated: number }>("/admin/users/batch", { method: "POST", body });
    ElMessage.success(t("已更新 {n} 个用户", { n: res.updated }));
    batchVisible.value = false;
    selectedUserIds.value = [];
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量更新失败"));
  } finally {
    batchSaving.value = false;
  }
}

const importVisible = ref(false);
const importSaving = ref(false);
const importText = ref("");

function openImport() {
  importText.value = "";
  importVisible.value = true;
}

const importExample = "username,password,role,quota_mb\nalice,change-me-now,user,512\nbob,change-me-too,admin,0";

function importPreview(text: string): { names: string[]; admins: string[] } {
  const names: string[] = [];
  const admins: string[] = [];
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line || line.startsWith("#")) continue;
    const fields = line.split(",").map((s) => s.trim());
    if (i === 0 && fields[0] && fields[0].toLowerCase() === "username") continue;
    if (!fields[0]) continue;
    names.push(fields[0]);
    if ((fields[2] || "user").toLowerCase() === "admin") admins.push(fields[0]);
  }
  return { names, admins };
}

async function submitImport() {
  if (!importText.value.trim()) {
    ElMessage.warning(t("请粘贴要导入的用户数据"));
    return;
  }
  const preview = importPreview(importText.value);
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
  importSaving.value = true;
  try {
    const res = await api<{ count: number }>("/admin/users/import", { method: "POST", body: { text: importText.value } });
    ElMessage.success(t("已导入 {n} 个用户", { n: res.count }));
    importVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量导入失败"));
  } finally {
    importSaving.value = false;
  }
}

function openQuota(u: User) {
  quotaTarget.value = u;
  quotaMb.value = u.quota_bytes > 0 ? Math.round((u.quota_bytes / (1024 * 1024)) * 100) / 100 : 0;
  quotaVisible.value = true;
}

async function saveQuota() {
  if (!quotaTarget.value) return;
  const mb = numberInputValue(quotaMb.value);
  if (mb === null) {
    ElMessage.warning(t("请输入有效的配额"));
    return;
  }
  if (mb < 0) {
    ElMessage.warning(t("配额不能为负数"));
    return;
  }
  quotaSaving.value = true;
  try {
    const quotaBytes = Math.round(mb * 1024 * 1024);
    await api(`/admin/users/${quotaTarget.value.id}`, { method: "PATCH", body: { quota_bytes: quotaBytes } });
    ElMessage.success(quotaBytes > 0 ? t("配额已设为 {size}", { size: formatBytes(quotaBytes) }) : t("已取消该用户的存储配额限制"));
    quotaVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("设置配额失败"));
  } finally {
    quotaSaving.value = false;
  }
}

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    const res = await api<{ users: User[] }>("/admin/users");
    users.value = res.users;
  } catch (e: any) {
    error.value = e?.message || t("读取用户列表失败");
  } finally {
    loading.value = false;
  }
}

onMounted(() => void load());

function openAdd() {
  addForm.username = "";
  addForm.password = "";
  addForm.role = "user";
  addVisible.value = true;
}

async function createUser() {
  if (!addForm.username.trim() || !addForm.password) {
    ElMessage.warning(t("请填写用户名和密码"));
    return;
  }
  if (auth.passwordMinLength > 0 && addForm.password.length < auth.passwordMinLength) {
    ElMessage.warning(t("密码至少需要 {n} 位", { n: auth.passwordMinLength }));
    return;
  }
  addSaving.value = true;
  try {
    await api("/admin/users", {
      method: "POST",
      body: { username: addForm.username.trim(), password: addForm.password, role: addForm.role },
    });
    ElMessage.success(t("用户已创建"));
    addVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("创建失败"));
  } finally {
    addSaving.value = false;
  }
}

function openReset(u: User) {
  resetTarget.value = u;
  resetPassword.value = "";
  resetVisible.value = true;
}

async function saveReset() {
  if (!resetTarget.value) return;
  if (!resetPassword.value) {
    ElMessage.warning(t("请输入新密码"));
    return;
  }
  if (auth.passwordMinLength > 0 && resetPassword.value.length < auth.passwordMinLength) {
    ElMessage.warning(t("密码至少需要 {n} 位", { n: auth.passwordMinLength }));
    return;
  }
  resetSaving.value = true;
  try {
    await api(`/admin/users/${resetTarget.value.id}`, { method: "PATCH", body: { password: resetPassword.value } });
    ElMessage.success(t("密码已重置"));
    resetVisible.value = false;
  } catch (e: any) {
    ElMessage.error(e?.message || t("重置失败"));
  } finally {
    resetSaving.value = false;
  }
}

async function patchUser(u: User, body: Record<string, unknown>, okMessage: string) {
  busyId.value = u.id;
  try {
    const res = await api<{ user: User }>(`/admin/users/${u.id}`, { method: "PATCH", body });
    Object.assign(u, res.user);
    ElMessage.success(okMessage);
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
    await load(true);
  } finally {
    busyId.value = null;
  }
}

function changeRole(u: User, role: string) {
  if (role !== "admin" && role !== "user") return;
  void patchUser(u, { role }, t("角色已更新"));
}

function toggleDisabled(u: User) {
  const next = !u.disabled;
  if (next) {
    void ElMessageBox.confirm(
      t("确定禁用用户“{name}”吗？该用户当前的游戏运行会话会被立即终止，存档会保留。", { name: u.username }),
      t("禁用用户"),
      {
        type: "warning",
        confirmButtonText: t("禁用"),
        cancelButtonText: t("取消"),
      }
    )
      .then(() => patchUser(u, { disabled: true }, t("用户已禁用")))
      .catch(() => {});
  } else {
    void patchUser(u, { disabled: false }, t("用户已启用"));
  }
}

async function removeUser(u: User) {
  try {
    await ElMessageBox.confirm(
      t("确定删除用户“{name}”吗？该用户的全部云端存档也会一并删除，且无法恢复。", { name: u.username }),
      t("删除用户"),
      {
        type: "warning",
        confirmButtonText: t("删除用户"),
        cancelButtonText: t("取消"),
        confirmButtonClass: "el-button--danger",
      }
    );
  } catch {
    return;
  }
  busyId.value = u.id;
  try {
    await api(`/admin/users/${u.id}`, { method: "DELETE" });
    ElMessage.success(t("用户已删除"));
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除失败"));
  } finally {
    busyId.value = null;
  }
}

async function resetTOTP(u: User) {
  try {
    await ElMessageBox.confirm(
      t("确定重置用户“{name}”的两步验证吗？重置后该用户登录时不再需要验证码，可以重新设置。", { name: u.username }),
      t("重置两步验证"),
      { type: "warning", confirmButtonText: t("重置两步验证"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  await patchUser(u, { reset_totp: true }, t("已重置该用户的两步验证"));
}

async function forceLogout(u: User) {
  try {
    await ElMessageBox.confirm(
      t("确定让用户“{name}”的所有设备退出登录吗？其正在运行的游戏会话也会被终止，需要重新启动游戏。", { name: u.username }),
      t("强制下线"),
      { type: "warning", confirmButtonText: t("强制下线"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  busyId.value = u.id;
  try {
    await api(`/admin/users/${u.id}/logout`, { method: "POST" });
    ElMessage.success(t("已强制该用户所有设备下线"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    busyId.value = null;
  }
}
</script>

<template>
  <div class="page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · USERS</p>
        <h1>{{ t("用户管理") }}</h1>
        <p class="sub">{{ t("每个玩家的存档按账号隔离保存在数据库。禁用或删除用户会立即终止其正在进行的游戏会话。") }}</p>
      </div>
      <div class="head-actions">
        <el-button v-if="selectedUserIds.length" type="primary" plain @click="openBatchDialog">
          {{ t("批量操作") }} ({{ selectedUserIds.length }})
        </el-button>
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()"
          ><el-icon><Refresh /></el-icon
        ></el-button>
        <el-button @click="openImport">{{ t("批量导入") }}</el-button>
        <el-button type="primary" @click="openAdd"
          ><el-icon><Plus /></el-icon><span>{{ t("新建用户") }}</span></el-button
        >
      </div>
    </div>

    <div v-if="error" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取用户列表失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <section v-if="!error || users.length" class="panel users-panel">
      <el-table v-if="users.length" :data="users" row-key="id" style="width: 100%" @selection-change="onUserSelectionChange">
        <el-table-column type="selection" width="46" />
        <el-table-column :label="t('用户')" min-width="200">
          <template #default="{ row }">
            <div class="user-cell">
              <span class="user-avatar" :class="{ admin: row.role === 'admin', disabled: row.disabled }">{{
                row.username.slice(0, 1).toUpperCase()
              }}</span>
              <div>
                <div class="user-name">
                  {{ row.username }}
                  <span v-if="row.id === auth.user?.id" class="self-tag">{{ t("当前账号") }}</span>
                  <span v-if="row.totp_enabled" class="totp-tag" :title="t('两步验证')">2FA</span>
                </div>
                <div class="user-id">ID {{ row.id }} · {{ t("创建于") }} {{ formatDate(row.created_at) }}</div>
              </div>
            </div>
          </template>
        </el-table-column>
        <el-table-column :label="t('角色')" width="132">
          <template #default="{ row }">
            <el-select
              :model-value="row.role"
              size="small"
              style="width: 104px"
              :disabled="row.id === auth.user?.id || row.id === 1 || busyId === row.id"
              @change="(v: string) => changeRole(row, v)"
            >
              <el-option :label="t('管理员')" value="admin" />
              <el-option :label="t('玩家')" value="user" />
            </el-select>
          </template>
        </el-table-column>
        <el-table-column :label="t('存档 / 配额')" min-width="170">
          <template #default="{ row }">
            <div class="quota-used" :class="{ over: row.quota_bytes > 0 && (row.save_bytes || 0) > row.quota_bytes }">
              {{ formatBytes(row.save_bytes || 0) }} / {{ row.quota_bytes > 0 ? formatBytes(row.quota_bytes) : t("不限") }}
            </div>
            <div class="quota-sub">{{ t("{n} 个云端存档", { n: row.save_count || 0 }) }}</div>
            <div class="quota-sub">{{ t("全生命周期 {n}", { n: formatBytes(row.total_bytes || 0) }) }}</div>
          </template>
        </el-table-column>
        <el-table-column :label="t('状态')" width="100">
          <template #default="{ row }">
            <span class="status-tag" :class="row.disabled ? 'off' : 'on'">{{ row.disabled ? t("已禁用") : t("正常") }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('操作')" width="380" fixed="right" class-name="user-actions-col">
          <template #default="{ row }">
            <el-button link type="primary" @click="router.push(`/admin/users/${row.id}/saves`)"
              ><el-icon><Files /></el-icon>{{ t("存档") }}</el-button
            >
            <el-button link type="primary" @click="openQuota(row)"
              ><el-icon><Coin /></el-icon>{{ t("配额") }}</el-button
            >
            <el-button link type="primary" @click="openReset(row)"
              ><el-icon><Key /></el-icon>{{ t("重置密码") }}</el-button
            >
            <el-button
              v-if="row.totp_enabled && row.id !== auth.user?.id"
              link
              type="warning"
              :loading="busyId === row.id"
              @click="resetTOTP(row)"
            >
              {{ t("重置两步验证") }}
            </el-button>
            <el-button v-if="row.id !== auth.user?.id" link type="warning" :loading="busyId === row.id" @click="forceLogout(row)">
              {{ t("强制下线") }}
            </el-button>
            <el-button
              v-if="row.id !== auth.user?.id"
              link
              :type="row.disabled ? 'success' : 'warning'"
              :loading="busyId === row.id"
              @click="toggleDisabled(row)"
            >
              {{ row.disabled ? t("启用") : t("禁用") }}
            </el-button>
            <el-button
              v-if="row.id !== auth.user?.id && row.id !== 1"
              link
              type="danger"
              :loading="busyId === row.id"
              @click="removeUser(row)"
            >
              <el-icon><Delete /></el-icon>{{ t("删除") }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
      <div v-else-if="loading" class="state-box compact">
        <el-icon class="is-loading" :size="24"><Refresh /></el-icon>
        <div class="muted">{{ t("正在读取…") }}</div>
      </div>
      <div v-else class="state-box compact">
        <span class="state-icon"
          ><el-icon><UserIcon /></el-icon
        ></span>
        <div class="state-title">{{ t("还没有用户") }}</div>
        <p class="state-desc">{{ t("点击“新建用户”创建第一个玩家或管理员账号。") }}</p>
      </div>
    </section>

    <el-dialog v-model="batchVisible" :title="t('批量编辑用户')" width="min(520px, 96vw)">
      <p class="batch-tip">{{ t("将对选中的 {n} 个用户应用以下修改。", { n: selectedUserIds.length }) }}</p>
      <el-form label-position="top">
        <el-form-item :label="t('账号状态')">
          <el-radio-group v-model="batchForm.disabledMode">
            <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
            <el-radio-button value="enable">{{ t("启用") }}</el-radio-button>
            <el-radio-button value="disable">{{ t("禁用") }}</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item :label="t('角色')">
          <el-radio-group v-model="batchForm.roleMode">
            <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
            <el-radio-button value="user">{{ t("玩家") }}</el-radio-button>
            <el-radio-button value="admin">{{ t("管理员") }}</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item :label="t('存储配额')">
          <el-radio-group v-model="batchForm.quotaMode">
            <el-radio-button value="keep">{{ t("不修改") }}</el-radio-button>
            <el-radio-button value="set">{{ t("设为") }}</el-radio-button>
            <el-radio-button value="clear">{{ t("不限") }}</el-radio-button>
          </el-radio-group>
          <el-input-number
            v-if="batchForm.quotaMode === 'set'"
            v-model="batchForm.quotaMb"
            :min="0"
            :precision="2"
            style="margin-left: 10px"
          />
          <span v-if="batchForm.quotaMode === 'set'" style="margin-left: 6px; color: var(--muted)">MB</span>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="batchVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="batchSaving" @click="submitBatch">{{ t("应用修改") }}</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="importVisible" :title="t('批量导入用户')" width="min(560px, 96vw)">
      <p class="batch-tip">
        {{ t("每行一个用户：username,password,role,quota_mb。role 可省略（默认 user），quota_mb 为 0 或省略表示不限。首行表头可保留。") }}
      </p>
      <details class="import-example">
        <summary>{{ t("查看示例") }}</summary>
        <pre>{{ importExample }}</pre>
      </details>
      <el-input v-model="importText" type="textarea" :rows="10" spellcheck="false" placeholder="username,password,role,quota_mb" />
      <template #footer>
        <el-button @click="importVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="importSaving" @click="submitImport">{{ t("开始导入") }}</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="addVisible" :title="t('新建用户')" width="min(440px, 94vw)">
      <el-form label-position="top" @submit.prevent>
        <el-form-item :label="t('用户名')">
          <el-input v-model="addForm.username" :placeholder="t('3-32 位字母、数字、下划线、横线或点')" maxlength="32" autocomplete="off" />
        </el-form-item>
        <el-form-item :label="t('初始密码')">
          <el-input
            v-model="addForm.password"
            type="password"
            show-password
            :placeholder="passwordPlaceholder"
            autocomplete="new-password"
          />
        </el-form-item>
        <el-form-item :label="t('角色')">
          <el-radio-group v-model="addForm.role">
            <el-radio-button value="user">{{ t("玩家") }}</el-radio-button>
            <el-radio-button value="admin">{{ t("管理员") }}</el-radio-button>
          </el-radio-group>
        </el-form-item>
      </el-form>
      <p class="dialog-hint">
        {{ t("玩家可以查看游戏库、运行游戏并管理自己的存档；管理员还可以扫描 / 登记游戏、编辑游戏信息和管理用户。") }}
      </p>
      <template #footer>
        <el-button @click="addVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="addSaving" @click="createUser">{{ t("创建用户") }}</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="quotaVisible" :title="`${t('存档配额')} · ${quotaTarget?.username || ''}`" width="min(420px, 94vw)">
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
            n: formatBytes(quotaTarget?.save_bytes || 0),
            c: quotaTarget?.save_count || 0,
          })
        }}
      </p>
      <div v-if="quotaTarget" class="usage-breakdown">
        <div>
          <span>{{ t("历史版本") }}</span><strong
            >{{ quotaTarget.revision_count || 0 }} · {{ formatBytes(quotaTarget.revision_bytes || 0) }}</strong
          >
        </div>
        <div>
          <span>{{ t("存档快照") }}</span><strong
            >{{ quotaTarget.snapshot_count || 0 }} · {{ formatBytes(quotaTarget.snapshot_bytes || 0) }}</strong
          >
        </div>
        <div>
          <span>{{ t("插件存储") }}</span><strong
            >{{ quotaTarget.plugin_count || 0 }} · {{ formatBytes(quotaTarget.plugin_bytes || 0) }}</strong
          >
        </div>
        <div class="total">
          <span>{{ t("逻辑占用合计") }}</span><strong>{{ formatBytes(quotaTarget.total_bytes || 0) }}</strong>
        </div>
      </div>
      <template #footer>
        <el-button @click="quotaVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="quotaSaving" @click="saveQuota">{{ t("保存配额") }}</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="resetVisible" :title="`${t('重置密码')} · ${resetTarget?.username || ''}`" width="min(420px, 94vw)">
      <el-form label-position="top" @submit.prevent>
        <el-form-item :label="t('新密码')">
          <el-input v-model="resetPassword" type="password" show-password :placeholder="passwordPlaceholder" autocomplete="new-password" />
        </el-form-item>
      </el-form>
      <p class="dialog-hint">
        {{ t("重置密码后，该用户在所有设备上的管理器登录会话与游戏运行会话都会被立即退出，需要使用新密码重新登录。") }}
      </p>
      <template #footer>
        <el-button @click="resetVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="resetSaving" @click="saveReset">{{ t("保存新密码") }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.batch-tip {
  margin: 0 0 12px;
  color: var(--muted);
  line-height: 1.6;
}
.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.users-panel {
  padding: 10px 18px 18px;
}
.users-panel :deep(.user-actions-col .cell) {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 2px 8px;
}
.users-panel :deep(.user-actions-col .el-button + .el-button) {
  margin-left: 0;
}
.users-panel :deep(.user-actions-col .el-button.is-link) {
  height: auto;
  padding: 2px 0;
}
.user-cell {
  display: flex;
  align-items: center;
  gap: 11px;
}
.user-avatar {
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  flex: none;
  border-radius: 50%;
  background: linear-gradient(135deg, #5d8b8b, #33515c);
  color: #eaf6f5;
  font-weight: 800;
  font-size: 15px;
}
.user-avatar.admin {
  background: linear-gradient(135deg, #8b9aff, #5b6ee6);
  color: #0d1020;
}
.user-avatar.disabled {
  filter: grayscale(1);
  opacity: 0.6;
}
.user-name {
  display: flex;
  align-items: center;
  gap: 7px;
  font-weight: 600;
  color: var(--text);
}
.user-id {
  color: var(--faint);
  font-size: 11.5px;
  margin-top: 2px;
}
.self-tag {
  padding: 1px 6px;
  border-radius: 99px;
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
  color: var(--tag-text);
  font-size: 10.5px;
  font-weight: 600;
}
.totp-tag {
  padding: 1px 6px;
  border-radius: 99px;
  background: var(--success-soft);
  border: 1px solid var(--success-border);
  color: var(--success-text);
  font-size: 10.5px;
  font-weight: 700;
}
.status-tag {
  display: inline-flex;
  padding: 2px 9px;
  border-radius: 99px;
  font-size: 11.5px;
  font-weight: 600;
}
.status-tag.on {
  color: var(--success-text);
  background: var(--success-soft);
  border: 1px solid var(--success-border);
}
.status-tag.off {
  color: var(--danger-text);
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
}
.dialog-hint {
  margin: 2px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.7;
}
.quota-used {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text);
  white-space: nowrap;
}
.quota-used.over {
  color: var(--danger-text);
}
.quota-sub {
  margin-top: 2px;
  color: var(--faint);
  font-size: 11.5px;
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
.empty-box.small {
  padding: 36px 18px;
}
</style>
