<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Download, Upload } from "@element-plus/icons-vue";
import { api } from "../api";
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
    const res = await api<AdminInfo>("/admin/info");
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

function exportCatalog() {
  window.location.href = "/api/v1/admin/games/catalog/export";
}

function pickCatalog(dryRun = false) {
  catalogDryRun.value = dryRun;
  catalogInput.value?.click();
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
        t("将按游戏 Key 更新 {n} 个游戏的元数据（名称、简介、标签、访问权限、运行配置等），不会修改游戏文件与存档。", {
          n: entries.length,
        }),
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
    const res = await api<{
      updated: number;
      skipped: number;
      failed: number;
      dry_run?: boolean;
      errors: string[];
      changes?: { key: string; name: string; fields: { field: string; old: string; new: string }[] }[];
    }>("/admin/games/catalog/import", { method: "POST", body });
    if (res.dry_run && res.changes?.length) {
      const lines = res.changes.slice(0, 10).map((c) => {
        const diffs = c.fields.map((f) => `${f.field}: ${f.old || "∅"} → ${f.new || "∅"}`).join("; ");
        return `${c.name || c.key} — ${diffs}`;
      });
      if (res.changes.length > 10) lines.push(`… +${res.changes.length - 10}`);
      try {
        await ElMessageBox.alert(lines.join("\n"), t("导入预览"), { confirmButtonText: t("关闭") });
      } catch {
        /* ignore */
      }
    }
    const prefix = res.dry_run ? t("预览：") : "";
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
    if (!res.dry_run) await gameListRef.value?.reload(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("导入游戏目录失败"));
  } finally {
    importingCatalog.value = false;
  }
}

function pickRestoreBackup() {
  restoreInput.value?.click();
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
        <el-button class="backup-btn" :title="t('下载包含全部账号、游戏、存档、历史版本与快照的 SQLite 在线备份')" @click="downloadBackup">
          <el-icon><Download /></el-icon>
          <span>{{ t("下载数据库备份") }}</span>
        </el-button>
        <el-button :loading="restoring" :title="t('上传 SQLite 备份文件并恢复数据库')" @click="pickRestoreBackup">
          <el-icon><Upload /></el-icon>
          <span>{{ t("从备份恢复") }}</span>
        </el-button>
        <input
          ref="restoreInput"
          type="file"
          accept=".db,.enc,application/octet-stream"
          style="display: none"
          @change="onRestoreFileSelected"
        />
        <el-button :title="t('导出全部游戏的元数据为 JSON 目录文件')" @click="exportCatalog">
          <el-icon><Download /></el-icon>
          <span>{{ t("导出游戏目录") }}</span>
        </el-button>
        <el-button
          :loading="importingCatalog"
          :title="t('从 JSON 目录文件按 Key 更新游戏元数据')"
          @click="pickCatalog(false)"
        >
          <el-icon><Upload /></el-icon>
          <span>{{ t("导入游戏目录") }}</span>
        </el-button>
        <el-button
          :loading="importingCatalog"
          :title="t('校验目录文件并显示将更新的游戏数量，不写入数据')"
          @click="pickCatalog(true)"
        >
          <el-icon><Upload /></el-icon>
          <span>{{ t("预览导入目录") }}</span>
        </el-button>
        <input
          ref="catalogInput"
          type="file"
          accept=".json,application/json"
          style="display: none"
          @change="onCatalogSelected"
        />
        <el-button :loading="archiveBusy" :title="t('上传 zip / 7z 等游戏压缩包，转换为 .rmopk 并登记为游戏')" @click="pickGameArchive">
          <el-icon><Upload /></el-icon>
          <span>{{ t("上传压缩包创建游戏") }}</span>
        </el-button>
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
  </div>
</template>

<style scoped>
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
