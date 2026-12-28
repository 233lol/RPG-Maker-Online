<script setup lang="ts">
import { computed, onMounted, reactive, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Delete, Edit, Plus, Refresh, UserFilled, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { User, UserGroup } from "../types";
import { t } from "../i18n";
import { formatDateTime } from "../format";

const groups = ref<UserGroup[]>([]);
const users = ref<User[]>([]);
const loading = ref(true);
const error = ref("");
const busyId = ref<number | null>(null);

const userMap = computed(() => new Map(users.value.map((u) => [u.id, u])));
const selectableUsers = computed(() => [...users.value].sort((a, b) => a.username.localeCompare(b.username, "zh-Hans-CN")));

function memberNames(g: UserGroup): string[] {
  return g.member_ids.map((id) => userMap.value.get(id)?.username || `#${id}`);
}

function userLabel(u: User): string {
  const suffix: string[] = [];
  if (u.role === "admin") suffix.push(t("管理员"));
  if (u.disabled) suffix.push(t("已禁用"));
  return suffix.length ? `${u.username}（${suffix.join(" · ")}）` : u.username;
}

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    const [groupsRes, usersRes] = await Promise.all([
      api<{ groups: UserGroup[] }>("/admin/groups"),
      api<{ users: User[] }>("/admin/users"),
    ]);
    groups.value = groupsRes.groups || [];
    users.value = usersRes.users || [];
  } catch (e: any) {
    error.value = e?.message || t("读取分组失败");
  } finally {
    loading.value = false;
  }
}

onMounted(() => void load());

const editorVisible = ref(false);
const editorSaving = ref(false);
const editingId = ref<number | null>(null);
const form = reactive({ name: "", note: "" });

function openCreate() {
  editingId.value = null;
  form.name = "";
  form.note = "";
  editorVisible.value = true;
}

function openEdit(g: UserGroup) {
  editingId.value = g.id;
  form.name = g.name;
  form.note = g.note;
  editorVisible.value = true;
}

async function saveEditor() {
  if (!form.name.trim()) {
    ElMessage.warning(t("请输入分组名称"));
    return;
  }
  editorSaving.value = true;
  try {
    const body = { name: form.name.trim(), note: form.note.trim() };
    if (editingId.value) {
      await api(`/admin/groups/${editingId.value}`, { method: "PATCH", body });
      ElMessage.success(t("分组已更新"));
    } else {
      await api("/admin/groups", { method: "POST", body });
      ElMessage.success(t("分组已创建"));
    }
    editorVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存分组失败"));
  } finally {
    editorSaving.value = false;
  }
}

const membersVisible = ref(false);
const membersSaving = ref(false);
const membersTarget = ref<UserGroup | null>(null);
const memberIds = ref<number[]>([]);

function openMembers(g: UserGroup) {
  membersTarget.value = g;
  memberIds.value = [...g.member_ids];
  membersVisible.value = true;
}

async function saveMembers() {
  if (!membersTarget.value) return;
  membersSaving.value = true;
  try {
    await api(`/admin/groups/${membersTarget.value.id}/members`, {
      method: "PUT",
      body: { user_ids: memberIds.value },
    });
    ElMessage.success(t("分组成员已更新"));
    membersVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存分组成员失败"));
  } finally {
    membersSaving.value = false;
  }
}

async function removeGroup(g: UserGroup) {
  try {
    await ElMessageBox.confirm(
      t("确定删除分组“{name}”吗？分组成员不会受到影响，但所有通过该分组授权的受限游戏会立即撤销这部分访问权限，相关运行会话会失效。", {
        name: g.name,
      }),
      t("删除用户分组"),
      {
        type: "warning",
        confirmButtonText: t("删除分组"),
        cancelButtonText: t("取消"),
        confirmButtonClass: "el-button--danger",
      }
    );
  } catch {
    return;
  }
  busyId.value = g.id;
  try {
    await api(`/admin/groups/${g.id}`, { method: "DELETE" });
    ElMessage.success(t("分组已删除"));
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除分组失败"));
  } finally {
    busyId.value = null;
  }
}
</script>

<template>
  <div class="page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · GROUPS</p>
        <h1>{{ t("用户分组") }}</h1>
        <p class="sub">{{ t("把多个玩家编为一个分组，在游戏访问权限中可按分组授权受限游戏；成员变动会立即生效。") }}</p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()">
          <el-icon><Refresh /></el-icon>
        </el-button>
        <el-button type="primary" @click="openCreate">
          <el-icon><Plus /></el-icon>
          <span>{{ t("新建分组") }}</span>
        </el-button>
      </div>
    </div>

    <div v-if="error && groups.length" class="panel state-box state-error compact" role="alert">
      <span class="state-desc">{{ error }}</span>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-if="error && !groups.length" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取分组失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <section v-else class="panel groups-panel">
      <el-table v-if="groups.length" :data="groups" row-key="id" style="width: 100%">
        <el-table-column :label="t('分组')" min-width="220">
          <template #default="{ row }">
            <div class="group-name">{{ row.name }}</div>
            <div v-if="row.note" class="group-note">{{ row.note }}</div>
          </template>
        </el-table-column>
        <el-table-column :label="t('成员')" min-width="260">
          <template #default="{ row }">
            <div class="member-count">{{ t("{n} 名成员", { n: row.member_ids.length }) }}</div>
            <div v-if="row.member_ids.length" class="member-tags">
              <el-tag v-for="name in memberNames(row).slice(0, 5)" :key="name" size="small" effect="plain">{{ name }}</el-tag>
              <span v-if="row.member_ids.length > 5" class="member-more">+{{ row.member_ids.length - 5 }}</span>
            </div>
            <span v-else class="member-empty">{{ t("暂无成员") }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('更新时间')" width="180">
          <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column :label="t('操作')" width="220" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openMembers(row)">
              <el-icon><UserFilled /></el-icon>{{ t("成员") }}
            </el-button>
            <el-button link type="primary" @click="openEdit(row)">
              <el-icon><Edit /></el-icon>{{ t("编辑") }}
            </el-button>
            <el-button link type="danger" :loading="busyId === row.id" @click="removeGroup(row)">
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
          ><el-icon><UserFilled /></el-icon
        ></span>
        <div class="state-title">{{ t("还没有用户分组") }}</div>
        <p class="state-desc">{{ t("创建分组把多个玩家归为一组，然后可在游戏访问权限中按分组授权。") }}</p>
        <div class="state-actions">
          <el-button type="primary" @click="openCreate">{{ t("新建分组") }}</el-button>
        </div>
      </div>
    </section>

    <el-dialog v-model="editorVisible" :title="editingId ? t('编辑用户分组') : t('新建用户分组')" width="min(480px, 94vw)" append-to-body>
      <el-form label-position="top" @submit.prevent="saveEditor">
        <el-form-item :label="t('分组名称')">
          <el-input v-model="form.name" maxlength="64" show-word-limit :placeholder="t('例如：家人 / 联机小队')" />
        </el-form-item>
        <el-form-item :label="t('备注（可选）')">
          <el-input
            v-model="form.note"
            type="textarea"
            :rows="3"
            maxlength="500"
            show-word-limit
            :placeholder="t('记录这个分组的用途或成员说明')"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="editorVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="editorSaving" @click="saveEditor">{{ t("保存") }}</el-button>
      </template>
    </el-dialog>

    <el-dialog
      v-model="membersVisible"
      :title="`${t('管理分组成员')} · ${membersTarget?.name || ''}`"
      width="min(620px, 94vw)"
      append-to-body
    >
      <p class="dialog-hint">
        {{ t("选择属于该分组的玩家。取消成员后，该玩家会立即失去仅通过此分组获得的受限游戏访问权限，相关运行会话会失效。") }}
      </p>
      <el-select
        v-model="memberIds"
        multiple
        filterable
        collapse-tags
        collapse-tags-tooltip
        style="width: 100%"
        :placeholder="t('选择分组成员')"
      >
        <el-option v-for="u in selectableUsers" :key="u.id" :label="userLabel(u)" :value="u.id" />
      </el-select>
      <template #footer>
        <el-button @click="membersVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="membersSaving" @click="saveMembers">{{ t("保存成员") }}</el-button>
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
.groups-panel {
  padding: 12px 18px 18px;
}
.group-name {
  font-size: 13.5px;
  font-weight: 700;
  color: var(--text);
  word-break: break-word;
}
.group-note {
  margin-top: 3px;
  color: var(--muted);
  font-size: 12px;
  line-height: 1.5;
  word-break: break-word;
}
.member-count {
  font-size: 12.5px;
  color: var(--muted);
  margin-bottom: 5px;
}
.member-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 5px;
}
.member-more,
.member-empty {
  color: var(--faint);
  font-size: 12px;
}
</style>
