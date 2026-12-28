<script setup lang="ts">
import { onMounted, ref } from "vue";
import { useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { ArrowDown, Coin, Delete, Files, Key, Plus, Refresh, User as UserIcon, Warning } from "@element-plus/icons-vue";
import { api, auth } from "../api";
import type { User } from "../types";
import { t } from "../i18n";
import { formatBytes, formatDate } from "../format";
import UserBatchDialog from "../components/admin-users/UserBatchDialog.vue";
import UserCreateDialog from "../components/admin-users/UserCreateDialog.vue";
import UserImportDialog from "../components/admin-users/UserImportDialog.vue";
import UserQuotaDialog from "../components/admin-users/UserQuotaDialog.vue";
import UserResetPasswordDialog from "../components/admin-users/UserResetPasswordDialog.vue";

const users = ref<User[]>([]);
const page = ref(1);
const pageSize = ref(50);
const total = ref(0);
const router = useRouter();
const loading = ref(false);
const error = ref("");
const busyId = ref<number | null>(null);

const selectedUserIds = ref<number[]>([]);

const addVisible = ref(false);
const resetVisible = ref(false);
const resetTarget = ref<User | null>(null);
const quotaVisible = ref(false);
const quotaTarget = ref<User | null>(null);
const batchVisible = ref(false);
const importVisible = ref(false);

function onUserSelectionChange(rows: User[]) {
  selectedUserIds.value = rows.map((r) => r.id);
}

function openBatchDialog() {
  if (!selectedUserIds.value.length) {
    ElMessage.warning(t("请先勾选要操作的用户"));
    return;
  }
  batchVisible.value = true;
}

function onBatchDone() {
  selectedUserIds.value = [];
  void load(true);
}

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    const params = new URLSearchParams({ page: String(page.value), page_size: String(pageSize.value) });
    const res = await api<{ users: User[]; total?: number; page?: number; page_size?: number }>(
      `/admin/users?${params.toString()}`
    );
    if (res.users.length === 0 && (res.total || 0) > 0 && page.value > 1) {
      page.value = Math.max(1, Math.ceil((res.total || 0) / pageSize.value));
      await load(silent);
      return;
    }
    users.value = res.users;
    total.value = typeof res.total === "number" ? res.total : res.users.length;
    if (typeof res.page === "number" && res.page > 0) page.value = res.page;
    if (typeof res.page_size === "number" && res.page_size > 0) pageSize.value = res.page_size;
  } catch (e: any) {
    error.value = e?.message || t("读取用户列表失败");
  } finally {
    loading.value = false;
  }
}

function onPageChange(next: number) {
  if (next === page.value) return;
  page.value = next;
  selectedUserIds.value = [];
  void load(true);
}

function onPageSizeChange(size: number) {
  if (size === pageSize.value) return;
  pageSize.value = size;
  page.value = 1;
  selectedUserIds.value = [];
  void load(true);
}

onMounted(() => void load());

function openAdd() {
  addVisible.value = true;
}

function openReset(u: User) {
  resetTarget.value = u;
  resetVisible.value = true;
}

function openQuota(u: User) {
  quotaTarget.value = u;
  quotaVisible.value = true;
}

function openImport() {
  importVisible.value = true;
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

    <div v-if="error && users.length" class="panel state-box state-error compact" role="alert">
      <span class="state-desc">{{ error }}</span>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-if="error && !users.length" class="panel state-box state-error" role="alert">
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
              :aria-label="`${t('角色')} ${row.username}`"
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
        <el-table-column :label="t('操作')" width="260" fixed="right" class-name="user-actions-col">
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
            <el-popover trigger="click" placement="bottom-end" :width="170" popper-class="row-more-popover">
              <template #reference>
                <el-button link type="primary">
                  {{ t("更多") }}<el-icon class="el-icon--right"><ArrowDown /></el-icon>
                </el-button>
              </template>
              <div class="row-more-menu">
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
              </div>
            </el-popover>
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
      <div v-if="total > 20" class="table-pager">
        <el-pagination
          :current-page="page"
          :page-size="pageSize"
          :total="total"
          :page-sizes="[20, 50, 100, 200]"
          layout="total, sizes, prev, pager, next"
          background
          small
          @current-change="onPageChange"
          @size-change="onPageSizeChange"
        />
      </div>
    </section>

    <UserBatchDialog v-model="batchVisible" :selected-ids="selectedUserIds" :self-id="auth.user?.id" @done="onBatchDone" />
    <UserImportDialog v-model="importVisible" @done="load(true)" />
    <UserCreateDialog v-model="addVisible" @saved="load(true)" />
    <UserQuotaDialog v-model="quotaVisible" :target="quotaTarget" @saved="load(true)" />
    <UserResetPasswordDialog v-model="resetVisible" :target="resetTarget" />
  </div>
</template>

<style scoped>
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
.users-panel :deep(.user-actions-col .cell) {
  flex-wrap: nowrap;
  white-space: nowrap;
}
.row-more-menu {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
}
.row-more-menu .el-button {
  margin-left: 0;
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
.empty-box.small {
  padding: 36px 18px;
}
</style>
