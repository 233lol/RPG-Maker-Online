<script setup lang="ts">
import { onMounted, reactive, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Plus, Refresh, User as UserIcon, Key, Delete } from "@element-plus/icons-vue";
import { api, auth } from "../api";
import type { User } from "../types";

const users = ref<User[]>([]);
const loading = ref(false);
const busyId = ref<number | null>(null);

const addVisible = ref(false);
const addSaving = ref(false);
const addForm = reactive({ username: "", password: "", role: "user" });

const resetVisible = ref(false);
const resetSaving = ref(false);
const resetTarget = ref<User | null>(null);
const resetPassword = ref("");

async function load(silent = false) {
  if (!silent) loading.value = true;
  try {
    const res = await api<{ users: User[] }>("/admin/users");
    users.value = res.users;
  } catch (e: any) {
    ElMessage.error(e?.message || "读取用户列表失败");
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
  if (!addForm.username.trim() || addForm.password.length < 8) {
    ElMessage.warning("请填写用户名，密码至少 8 位");
    return;
  }
  addSaving.value = true;
  try {
    await api("/admin/users", { method: "POST", body: { username: addForm.username.trim(), password: addForm.password, role: addForm.role } });
    ElMessage.success("用户已创建");
    addVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "创建失败");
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
  if (resetPassword.value.length < 8) {
    ElMessage.warning("新密码至少 8 位");
    return;
  }
  resetSaving.value = true;
  try {
    await api(`/admin/users/${resetTarget.value.id}`, { method: "PATCH", body: { password: resetPassword.value } });
    ElMessage.success("密码已重置");
    resetVisible.value = false;
  } catch (e: any) {
    ElMessage.error(e?.message || "重置失败");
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
    ElMessage.error(e?.message || "操作失败");
    await load(true);
  } finally {
    busyId.value = null;
  }
}

function changeRole(u: User, role: string) {
  if (role !== "admin" && role !== "user") return;
  void patchUser(u, { role }, "角色已更新");
}

function toggleDisabled(u: User) {
  const next = !u.disabled;
  if (next) {
    void ElMessageBox.confirm(`确定禁用用户“${u.username}”吗？该用户当前的游戏运行会话会被立即终止，存档会保留。`, "禁用用户", {
      type: "warning",
      confirmButtonText: "禁用",
      cancelButtonText: "取消",
    })
      .then(() => patchUser(u, { disabled: true }, "用户已禁用"))
      .catch(() => {});
  } else {
    void patchUser(u, { disabled: false }, "用户已启用");
  }
}

async function removeUser(u: User) {
  try {
    await ElMessageBox.confirm(`确定删除用户“${u.username}”吗？该用户的全部云端存档也会一并删除，且无法恢复。`, "删除用户", {
      type: "warning",
      confirmButtonText: "删除用户",
      cancelButtonText: "取消",
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  busyId.value = u.id;
  try {
    await api(`/admin/users/${u.id}`, { method: "DELETE" });
    ElMessage.success("用户已删除");
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || "删除失败");
  } finally {
    busyId.value = null;
  }
}

function formatDate(ts: number): string {
  return new Date(ts * 1000).toLocaleDateString("zh-CN", { year: "numeric", month: "2-digit", day: "2-digit" });
}
</script>

<template>
  <div class="page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · USERS</p>
        <h1>用户管理</h1>
        <p class="sub">每个玩家的存档按账号隔离保存在数据库。禁用或删除用户会立即终止其正在进行的游戏会话。</p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle title="刷新" @click="load()"><el-icon><Refresh /></el-icon></el-button>
        <el-button type="primary" @click="openAdd"><el-icon><Plus /></el-icon><span>新建用户</span></el-button>
      </div>
    </div>

    <section class="panel users-panel">
      <el-table v-if="users.length" :data="users" style="width: 100%">
        <el-table-column label="用户" min-width="200">
          <template #default="{ row }">
            <div class="user-cell">
              <span class="user-avatar" :class="{ admin: row.role === 'admin', disabled: row.disabled }">{{ row.username.slice(0, 1).toUpperCase() }}</span>
              <div>
                <div class="user-name">
                  {{ row.username }}
                  <span v-if="row.id === auth.user?.id" class="self-tag">当前账号</span>
                </div>
                <div class="user-id">ID {{ row.id }} · 创建于 {{ formatDate(row.created_at) }}</div>
              </div>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="角色" width="132">
          <template #default="{ row }">
            <el-select
              :model-value="row.role"
              size="small"
              style="width: 104px"
              :disabled="row.id === auth.user?.id || row.id === 1 || busyId === row.id"
              @change="(v: string) => changeRole(row, v)"
            >
              <el-option label="管理员" value="admin" />
              <el-option label="玩家" value="user" />
            </el-select>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <span class="status-tag" :class="row.disabled ? 'off' : 'on'">{{ row.disabled ? "已禁用" : "正常" }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="280" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openReset(row)"><el-icon><Key /></el-icon>重置密码</el-button>
            <el-button v-if="row.id !== auth.user?.id" link :type="row.disabled ? 'success' : 'warning'" :loading="busyId === row.id" @click="toggleDisabled(row)">
              {{ row.disabled ? "启用" : "禁用" }}
            </el-button>
            <el-button v-if="row.id !== auth.user?.id && row.id !== 1" link type="danger" :loading="busyId === row.id" @click="removeUser(row)">
              <el-icon><Delete /></el-icon>删除
            </el-button>
          </template>
        </el-table-column>
      </el-table>
      <div v-else-if="!loading" class="empty-box small">
        <el-icon :size="34" style="color: var(--faint)"><UserIcon /></el-icon>
        <div class="big">还没有用户</div>
      </div>
    </section>

    <el-dialog v-model="addVisible" title="新建用户" width="min(440px, 94vw)">
      <el-form label-position="top" @submit.prevent>
        <el-form-item label="用户名">
          <el-input v-model="addForm.username" placeholder="3-32 位字母、数字、下划线、横线或点" maxlength="32" autocomplete="off" />
        </el-form-item>
        <el-form-item label="初始密码">
          <el-input v-model="addForm.password" type="password" show-password placeholder="至少 8 位" autocomplete="new-password" />
        </el-form-item>
        <el-form-item label="角色">
          <el-radio-group v-model="addForm.role">
            <el-radio-button value="user">玩家</el-radio-button>
            <el-radio-button value="admin">管理员</el-radio-button>
          </el-radio-group>
        </el-form-item>
      </el-form>
      <p class="dialog-hint">玩家可以查看游戏库、运行游戏并管理自己的存档；管理员还可以扫描 / 登记游戏、编辑游戏信息和管理用户。</p>
      <template #footer>
        <el-button @click="addVisible = false">取消</el-button>
        <el-button type="primary" :loading="addSaving" @click="createUser">创建用户</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="resetVisible" :title="`重置密码 · ${resetTarget?.username || ''}`" width="min(420px, 94vw)">
      <el-form label-position="top" @submit.prevent>
        <el-form-item label="新密码">
          <el-input v-model="resetPassword" type="password" show-password placeholder="至少 8 位" autocomplete="new-password" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="resetVisible = false">取消</el-button>
        <el-button type="primary" :loading="resetSaving" @click="saveReset">保存新密码</el-button>
      </template>
    </el-dialog>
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
  background: rgba(127, 143, 255, 0.14);
  border: 1px solid rgba(127, 143, 255, 0.25);
  color: #c0c9ff;
  font-size: 10.5px;
  font-weight: 600;
}
.status-tag {
  display: inline-flex;
  padding: 2px 9px;
  border-radius: 99px;
  font-size: 11.5px;
  font-weight: 600;
}
.status-tag.on {
  color: #9ff0df;
  background: rgba(80, 218, 186, 0.12);
  border: 1px solid rgba(80, 218, 186, 0.25);
}
.status-tag.off {
  color: #ffb3ba;
  background: rgba(255, 110, 122, 0.13);
  border: 1px solid rgba(255, 110, 122, 0.28);
}
.dialog-hint {
  margin: 2px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.7;
}
.empty-box.small {
  padding: 36px 18px;
}
</style>
