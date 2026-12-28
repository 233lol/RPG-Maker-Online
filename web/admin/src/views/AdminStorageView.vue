<script setup lang="ts">
import { computed, onMounted, reactive, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Delete, Edit, Plus, Refresh, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { StorageBackendCheck, StorageBackendView } from "../types";
import { t } from "../i18n";
import PrimaryStoragePanel from "../components/PrimaryStoragePanel.vue";
import PrimaryCachePanel from "../components/PrimaryCachePanel.vue";
import StorageBackendDialog from "../components/StorageBackendDialog.vue";
import StorageUsagePanel from "../components/StorageUsagePanel.vue";

const items = ref<StorageBackendView[]>([]);
const loading = ref(true);
const error = ref("");
const busyId = ref<number | null>(null);
const defaultBackendId = ref(0);
const secretsKeySource = ref("");
const secretsKeyFingerprint = ref("");
const defaultSaving = ref(false);
const dlsiteImageMode = ref<"remote" | "primary">("remote");
const dlsiteSaving = ref(false);
const checkResults = reactive<Record<number, { checking: boolean; ok?: boolean; error?: string }>>({});

const dialogVisible = ref(false);
const editingBackend = ref<StorageBackendView | null>(null);
const primaryBackend = computed(() => items.value.find((b) => b.id === defaultBackendId.value) || null);

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    const res = await api<{
      backends: StorageBackendView[];
      default_backend_id?: number;
      primary_backend_id?: number;
      storage_secrets_key_source?: string;
      storage_secrets_key_fingerprint?: string;
      dlsite_image_mode?: string;
    }>("/admin/storage-backends");
    items.value = res.backends || [];
    defaultBackendId.value = res.primary_backend_id ?? res.default_backend_id ?? 0;
    dlsiteImageMode.value = res.dlsite_image_mode === "primary" ? "primary" : "remote";
    secretsKeySource.value = res.storage_secrets_key_source || "";
    secretsKeyFingerprint.value = res.storage_secrets_key_fingerprint || "";
    for (const key of Object.keys(checkResults)) {
      if (!items.value.some((b) => b.id === Number(key))) delete checkResults[Number(key)];
    }
  } catch (e: any) {
    error.value = e?.message || t("读取存储后端失败");
  } finally {
    loading.value = false;
  }
}

onMounted(() => void load());

function secretsKeySourceLabel(source: string): string {
  if (source === "config") return t("启动参数 / 环境变量");
  if (source === "key-file") return t("指定的密钥文件");
  if (source === "data-file") return t("数据目录密钥文件");
  return t("临时测试密钥");
}

function kindLabel(kind: string): string {
  if (kind === "smb") return t("SMB 共享");
  if (kind === "local") return t("本地目录");
  if (kind === "remote") return t("远程存储节点");
  return t("对象存储");
}

function summary(row: StorageBackendView): string {
  if (row.kind === "local") {
    return row.root_path || "";
  }
  if (row.kind === "remote") {
    const mode = row.connect_mode || "auto";
    const pack = row.pack_mode || "auto";
    const root = row.root || "—";
    const online = row.reverse_online ? ` · ${t("反向在线")}` : "";
    return `${row.node_id || ""}@${row.endpoint || "reverse"} · ${t("根目录")} ${root} · ${mode}/${pack}${online}`;
  }
  if (row.kind === "smb") {
    const base = row.base_path ? `/${row.base_path}` : "";
    return `\\\\${row.host || ""}:${row.port || 445}\\${row.share || ""}${base}`;
  }
  const prefix = row.prefix ? `/${row.prefix}` : "";
  return `${row.endpoint || ""} · ${row.bucket || ""}${prefix}`;
}

async function saveDlsiteSettings() {
  if (dlsiteImageMode.value === "primary" && defaultBackendId.value <= 0) {
    ElMessage.warning(t("请先设置主存储后端"));
    return;
  }
  dlsiteSaving.value = true;
  try {
    const res = await api<{ image_mode?: string }>("/admin/dlsite-settings", {
      method: "PUT",
      body: { image_mode: dlsiteImageMode.value },
    });
    dlsiteImageMode.value = res.image_mode === "primary" ? "primary" : "remote";
    ElMessage.success(t("图片设置已保存"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存图片设置失败"));
    await load(true);
  } finally {
    dlsiteSaving.value = false;
  }
}

async function setDefaultBackend(id: number) {
  defaultSaving.value = true;
  try {
    await api("/admin/storage-backends/primary", { method: "PUT", body: { backend_id: id } });
    defaultBackendId.value = id;
    items.value = items.value.map((b) => ({ ...b, is_default: id > 0 && b.id === id, is_primary: id > 0 && b.id === id }));
    ElMessage.success(id > 0 ? t("已设为主存储后端") : t("已清除主存储后端"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存主存储后端失败"));
    await load(true);
  } finally {
    defaultSaving.value = false;
  }
}

function openCreate() {
  editingBackend.value = null;
  dialogVisible.value = true;
}

function openEdit(row: StorageBackendView) {
  delete checkResults[row.id];
  editingBackend.value = row;
  dialogVisible.value = true;
}

function onBackendSaved() {
  if (editingBackend.value) delete checkResults[editingBackend.value.id];
  editingBackend.value = null;
  void load(true);
}

async function removeBackend(row: StorageBackendView) {
  try {
    await ElMessageBox.confirm(t("确定删除存储后端“{name}”吗？", { name: row.name }), t("删除存储后端"), {
      type: "warning",
      confirmButtonText: t("删除存储后端"),
      cancelButtonText: t("取消"),
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  busyId.value = row.id;
  try {
    await api(`/admin/storage-backends/${row.id}`, { method: "DELETE" });
    delete checkResults[row.id];
    ElMessage.success(t("存储后端已删除"));
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除存储后端失败"));
  } finally {
    busyId.value = null;
  }
}

async function checkBackend(row: StorageBackendView) {
  checkResults[row.id] = { checking: true };
  try {
    const res = await api<StorageBackendCheck>(`/admin/storage-backends/${row.id}/check`, { method: "POST" });
    checkResults[row.id] = { checking: false, ok: res.ok, error: res.error };
    if (res.ok) ElMessage.success(t("连接测试成功"));
    else ElMessage.warning(res.error || t("连接测试失败"));
  } catch (e: any) {
    checkResults[row.id] = { checking: false, ok: false, error: e?.message };
    ElMessage.error(e?.message || t("连接测试失败"));
  }
}
</script>

<template>
  <div class="page storage-page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · STORAGE</p>
        <h1>{{ t("存储后端") }}</h1>
        <p class="sub">
          {{
            t(
              "在线添加多个对象存储（S3 兼容）或 SMB/CIFS 共享，登记和上传游戏时可以选择任意已启用的存储后端；凭据只保存在服务器端，不会返回到浏览器。"
            )
          }}
        </p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()">
          <el-icon><Refresh /></el-icon>
        </el-button>
        <el-button type="primary" @click="openCreate">
          <el-icon><Plus /></el-icon>
          <span>{{ t("添加存储后端") }}</span>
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
      <div class="state-title">{{ t("读取存储后端失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <section v-else class="panel list-panel">
      <div class="default-row">
        <div>
          <strong>{{ t("主存储后端") }}</strong>
          <p>
            {{
              t(
                "系统自有的主存储位置：转换压缩包时优先写入该后端，也可在下方管理其上的游戏文件（重命名/移动/删除），删除游戏时可选择一并清理文件。未设置时保留原存储位置（本地目录仍用内置 pack 目录，S3 / SMB 仍上传到当前后端）。"
              )
            }}
          </p>
        </div>
        <el-select :model-value="defaultBackendId" :loading="defaultSaving" style="min-width: 240px" @change="setDefaultBackend">
          <el-option :label="t('未设置')" :value="0" />
          <el-option
            v-for="b in items"
            :key="b.id"
            :label="`${b.name} · ${kindLabel(b.kind)}`"
            :value="b.id"
            :disabled="!b.enabled || b.kind === 'remote'"
          />
        </el-select>
      </div>
      <p v-if="secretsKeyFingerprint" class="key-line">
        {{
          t("存储凭据密钥：{source} · 指纹 {fp}。备份数据库时请一并备份密钥，恢复时需使用相同密钥。", {
            source: secretsKeySourceLabel(secretsKeySource),
            fp: secretsKeyFingerprint,
          })
        }}
      </p>
      <el-table v-if="items.length" :data="items" style="width: 100%">
        <el-table-column :label="t('名称')" min-width="150">
          <template #default="{ row }">
            <strong>{{ row.name }}</strong>
            <el-tag v-if="row.is_default || row.is_primary" size="small" type="success" effect="plain" style="margin-left: 6px">{{
              t("主存储")
            }}</el-tag>
            <div
              v-if="checkResults[row.id] && checkResults[row.id].ok !== undefined"
              class="check-line"
              :class="{ ok: checkResults[row.id].ok }"
            >
              {{ checkResults[row.id].ok ? t("连接正常") : checkResults[row.id].error || t("连接测试失败") }}
            </div>
          </template>
        </el-table-column>
        <el-table-column :label="t('类型')" width="150">
          <template #default="{ row }">
            <div class="type-tags">
              <el-tag
                :type="row.kind === 'smb' || row.kind === 'remote' ? 'warning' : row.kind === 'local' ? 'success' : 'primary'"
                size="small"
                effect="plain"
                >{{ kindLabel(row.kind) }}</el-tag
              >
              <el-tag v-if="row.kind === 'remote'" size="small" :type="row.reverse_online ? 'success' : 'info'" effect="plain">{{
                row.reverse_online ? t("反向在线") : t("未反向连接")
              }}</el-tag>
            </div>
          </template>
        </el-table-column>
        <el-table-column :label="t('配置')" min-width="280">
          <template #default="{ row }">
            <span class="mono summary-text">{{ summary(row) }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('状态')" width="90">
          <template #default="{ row }">
            <el-tag :type="row.enabled ? 'success' : 'info'" size="small" effect="plain">
              {{ row.enabled ? t("已启用") : t("已停用") }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('游戏数')" width="86">
          <template #default="{ row }">{{ row.game_count }}</template>
        </el-table-column>
        <el-table-column :label="t('操作')" width="260" fixed="right">
          <template #default="{ row }">
            <el-button
              link
              type="primary"
              :loading="!!checkResults[row.id]?.checking"
              :disabled="!row.enabled"
              @click="checkBackend(row)"
              >{{ t("测试连接") }}</el-button
            >
            <el-button link type="primary" @click="openEdit(row)">
              <el-icon><Edit /></el-icon>{{ t("编辑") }}
            </el-button>
            <el-button link type="danger" :loading="busyId === row.id" @click="removeBackend(row)">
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
          ><el-icon><Warning /></el-icon
        ></span>
        <div class="state-title">{{ t("还没有添加存储后端") }}</div>
        <p class="state-desc">
          {{ t("点击“添加存储后端”配置一个或多个 S3 兼容对象存储或 SMB 共享；也可以在启动参数中继续使用原有的环境变量对象存储配置。") }}
        </p>
      </div>
    </section>

    <PrimaryStoragePanel v-if="defaultBackendId > 0" :key="defaultBackendId" :backend-id="defaultBackendId" @changed="load(true)" />

    <PrimaryCachePanel
      v-if="primaryBackend && (primaryBackend.kind === 's3' || primaryBackend.kind === 'smb')"
      :key="`cache-${defaultBackendId}`"
      :backend-id="defaultBackendId"
      @changed="load(true)"
    />

    <StorageUsagePanel />

    <section class="panel dlsite-image-panel">
      <h2>{{ t("DLsite 页面图片") }}</h2>
      <p class="dlsite-image-desc">
        {{ t("选择游戏详情中 DLsite 页面图片的加载方式：直接使用 DLsite 图片链接，或下载并保存到主存储后端。") }}
      </p>
      <div class="dlsite-image-row">
        <el-radio-group v-model="dlsiteImageMode">
          <el-radio value="remote">{{ t("使用 DLsite 原始链接") }}</el-radio>
          <el-radio value="primary" :disabled="defaultBackendId <= 0">{{ t("保存到主存储后端") }}</el-radio>
        </el-radio-group>
        <el-button type="primary" :loading="dlsiteSaving" @click="saveDlsiteSettings">{{ t("保存图片设置") }}</el-button>
      </div>
      <p class="dlsite-image-hint">
        {{
          dlsiteImageMode === "primary"
            ? t("图片会在保存 DLsite 页面后下载到主存储后端，并通过本站接口读取，不再依赖 DLsite 图片地址。")
            : t("图片直接使用 DLsite 原始地址加载，不占用主存储空间。")
        }}
      </p>
    </section>

    <StorageBackendDialog v-model="dialogVisible" :backend="editingBackend" @saved="onBackendSaved" />
  </div>
</template>

<style scoped>
.list-panel {
  padding: 8px 8px 4px;
}
.summary-text {
  font-size: 12px;
  overflow-wrap: anywhere;
}
.type-tags {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
}
.default-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  padding: 4px 8px 14px;
}
.default-row strong {
  font-size: 13.5px;
}
.default-row p {
  margin: 4px 0 0;
  color: var(--muted);
  font-size: 12px;
  line-height: 1.55;
  max-width: 620px;
}
.dlsite-image-panel {
  padding: 18px 22px 20px;
  margin-top: 18px;
}
.dlsite-image-panel h2 {
  margin: 0;
  font-size: 17px;
}
.dlsite-image-desc,
.dlsite-image-hint {
  margin: 8px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.65;
}
.dlsite-image-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  margin-top: 14px;
}
.key-line {
  margin: -4px 8px 12px;
  color: var(--faint);
  font-size: 11.5px;
  line-height: 1.6;
  overflow-wrap: anywhere;
}
.check-line {
  margin-top: 4px;
  color: var(--danger);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.check-line.ok {
  color: var(--success);
}
@media (max-width: 720px) {
  .list-panel {
    overflow-x: auto;
  }
  .list-panel :deep(.el-table) {
    min-width: 760px;
  }
}
</style>
