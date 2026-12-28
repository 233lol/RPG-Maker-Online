<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { ArrowDown, Download, Upload } from "@element-plus/icons-vue";
import { api } from "../api";
import { loadAdminInfo } from "../admin_cache";
import type { AdminInfo } from "../types";
import { t } from "../i18n";
import { formatBytes } from "../format";
import { useGameArchiveUpload } from "../composables/useGameArchiveUpload";
import GameScanSection from "../components/game-admin/GameScanSection.vue";
import GameListSection from "../components/game-admin/GameListSection.vue";

const info = ref<AdminInfo | null>(null);
const scanRef = ref<InstanceType<typeof GameScanSection> | null>(null);
const gameListRef = ref<InstanceType<typeof GameListSection> | null>(null);

async function loadInfo() {
  try {
    const res = await loadAdminInfo();
    info.value = { ...res, library_roots: res.library_roots || [] };
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取配置失败"));
  }
}

function downloadBackup() {
  window.location.href = "/api/v1/admin/backup";
}

const maxArchiveBytes = computed(() => (info.value?.max_archive_upload_mb || 4096) * 1024 * 1024);
const {
  archiveInput,
  archiveUpload,
  archiveBusy,
  archivePercent,
  archiveProgressStatus,
  archivePhaseLabel,
  pickGameArchive,
  cancelArchiveUpload,
  onGameArchiveSelected,
} = useGameArchiveUpload({
  maxBytes: maxArchiveBytes,
  onCreated: async () => {
    await gameListRef.value?.reload(true);
  },
});

function onGamesRegistered() {
  void gameListRef.value?.reload(true);
}

function onGameRemoved() {
  void scanRef.value?.rescanAfterRemove();
}

onMounted(() => {
  void loadInfo();
});

const restoreInput = ref<HTMLInputElement | null>(null);
const restoring = ref(false);
const catalogInput = ref<HTMLInputElement | null>(null);
const importingCatalog = ref(false);
const catalogDryRun = ref(false);
interface CatalogImportItem {
  index: number;
  key: string;
  name: string;
  matched_game_id?: number;
  matched_game_name?: string;
  matched_by?: string;
  ok: boolean;
  error?: string;
  fields?: { field: string; old: string; new: string }[];
}
interface CatalogImportResponse {
  updated: number;
  skipped: number;
  failed: number;
  dry_run?: boolean;
  errors: string[];
  items?: CatalogImportItem[];
}
const catalogPreviewVisible = ref(false);
const catalogPreviewSource = ref<any>(null);
const catalogPreviewItems = ref<CatalogImportItem[]>([]);
const catalogSelectedIndexes = ref<number[]>([]);

function exportCatalog() {
  window.location.href = "/api/v1/admin/games/catalog/export";
}

function pickCatalog(dryRun = false) {
  catalogDryRun.value = dryRun;
  catalogInput.value?.click();
}

function catalogMatchLabel(by?: string): string {
  if (by === "key") return t("按 Key");
  if (by === "directory") return t("按目录名");
  if (by === "name") return t("按游戏名");
  if (by === "fingerprint") return t("按内容指纹");
  return by || "";
}

function toggleCatalogPreviewIndex(index: number, checked: boolean) {
  if (checked) {
    if (!catalogSelectedIndexes.value.includes(index)) catalogSelectedIndexes.value.push(index);
  } else {
    catalogSelectedIndexes.value = catalogSelectedIndexes.value.filter((i) => i !== index);
  }
}

function showCatalogResultToast(res: CatalogImportResponse, preview: boolean) {
  const prefix = preview ? t("预览：") : "";
  if (res.failed > 0) {
    ElMessage.warning(
      prefix +
        t("已更新 {u} 个游戏，{f} 个失败：{error}", {
          u: res.updated,
          f: res.failed,
          error: res.errors?.[0] || "",
        })
    );
  } else {
    ElMessage.success(prefix + t("已更新 {u} 个游戏", { u: res.updated }));
  }
}

async function onCatalogSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  input.value = "";
  if (!files.length) return;
  const file = files[0];
  if (file.size > 4 * 1024 * 1024) {
    ElMessage.error(t("导入文件过大"));
    return;
  }
  let catalog: any;
  try {
    catalog = JSON.parse(await file.text());
  } catch {
    ElMessage.error(t("导入文件格式错误"));
    return;
  }
  const entries = Array.isArray(catalog?.games) ? catalog.games : [];
  if (!entries.length) {
    ElMessage.error(t("请提供 1-1000 个游戏条目"));
    return;
  }
  const dryRun = catalogDryRun.value;
  if (!dryRun) {
    try {
      await ElMessageBox.confirm(
        t(
          "将更新 {n} 个游戏的元数据（名称、简介、标签、访问权限、运行配置等），不会修改游戏文件与存档。优先按 Key 匹配，失败时按目录名、游戏名或内容指纹兜底匹配。",
          { n: entries.length }
        ),
        t("导入游戏目录"),
        { type: "warning", confirmButtonText: t("导入"), cancelButtonText: t("取消") }
      );
    } catch {
      return;
    }
  }
  importingCatalog.value = true;
  try {
    const body = dryRun ? { ...catalog, dry_run: true } : catalog;
    const res = await api<CatalogImportResponse>("/admin/games/catalog/import", { method: "POST", body });
    if (res.dry_run) {
      catalogPreviewSource.value = catalog;
      catalogPreviewItems.value = res.items || [];
      catalogSelectedIndexes.value = (res.items || []).filter((i) => i.ok).map((i) => i.index - 1);
      catalogPreviewVisible.value = true;
      showCatalogResultToast(res, true);
      return;
    }
    showCatalogResultToast(res, false);
    await gameListRef.value?.reload(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("导入游戏目录失败"));
  } finally {
    importingCatalog.value = false;
  }
}

async function importSelectedCatalog() {
  const catalog = catalogPreviewSource.value;
  const entries = Array.isArray(catalog?.games) ? catalog.games : [];
  const chosen = catalogSelectedIndexes.value.map((i) => entries[i]).filter(Boolean);
  if (!chosen.length) {
    ElMessage.warning(t("请勾选要导入的游戏"));
    return;
  }
  try {
    await ElMessageBox.confirm(
      t("将把所选 {n} 个条目的元数据写入匹配到的游戏，不会修改游戏文件与存档。", { n: chosen.length }),
      t("导入所选"),
      { type: "warning", confirmButtonText: t("导入所选"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  importingCatalog.value = true;
  try {
    const res = await api<CatalogImportResponse>("/admin/games/catalog/import", {
      method: "POST",
      body: { ...catalog, dry_run: false, games: chosen },
    });
    showCatalogResultToast(res, false);
    catalogPreviewVisible.value = false;
    await gameListRef.value?.reload(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("导入游戏目录失败"));
  } finally {
    importingCatalog.value = false;
  }
}

function pickRestoreBackup() {
  restoreInput.value?.click();
}

function onDataCommand(command: string) {
  switch (command) {
    case "backup":
      downloadBackup();
      break;
    case "restore":
      pickRestoreBackup();
      break;
    case "catalog-export":
      exportCatalog();
      break;
    case "catalog-import":
      pickCatalog(false);
      break;
    case "catalog-preview":
      pickCatalog(true);
      break;
  }
}

async function onRestoreFileSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  input.value = "";
  if (!files.length) return;
  const file = files[0];
  try {
    await ElMessageBox.confirm(
      t(
        "确定从备份文件“{name}”恢复数据库吗？当前全部账号、游戏、存档、快照与设置都会被备份内容替换；恢复完成后所有会话会被注销，需要重新登录。",
        { name: file.name }
      ),
      t("从备份恢复数据库"),
      { type: "warning", confirmButtonText: t("恢复数据库"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  restoring.value = true;
  try {
    await api("/admin/restore", { method: "POST", body: file, headers: { "Content-Type": "application/octet-stream" } });
    ElMessage.success(t("数据库已恢复，请重新登录"));
    window.setTimeout(() => {
      window.location.href = "/login";
    }, 700);
  } catch (e: any) {
    ElMessage.error(e?.message || t("恢复备份失败"));
  } finally {
    restoring.value = false;
  }
}
</script>

<template>
  <div class="page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · GAMES</p>
        <h1>{{ t("游戏管理") }}</h1>
        <p class="sub">
          {{
            t("扫描服务器上的 RPG Maker MV / MZ 游戏目录或 .rmopk / .tar / .zip / .7z 压缩包并原地只读登记；原始游戏目录不会被复制或修改。")
          }}
        </p>
      </div>
      <div class="backup-actions">
        <el-dropdown trigger="click" @command="onDataCommand">
          <el-button class="data-menu-btn" :loading="restoring || importingCatalog">
            <el-icon><Download /></el-icon>
            <span>{{ t("数据与备份") }}</span>
            <el-icon class="el-icon--right"><ArrowDown /></el-icon>
          </el-button>
          <template #dropdown>
            <el-dropdown-menu>
              <el-dropdown-item command="backup" :title="t('下载包含全部账号、游戏、存档、历史版本与快照的 SQLite 在线备份')">
                <el-icon><Download /></el-icon>
                <span>{{ t("下载数据库备份") }}</span>
              </el-dropdown-item>
              <el-dropdown-item command="restore" :disabled="restoring" :title="t('上传 SQLite 备份文件并恢复数据库')">
                <el-icon><Upload /></el-icon>
                <span>{{ t("从备份恢复") }}</span>
              </el-dropdown-item>
              <el-dropdown-item command="catalog-export" divided :title="t('导出全部游戏的元数据为 JSON 目录文件')">
                <el-icon><Download /></el-icon>
                <span>{{ t("导出游戏目录") }}</span>
              </el-dropdown-item>
              <el-dropdown-item command="catalog-import" :disabled="importingCatalog" :title="t('从 JSON 目录文件按 Key 更新游戏元数据')">
                <el-icon><Upload /></el-icon>
                <span>{{ t("导入游戏目录") }}</span>
              </el-dropdown-item>
              <el-dropdown-item
                command="catalog-preview"
                :disabled="importingCatalog"
                :title="t('校验目录文件并显示将更新的游戏数量，不写入数据')"
              >
                <el-icon><Upload /></el-icon>
                <span>{{ t("预览导入目录") }}</span>
              </el-dropdown-item>
            </el-dropdown-menu>
          </template>
        </el-dropdown>
        <el-button
          type="primary"
          :loading="archiveBusy"
          :title="t('上传 zip / 7z 等游戏压缩包，转换为 .rmopk 并登记为游戏')"
          @click="pickGameArchive"
        >
          <el-icon><Upload /></el-icon>
          <span>{{ t("上传压缩包创建游戏") }}</span>
        </el-button>
        <input
          ref="restoreInput"
          type="file"
          accept=".db,.enc,application/octet-stream"
          style="display: none"
          @change="onRestoreFileSelected"
        />
        <input ref="catalogInput" type="file" accept=".json,application/json" style="display: none" @change="onCatalogSelected" />
        <input
          ref="archiveInput"
          type="file"
          accept=".zip,.7z,.tar,.tar.gz,.tgz,.tar.zst,.tzst,.tar.bz2,.tbz2"
          style="display: none"
          @change="onGameArchiveSelected"
        />
      </div>
    </div>

    <GameScanSection ref="scanRef" :info="info" @registered="onGamesRegistered" />

    <section v-if="archiveUpload" class="panel archive-upload-panel">
      <div class="archive-upload-head">
        <div>
          <strong>{{ archiveUpload.filename }}</strong>
          <span class="archive-phase">{{ archivePhaseLabel(archiveUpload.phase) }}</span>
        </div>
        <el-button v-if="archiveUpload.phase === 'uploading'" link type="danger" @click="cancelArchiveUpload">{{
          t("取消上传")
        }}</el-button>
        <el-button v-else-if="!archiveBusy" link type="primary" @click="archiveUpload = null">{{ t("关闭") }}</el-button>
      </div>
      <el-progress
        :aria-label="t('上传进度')"
        :percentage="archivePercent"
        :status="archiveProgressStatus"
        :indeterminate="archiveUpload.phase === 'converting' || archiveUpload.phase === 'hashing'"
        :show-text="archiveUpload.phase !== 'converting' && archiveUpload.phase !== 'hashing'"
      />
      <p v-if="archiveUpload.phase === 'converting'" class="hint">
        {{
          t("正在转换：已处理 {n} 个文件（{size}）", {
            n: archiveUpload.job?.processed_files || 0,
            size: formatBytes(archiveUpload.job?.processed_bytes || 0),
          })
        }}
      </p>
      <p v-else-if="archiveUpload.phase === 'uploading'" class="hint">{{ t("正在上传压缩包…") }}</p>
      <p v-else-if="archiveUpload.phase === 'hashing'" class="hint">{{ t("正在计算文件校验和…") }}</p>
      <p v-else-if="archiveUpload.phase === 'failed'" class="upload-error">
        {{ archiveUpload.error || archiveUpload.job?.error || t("上传压缩包失败") }}
      </p>
    </section>

    <GameListSection ref="gameListRef" @removed="onGameRemoved" />

    <el-dialog v-model="catalogPreviewVisible" :title="t('导入预览')" width="min(780px, 96vw)" append-to-body>
      <p class="catalog-preview-tip">{{ t("勾选要导入的游戏条目，失败或未匹配的条目不可选择。") }}</p>
      <el-table :data="catalogPreviewItems" size="small" max-height="420" style="width: 100%">
        <el-table-column width="42">
          <template #default="{ row }">
            <el-checkbox
              :model-value="catalogSelectedIndexes.includes(row.index - 1)"
              :disabled="!row.ok"
              @change="(v: string | number | boolean) => toggleCatalogPreviewIndex(row.index - 1, Boolean(v))"
            />
          </template>
        </el-table-column>
        <el-table-column :label="t('游戏')" min-width="160">
          <template #default="{ row }">
            <div>{{ row.name || row.key }}</div>
            <div class="mono catalog-key">{{ row.key }}</div>
          </template>
        </el-table-column>
        <el-table-column :label="t('匹配方式')" width="130">
          <template #default="{ row }">
            <span v-if="row.ok">{{ catalogMatchLabel(row.matched_by) }}</span>
            <span v-else class="catalog-error">{{ row.error || t("未匹配") }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('差异')" min-width="260">
          <template #default="{ row }">
            <div v-for="f in row.fields || []" :key="f.field" class="catalog-diff">
              <span class="mono">{{ f.field }}</span>: {{ f.old || "∅" }} → {{ f.new || "∅" }}
            </div>
            <span v-if="row.ok && !(row.fields || []).length" class="muted">{{ t("无变化") }}</span>
          </template>
        </el-table-column>
      </el-table>
      <template #footer>
        <el-button @click="catalogPreviewVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="importingCatalog" :disabled="!catalogSelectedIndexes.length" @click="importSelectedCatalog">
          {{ t("导入所选") }} ({{ catalogSelectedIndexes.length }})
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.catalog-preview-tip {
  margin: 0 0 10px;
  color: var(--muted);
  font-size: 12.5px;
}
.catalog-key {
  color: var(--faint);
  font-size: 11.5px;
}
.catalog-error {
  color: var(--danger-text, #d9534f);
  font-size: 12px;
}
.catalog-diff {
  font-size: 12px;
  line-height: 1.6;
  word-break: break-word;
}
.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
section {
  margin-bottom: 18px;
}
.archive-upload-panel {
  padding: 18px 24px 20px;
}
.archive-upload-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 10px;
}
.archive-upload-head > div {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  min-width: 0;
}
.archive-upload-head strong {
  overflow-wrap: anywhere;
}
.archive-phase {
  color: var(--muted);
  font-size: 12px;
}
.upload-error {
  margin: 10px 0 0;
  color: var(--danger-text);
  font-size: 13px;
  overflow-wrap: anywhere;
}
.hint {
  margin: 12px 0 0;
  color: var(--faint);
  font-size: 12px;
  line-height: 1.7;
}
.backup-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
@media (max-width: 620px) {
  .archive-upload-panel {
    padding: 18px 16px;
  }
}
</style>
