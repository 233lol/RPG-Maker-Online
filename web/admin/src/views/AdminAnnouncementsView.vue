<script setup lang="ts">
import { onMounted, reactive, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Bell, Delete, Edit, Plus, Refresh, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { Announcement } from "../types";
import { t } from "../i18n";
import { formatDateTime } from "../format";

const items = ref<Announcement[]>([]);
const loading = ref(true);
const error = ref("");
const busyId = ref<number | null>(null);

const dialogVisible = ref(false);
const editingId = ref<number | null>(null);
const saving = ref(false);
const form = reactive({
  title: "",
  body: "",
  level: "info",
  active: true,
});

const levels = ["info", "success", "warning", "error"] as const;

const levelLabels: Record<string, string> = {
  info: "通知",
  success: "更新",
  warning: "提醒",
  error: "重要",
};

function levelLabel(level: string): string {
  return t(levelLabels[level] || level);
}

function levelTagType(level: string): "success" | "warning" | "danger" | "info" {
  if (level === "success") return "success";
  if (level === "warning") return "warning";
  if (level === "error") return "danger";
  return "info";
}

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    const res = await api<{ announcements: Announcement[] }>("/admin/announcements");
    items.value = res.announcements || [];
  } catch (e: any) {
    error.value = e?.message || t("读取公告失败");
  } finally {
    loading.value = false;
  }
}

onMounted(() => void load());

function openCreate() {
  editingId.value = null;
  form.title = "";
  form.body = "";
  form.level = "info";
  form.active = true;
  dialogVisible.value = true;
}

function openEdit(a: Announcement) {
  editingId.value = a.id;
  form.title = a.title;
  form.body = a.body;
  form.level = levels.includes(a.level as any) ? a.level : "info";
  form.active = a.active;
  dialogVisible.value = true;
}

async function saveAnnouncement() {
  if (!form.title.trim()) {
    ElMessage.warning(t("请填写公告标题"));
    return;
  }
  if (!form.body.trim()) {
    ElMessage.warning(t("请填写公告内容"));
    return;
  }
  saving.value = true;
  try {
    const body = { title: form.title.trim(), body: form.body.trim(), level: form.level, active: form.active };
    if (editingId.value) {
      await api(`/admin/announcements/${editingId.value}`, { method: "PATCH", body });
      ElMessage.success(t("公告已更新"));
    } else {
      await api("/admin/announcements", { method: "POST", body });
      ElMessage.success(t("公告已发布"));
    }
    dialogVisible.value = false;
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存公告失败"));
  } finally {
    saving.value = false;
  }
}

async function toggleActive(a: Announcement, active: boolean) {
  busyId.value = a.id;
  try {
    const res = await api<{ announcement: Announcement }>(`/admin/announcements/${a.id}`, {
      method: "PATCH",
      body: { active },
    });
    Object.assign(a, res.announcement);
    ElMessage.success(active ? t("公告已启用") : t("公告已停用"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
    await load(true);
  } finally {
    busyId.value = null;
  }
}

async function removeAnnouncement(a: Announcement) {
  try {
    await ElMessageBox.confirm(t("确定删除公告“{name}”吗？已关闭该公告的玩家将不再看到它。", { name: a.title }), t("删除公告"), {
      type: "warning",
      confirmButtonText: t("删除公告"),
      cancelButtonText: t("取消"),
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  busyId.value = a.id;
  try {
    await api(`/admin/announcements/${a.id}`, { method: "DELETE" });
    ElMessage.success(t("公告已删除"));
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除公告失败"));
  } finally {
    busyId.value = null;
  }
}
</script>

<template>
  <div class="page announcements-page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · ANNOUNCEMENTS</p>
        <h1>{{ t("公告管理") }}</h1>
        <p class="sub">
          {{ t("发布维护通知、更新说明或活动公告。启用中的公告会显示在管理器页面顶部，玩家可以逐条关闭；更新公告后会重新提醒。") }}
        </p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()">
          <el-icon><Refresh /></el-icon>
        </el-button>
        <el-button type="primary" @click="openCreate">
          <el-icon><Plus /></el-icon>
          <span>{{ t("发布公告") }}</span>
        </el-button>
      </div>
    </div>

    <div v-if="error && items.length" class="panel state-box state-error compact" role="alert">
      <span class="state-desc">{{ error }}</span>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-if="error && !items.length" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取公告失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <section v-else class="panel list-panel">
      <el-table v-if="items.length" :data="items" style="width: 100%">
        <el-table-column :label="t('公告')" min-width="300">
          <template #default="{ row }">
            <div class="ann-title">{{ row.title }}</div>
            <div class="ann-body">{{ row.body }}</div>
          </template>
        </el-table-column>
        <el-table-column :label="t('级别')" width="100">
          <template #default="{ row }">
            <el-tag :type="levelTagType(row.level)" size="small" effect="plain">{{ levelLabel(row.level) }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('启用')" width="90">
          <template #default="{ row }">
            <el-switch
              :model-value="row.active"
              :loading="busyId === row.id"
              :aria-label="`${t('启用')} ${row.title}`"
              @change="(v: string | number | boolean) => toggleActive(row, Boolean(v))"
            />
          </template>
        </el-table-column>
        <el-table-column :label="t('更新时间')" width="170">
          <template #default="{ row }"
            ><span class="ann-time">{{ formatDateTime(row.updated_at) }}</span></template
          >
        </el-table-column>
        <el-table-column :label="t('操作')" width="150" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEdit(row)">
              <el-icon><Edit /></el-icon>{{ t("编辑") }}
            </el-button>
            <el-button link type="danger" :loading="busyId === row.id" @click="removeAnnouncement(row)">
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
          ><el-icon><Bell /></el-icon
        ></span>
        <div class="state-title">{{ t("还没有公告") }}</div>
        <p class="state-desc">{{ t("点击“发布公告”创建第一条通知，例如服务器维护时间或新游戏上线。") }}</p>
      </div>
    </section>

    <el-dialog v-model="dialogVisible" :title="editingId ? t('编辑公告') : t('发布公告')" width="min(560px, 94vw)" append-to-body>
      <el-form label-position="top" @submit.prevent>
        <el-form-item :label="t('公告标题')">
          <el-input v-model="form.title" maxlength="120" show-word-limit :placeholder="t('例如：新游戏上线 / 维护通知')" />
        </el-form-item>
        <el-form-item :label="t('级别')">
          <el-radio-group v-model="form.level">
            <el-radio-button v-for="lv in levels" :key="lv" :value="lv">{{ levelLabel(lv) }}</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item :label="t('公告内容')">
          <el-input
            v-model="form.body"
            type="textarea"
            :rows="6"
            maxlength="2000"
            show-word-limit
            :placeholder="t('支持换行，内容会完整展示在顶部横幅中。')"
          />
        </el-form-item>
        <el-form-item :label="t('启用')">
          <el-switch v-model="form.active" :aria-label="t('启用')" />
          <span class="form-hint">{{ t("停用后玩家界面不再显示，但仍保留在管理列表中。") }}</span>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="saving" @click="saveAnnouncement">
          {{ editingId ? t("保存修改") : t("发布公告") }}
        </el-button>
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
.error-panel {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 16px 20px;
  color: var(--danger-text);
}
.list-panel {
  padding: 14px 18px 18px;
}
.ann-title {
  font-size: 13.5px;
  font-weight: 600;
  color: var(--text);
  line-height: 1.5;
}
.ann-body {
  margin-top: 4px;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
  white-space: pre-line;
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
  overflow-wrap: anywhere;
}
.ann-time {
  color: var(--muted);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.empty-inline {
  padding: 36px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
.form-hint {
  margin-left: 10px;
  color: var(--faint);
  font-size: 12px;
}
</style>
