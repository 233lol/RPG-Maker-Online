<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { ArrowLeft, Calendar, Clock, Download, Files, Refresh, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type { SaveMeta, Snapshot } from "../types";
import { t } from "../i18n";
import { formatBytes, formatDateTime, formatDuration } from "../format";
import UserSaveHistoryDialog from "../components/admin-users/UserSaveHistoryDialog.vue";

interface AdminUserInfo {
  id: number;
  username: string;
  role: string;
  disabled: boolean;
  quota_bytes: number;
  created_at: number;
}

interface AdminUserGame {
  id: number;
  name: string;
  engine: string;
  enabled: boolean;
  has_icon: boolean;
  save_count: number;
  save_bytes: number;
  playtime_seconds: number;
  last_played_at: number | null;
}

interface SaveListView {
  user: AdminUserInfo;
  game: { id: number; key: string; name: string; engine: string };
  saves: SaveMeta[];
  snapshots: Snapshot[];
  snapshot_limit: number;
  auto_snapshot_max_bytes?: number;
  history_file_max_bytes?: number;
  history_keep: number;
  max_save_bytes: number;
  save_count: number;
  save_bytes: number;
  playtime_seconds: number;
  last_played_at: number | null;
  saves_paged?: boolean;
  saves_total?: number;
  saves_page?: number;
  saves_page_size?: number;
  snapshots_paged?: boolean;
  snapshots_total?: number;
  snapshots_page?: number;
  snapshots_page_size?: number;
}

const route = useRoute();
const router = useRouter();
const uid = Number(route.params.id);

const loading = ref(true);
const error = ref("");
const user = ref<AdminUserInfo | null>(null);
const games = ref<AdminUserGame[]>([]);
const gameId = ref<number | null>(null);
const detail = ref<SaveListView | null>(null);
const detailLoading = ref(false);
const detailError = ref("");
const deletingId = ref<number | null>(null);
const restoringSnapId = ref<number | null>(null);
const deletingSnapId = ref<number | null>(null);
let gamesSeq = 0;
let detailSeq = 0;

const saves = computed(() => detail.value?.saves || []);
const allSnapshots = computed(() => detail.value?.snapshots || []);
const savePage = ref(1);
const savePageSize = ref(50);
const saveTotal = ref(0);
const snapPage = ref(1);
const snapPageSize = ref(50);
const snapTotal = ref(0);
const pagedSaves = computed(() => saves.value);
const pagedSnapshots = computed(() => allSnapshots.value);

const historyVisible = ref(false);
const historyTarget = ref<SaveMeta | null>(null);
const historyRequest = ref(0);

const selectedSaveIds = ref<number[]>([]);
const selectedSnapIds = ref<number[]>([]);
const selectedLockedSnaps = ref(0);
const batchSaving = ref(false);
const saveTable = ref<{ clearSelection: () => void } | null>(null);
const snapTable = ref<{ clearSelection: () => void } | null>(null);

function resetHistory() {
  historyVisible.value = false;
  historyTarget.value = null;
}

function resetGameState() {
  detailSeq++;
  detail.value = null;
  detailLoading.value = false;
  detailError.value = "";
  selectedSaveIds.value = [];
  selectedSnapIds.value = [];
  selectedLockedSnaps.value = 0;
  savePage.value = 1;
  snapPage.value = 1;
  saveTotal.value = 0;
  snapTotal.value = 0;
  saveTable.value?.clearSelection();
  snapTable.value?.clearSelection();
  resetHistory();
}

async function loadGames(first = false) {
  const seq = ++gamesSeq;
  loading.value = true;
  error.value = "";
  try {
    const res = await api<{ user: AdminUserInfo; games: AdminUserGame[] }>(`/admin/users/${uid}/games`);
    if (seq !== gamesSeq) return;
    user.value = res.user;
    games.value = res.games;
    if (first || gameId.value === null || !res.games.some((g) => g.id === gameId.value)) {
      const withSaves = res.games.find((g) => g.save_count > 0);
      const nextId = (withSaves || res.games[0])?.id ?? null;
      if (first || nextId !== gameId.value) {
        gameId.value = nextId;
        resetGameState();
      }
    }
    if (gameId.value !== null) await loadDetail();
  } catch (e: any) {
    if (seq !== gamesSeq) return;
    error.value = e?.message || t("读取用户存档失败");
  } finally {
    if (seq === gamesSeq) loading.value = false;
  }
}

async function loadDetail() {
  const id = gameId.value;
  if (id === null) return;
  const seq = ++detailSeq;
  detailLoading.value = true;
  detailError.value = "";
  try {
    const params = new URLSearchParams({
      saves_page: String(savePage.value),
      saves_page_size: String(savePageSize.value),
      snapshots_page: String(snapPage.value),
      snapshots_page_size: String(snapPageSize.value),
    });
    const res = await api<SaveListView>(`/admin/users/${uid}/games/${id}/saves?${params.toString()}`);
    if (seq !== detailSeq || gameId.value !== id) return;
    detail.value = res;
    saveTotal.value = typeof res.saves_total === "number" ? res.saves_total : res.saves.length;
    snapTotal.value = typeof res.snapshots_total === "number" ? res.snapshots_total : res.snapshots.length;
    if (typeof res.saves_page === "number" && res.saves_page > 0) savePage.value = res.saves_page;
    if (typeof res.saves_page_size === "number" && res.saves_page_size > 0) savePageSize.value = res.saves_page_size;
    if (typeof res.snapshots_page === "number" && res.snapshots_page > 0) snapPage.value = res.snapshots_page;
    if (typeof res.snapshots_page_size === "number" && res.snapshots_page_size > 0) snapPageSize.value = res.snapshots_page_size;
  } catch (e: any) {
    if (seq !== detailSeq || gameId.value !== id) return;
    detailError.value = e?.message || t("读取存档列表失败");
    ElMessage.error(detailError.value);
  } finally {
    if (seq === detailSeq) detailLoading.value = false;
  }
}

function onSavePageChange(next: number) {
  if (next === savePage.value) return;
  savePage.value = next;
  selectedSaveIds.value = [];
  saveTable.value?.clearSelection();
  void loadDetail();
}

function onSavePageSizeChange(size: number) {
  if (size === savePageSize.value) return;
  savePageSize.value = size;
  savePage.value = 1;
  void loadDetail();
}

function onSnapPageChange(next: number) {
  if (next === snapPage.value) return;
  snapPage.value = next;
  selectedSnapIds.value = [];
  selectedLockedSnaps.value = 0;
  snapTable.value?.clearSelection();
  void loadDetail();
}

function onSnapPageSizeChange(size: number) {
  if (size === snapPageSize.value) return;
  snapPageSize.value = size;
  snapPage.value = 1;
  void loadDetail();
}

function onGameChange() {
  resetGameState();
  void loadDetail();
}

function basePath(): string {
  return `/admin/users/${uid}/games/${gameId.value}`;
}

function saveSummary(s: SaveMeta): string {
  const parts: string[] = [];
  if (s.playtime) parts.push(s.playtime);
  if (s.location) parts.push(s.location);
  if (s.characters?.length) parts.push(s.characters.join("、"));
  return parts.join(" · ");
}

function kindLabel(s: SaveMeta): string {
  if (s.kind === "slot") return s.slot ? t("存档槽 {n}", { n: s.slot }) : t("存档槽");
  if (s.kind === "autosave") return t("自动存档");
  if (s.kind === "config") return t("配置");
  if (s.kind === "global") return t("读档索引");
  return t("存档 / 插件");
}

function downloadSave(s: SaveMeta) {
  window.location.href = `/api/v1${basePath()}/saves/${s.id}/download`;
}

async function deleteSave(s: SaveMeta) {
  try {
    await ElMessageBox.confirm(
      t("确定删除用户“{user}”的存档 “{name}” 吗？历史版本仍会保留，删除操作会记入审计日志。", {
        user: user.value?.username || "",
        name: s.name,
      }),
      t("删除用户存档"),
      { type: "warning", confirmButtonText: t("删除"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  deletingId.value = s.id;
  try {
    await api(`${basePath()}/saves/${s.id}`, { method: "DELETE" });
    ElMessage.success(t("已删除该用户的存档"));
    await loadDetail();
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除失败"));
  } finally {
    deletingId.value = null;
  }
}

// ---------- history ----------
function openHistory(s: SaveMeta) {
  historyTarget.value = s;
  historyRequest.value++;
  historyVisible.value = true;
}

// ---------- snapshots ----------
function downloadSnapshot(snap: Snapshot) {
  window.location.href = `/api/v1${basePath()}/snapshots/${snap.id}/download`;
}

async function restoreSnapshot(snap: Snapshot) {
  try {
    await ElMessageBox.confirm(
      t("确定将该用户的快照“{name}”回滚到当前存档吗？快照之后新增的存档会被移除（历史版本仍保留）。", { name: snap.name }),
      t("回滚快照"),
      { type: "warning", confirmButtonText: t("回滚"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  restoringSnapId.value = snap.id;
  try {
    await api(`${basePath()}/snapshots/${snap.id}/restore`, { method: "POST" });
    ElMessage.success(t("已回滚快照"));
    await loadDetail();
  } catch (e: any) {
    ElMessage.error(e?.message || t("回滚失败"));
  } finally {
    restoringSnapId.value = null;
  }
}

async function deleteSnapshot(snap: Snapshot) {
  const msg = snap.locked
    ? t("快照“{name}”已锁定，确定强制删除吗？已回滚到该快照的存档内容不会受影响，但该快照将无法再次恢复。", { name: snap.name })
    : t("确定删除快照“{name}”吗？已回滚到该快照的存档内容不会受影响，但该快照将无法再次恢复。", { name: snap.name });
  try {
    await ElMessageBox.confirm(msg, snap.locked ? t("删除已锁定快照") : t("删除快照"), {
      type: "warning",
      confirmButtonText: snap.locked ? t("强制删除") : t("删除"),
      cancelButtonText: t("取消"),
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  deletingSnapId.value = snap.id;
  try {
    await api(`${basePath()}/snapshots/${snap.id}${snap.locked ? "?force=1" : ""}`, { method: "DELETE" });
    ElMessage.success(t("快照已删除"));
    await loadDetail();
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除失败"));
  } finally {
    deletingSnapId.value = null;
  }
}

function onSavesSelection(rows: SaveMeta[]) {
  selectedSaveIds.value = rows.filter((r) => !r.deleted).map((r) => r.id);
}
function onSnapsSelection(rows: Snapshot[]) {
  selectedSnapIds.value = rows.map((r) => r.id);
  selectedLockedSnaps.value = rows.filter((r) => r.locked).length;
}

function exportSelectedSaves() {
  if (!selectedSaveIds.value.length) return;
  window.location.href = `/api/v1${basePath()}/saves/export?ids=${selectedSaveIds.value.join(",")}`;
}

async function batchDeleteSaves() {
  if (!selectedSaveIds.value.length) return;
  try {
    await ElMessageBox.confirm(
      t("确定批量删除选中的 {n} 个存档吗？历史版本仍会保留。", { n: selectedSaveIds.value.length }),
      t("批量删除存档"),
      {
        type: "warning",
        confirmButtonText: t("删除"),
        cancelButtonText: t("取消"),
        confirmButtonClass: "el-button--danger",
      }
    );
  } catch {
    return;
  }
  batchSaving.value = true;
  try {
    const res = await api<{ deleted: string[] }>(`${basePath()}/saves/batch-delete`, {
      method: "POST",
      body: { ids: selectedSaveIds.value },
    });
    ElMessage.success(t("已删除 {n} 个存档", { n: res.deleted.length }));
    selectedSaveIds.value = [];
    saveTable.value?.clearSelection();
    await loadDetail();
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量删除失败"));
  } finally {
    batchSaving.value = false;
  }
}

async function batchDeleteSnapshots() {
  if (!selectedSnapIds.value.length) return;
  const locked = selectedLockedSnaps.value;
  try {
    await ElMessageBox.confirm(
      locked
        ? t("选中的快照中有 {n} 个已锁定，将被跳过。继续删除其余快照吗？", { n: locked })
        : t("确定批量删除选中的 {n} 个快照吗？", { n: selectedSnapIds.value.length }),
      t("批量删除快照"),
      { type: "warning", confirmButtonText: t("删除"), cancelButtonText: t("取消"), confirmButtonClass: "el-button--danger" }
    );
  } catch {
    return;
  }
  batchSaving.value = true;
  try {
    const res = await api<{ deleted: number[]; locked: number[] }>(`${basePath()}/snapshots/batch-delete`, {
      method: "POST",
      body: { ids: selectedSnapIds.value, force: false },
    });
    ElMessage.success(
      res.locked.length
        ? t("已删除 {deleted} 个快照，跳过 {locked} 个已锁定快照", { deleted: res.deleted.length, locked: res.locked.length })
        : t("已删除 {n} 个快照", { n: res.deleted.length })
    );
    selectedSnapIds.value = [];
    snapTable.value?.clearSelection();
    await loadDetail();
  } catch (e: any) {
    ElMessage.error(e?.message || t("批量删除失败"));
  } finally {
    batchSaving.value = false;
  }
}

onMounted(() => void loadGames(true));
</script>

<template>
  <div class="page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · USER SAVES</p>
        <h1>{{ t("用户存档 · {name}", { name: user?.username || `#${uid}` }) }}</h1>
        <p class="sub">{{ t("管理员可查看并管理该用户的云端存档、历史版本与快照；所有管理操作都会记入审计日志。") }}</p>
      </div>
      <div class="head-actions">
        <el-button @click="router.push('/admin/users')"
          ><el-icon><ArrowLeft /></el-icon><span>{{ t("返回用户管理") }}</span></el-button
        >
        <el-button :loading="detailLoading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="loadGames(false)"
          ><el-icon><Refresh /></el-icon
        ></el-button>
      </div>
    </div>

    <div v-if="error && !user" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取用户存档失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="loadGames(true)">{{ t("重试") }}</el-button>
      </div>
    </div>

    <template v-else>
      <div v-if="error" class="panel state-box state-error compact" role="alert">
        <span class="state-desc">{{ error }}</span>
        <div class="state-actions">
          <el-button type="primary" @click="loadGames(true)">{{ t("重试") }}</el-button>
        </div>
      </div>
      <section class="panel toolbar-panel">
        <div class="toolbar-row">
          <label>{{ t("选择游戏") }}</label>
          <el-select v-model="gameId" class="game-select" :disabled="!games.length" @change="onGameChange">
            <el-option
              v-for="g in games"
              :key="g.id"
              :value="g.id"
              :label="`${g.name}（${g.engine.toUpperCase()} · ${t('{n} 个存档', { n: g.save_count })}）`"
            />
          </el-select>
          <span v-if="user" class="quota-text">
            {{ t("配额：") }}{{ formatBytes(detail?.save_bytes || 0) }} /
            {{ user.quota_bytes > 0 ? formatBytes(user.quota_bytes) : t("不限") }}
          </span>
        </div>
      </section>

      <template v-if="detail">
        <section class="stat-grid">
          <div class="panel stat-card">
            <span class="stat-icon"
              ><el-icon><Files /></el-icon
            ></span>
            <div class="stat-body">
              <div class="stat-value">{{ saves.filter((s) => !s.deleted).length }}</div>
              <div class="stat-label">{{ t("有效云端存档") }}</div>
            </div>
          </div>
          <div class="panel stat-card">
            <span class="stat-icon green"
              ><el-icon><Download /></el-icon
            ></span>
            <div class="stat-body">
              <div class="stat-value">{{ formatBytes(detail.save_bytes) }}</div>
              <div class="stat-label">{{ t("存档占用") }}</div>
            </div>
          </div>
          <div class="panel stat-card">
            <span class="stat-icon purple"
              ><el-icon><Clock /></el-icon
            ></span>
            <div class="stat-body">
              <div class="stat-value">{{ formatDuration(detail.playtime_seconds) }}</div>
              <div class="stat-label">{{ t("累计游玩") }}</div>
            </div>
          </div>
          <div class="panel stat-card">
            <span class="stat-icon amber"
              ><el-icon><Calendar /></el-icon
            ></span>
            <div class="stat-body">
              <div class="stat-value">{{ formatDateTime(detail.last_played_at) }}</div>
              <div class="stat-label">{{ t("最近游玩") }}</div>
            </div>
          </div>
        </section>

        <section class="panel panel-pad">
          <div class="section-head">
            <div>
              <h2>{{ t("云端存档") }}</h2>
              <p>{{ detail.game.name }} · {{ t("覆盖或恢复会保留历史版本（每文件最近 {n} 个）。", { n: detail.history_keep }) }}</p>
              <p v-if="detail.history_file_max_bytes">
                {{ t("单文件历史版本总大小上限：{size}。", { size: formatBytes(detail.history_file_max_bytes) }) }}
              </p>
            </div>
            <div v-if="selectedSaveIds.length" class="batch-actions">
              <el-button size="small" :loading="batchSaving" @click="exportSelectedSaves"
                >{{ t("导出所选") }} ({{ selectedSaveIds.length }})</el-button
              >
              <el-button size="small" type="danger" plain :loading="batchSaving" @click="batchDeleteSaves"
                >{{ t("批量删除") }} ({{ selectedSaveIds.length }})</el-button
              >
            </div>
          </div>
          <el-table
            ref="saveTable"
            v-if="detail.saves.length"
            :data="pagedSaves"
            row-key="id"
            style="width: 100%"
            @selection-change="onSavesSelection"
          >
            <el-table-column type="selection" width="46" :reserve-selection="true" :selectable="(row: SaveMeta) => !row.deleted" />
            <el-table-column :label="t('存档')" min-width="240">
              <template #default="{ row }">
                <div class="save-title-row">
                  <span class="save-kind">{{ kindLabel(row) }}</span>
                  <span v-if="row.deleted" class="deleted-tag">{{ t("已删除") }}</span>
                </div>
                <span class="file-name">{{ row.name }}</span>
                <div v-if="saveSummary(row)" class="save-summary">{{ saveSummary(row) }}</div>
              </template>
            </el-table-column>
            <el-table-column :label="t('大小')" width="100">
              <template #default="{ row }">{{ formatBytes(row.size) }}</template>
            </el-table-column>
            <el-table-column :label="t('版本')" width="80">
              <template #default="{ row }"
                ><span class="mono">v{{ row.version }}</span></template
              >
            </el-table-column>
            <el-table-column :label="t('更新时间')" width="180">
              <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
            </el-table-column>
            <el-table-column :label="t('操作')" width="220" fixed="right">
              <template #default="{ row }">
                <el-button link type="primary" :disabled="row.deleted" @click="downloadSave(row)">{{ t("下载") }}</el-button>
                <el-button link type="primary" @click="openHistory(row)">{{ t("历史") }}</el-button>
                <el-button v-if="!row.deleted" link type="danger" :loading="deletingId === row.id" @click="deleteSave(row)">{{
                  t("删除")
                }}</el-button>
              </template>
            </el-table-column>
          </el-table>
          <div v-if="saveTotal > 20" class="table-pager">
            <el-pagination
              :current-page="savePage"
              :page-size="savePageSize"
              :total="saveTotal"
              :page-sizes="[20, 50, 100, 200]"
              layout="total, sizes, prev, pager, next"
              background
              small
              @current-change="onSavePageChange"
              @size-change="onSavePageSizeChange"
            />
          </div>
          <div v-if="!detail.saves.length && detailLoading" class="empty-inline">{{ t("正在读取…") }}</div>
          <div v-else-if="!detail.saves.length" class="empty-inline">{{ t("该用户在这个游戏下还没有云端存档。") }}</div>
        </section>

        <section class="panel panel-pad">
          <div class="section-head">
            <div>
              <h2>{{ t("存档快照（{n} / {limit}）", { n: snapTotal, limit: detail.snapshot_limit }) }}</h2>
              <p v-if="detail.auto_snapshot_max_bytes">
                {{
                  t("自动快照总大小上限：{size}；超出时优先清理最旧的未锁定自动快照，始终保留最近一次自动快照。", {
                    size: formatBytes(detail.auto_snapshot_max_bytes),
                  })
                }}
              </p>
              <p>{{ t("可下载整包 zip、回滚到快照时间点或删除快照。") }}</p>
            </div>
            <div v-if="selectedSnapIds.length" class="batch-actions">
              <el-button size="small" type="danger" plain :loading="batchSaving" @click="batchDeleteSnapshots"
                >{{ t("批量删除") }} ({{ selectedSnapIds.length }})</el-button
              >
            </div>
          </div>
          <el-table
            ref="snapTable"
            v-if="detail.snapshots.length"
            :data="pagedSnapshots"
            row-key="id"
            style="width: 100%"
            @selection-change="onSnapsSelection"
          >
            <el-table-column type="selection" width="46" :reserve-selection="true" />
            <el-table-column :label="t('快照')" min-width="220">
              <template #default="{ row }">
                <strong>{{ row.name }}</strong>
                <el-tag v-if="row.auto" size="small" type="info" effect="plain" style="margin-left: 6px">{{ t("自动") }}</el-tag>
                <el-tag v-if="row.locked" size="small" type="warning" effect="plain" style="margin-left: 6px">{{ t("已锁定") }}</el-tag>
                <div v-if="row.note" class="snap-note">{{ row.note }}</div>
              </template>
            </el-table-column>
            <el-table-column :label="t('文件数')" width="90">
              <template #default="{ row }">{{ row.file_count }}</template>
            </el-table-column>
            <el-table-column :label="t('大小')" width="110">
              <template #default="{ row }">{{ formatBytes(row.total_size) }}</template>
            </el-table-column>
            <el-table-column :label="t('创建时间')" width="180">
              <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
            </el-table-column>
            <el-table-column :label="t('操作')" width="220" fixed="right">
              <template #default="{ row }">
                <el-button link type="warning" :loading="restoringSnapId === row.id" @click="restoreSnapshot(row)">{{
                  t("回滚")
                }}</el-button>
                <el-button link type="primary" @click="downloadSnapshot(row)">{{ t("下载") }}</el-button>
                <el-button link type="danger" :loading="deletingSnapId === row.id" @click="deleteSnapshot(row)">{{ t("删除") }}</el-button>
              </template>
            </el-table-column>
          </el-table>
          <div v-if="snapTotal > 20" class="table-pager">
            <el-pagination
              :current-page="snapPage"
              :page-size="snapPageSize"
              :total="snapTotal"
              :page-sizes="[20, 50, 100, 200]"
              layout="total, sizes, prev, pager, next"
              background
              small
              @current-change="onSnapPageChange"
              @size-change="onSnapPageSizeChange"
            />
          </div>
          <div v-if="!detail.snapshots.length" class="empty-inline">{{ t("该用户在这个游戏下还没有快照。") }}</div>
        </section>
      </template>
      <div v-else-if="detailError" class="panel state-box state-error" role="alert">
        <span class="state-icon"
          ><el-icon><Warning /></el-icon
        ></span>
        <div class="state-title">{{ t("读取存档列表失败") }}</div>
        <p class="state-desc">{{ detailError }}</p>
        <div class="state-actions">
          <el-button type="primary" :loading="detailLoading" @click="loadDetail()">{{ t("重试") }}</el-button>
        </div>
      </div>
      <div v-else-if="loading || detailLoading" class="panel state-box">
        <el-icon class="is-loading" :size="26"><Refresh /></el-icon>
        <div class="muted">{{ t("正在读取…") }}</div>
      </div>
      <div v-else-if="!games.length" class="panel state-box">
        <span class="state-icon"
          ><el-icon><Files /></el-icon
        ></span>
        <div class="state-title">{{ t("服务器上还没有登记游戏。") }}</div>
      </div>
    </template>

    <UserSaveHistoryDialog
      v-model="historyVisible"
      :user-id="uid"
      :game-id="gameId"
      :file="historyTarget"
      :request="historyRequest"
      @restored="loadDetail()"
    />
  </div>
</template>

<style scoped>
.batch-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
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
  padding: 14px 18px;
  color: var(--danger-text);
}
.toolbar-panel {
  padding: 14px 18px;
  margin-bottom: 16px;
}
.toolbar-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
}
.game-select {
  width: min(300px, 100%);
}
.toolbar-row label {
  color: var(--muted);
  font-size: 12.5px;
}
.quota-text {
  color: var(--muted);
  font-size: 12.5px;
}
.stat-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 14px;
  margin-bottom: 16px;
}
.stat-card {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 16px 18px;
  min-width: 0;
}
.stat-icon {
  display: grid;
  place-items: center;
  width: 40px;
  height: 40px;
  flex: none;
  border-radius: 12px;
  font-size: 19px;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
}
.stat-icon.green {
  color: var(--success-text);
  background: var(--success-soft);
  border-color: var(--success-border);
}
.stat-icon.purple {
  color: var(--purple);
  background: var(--purple-soft);
  border-color: var(--purple-border);
}
.stat-icon.amber {
  color: var(--rating);
  background: var(--warn-soft);
  border-color: var(--warn-border);
}
.stat-body {
  min-width: 0;
}
.stat-value {
  font-size: 19px;
  font-weight: 700;
  color: var(--text);
  line-height: 1.35;
  overflow-wrap: anywhere;
}
.stat-label {
  margin-top: 3px;
  color: var(--muted);
  font-size: 12px;
}
.panel-pad {
  padding: 18px 20px;
  margin-bottom: 16px;
}
.table-pager {
  display: flex;
  justify-content: flex-end;
  margin-top: 12px;
  max-width: 100%;
  overflow-x: auto;
}
.section-head {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}
.section-head h2 {
  margin: 0;
  font-size: 16px;
}
.section-head p {
  margin: 4px 0 0;
  color: var(--muted);
  font-size: 12px;
}
.save-title-row {
  display: flex;
  align-items: center;
  gap: 6px;
}
.save-kind {
  font-size: 12px;
  color: var(--muted);
}
.deleted-tag {
  padding: 1px 6px;
  border-radius: 5px;
  font-size: 10.5px;
  color: var(--danger-text);
  background: var(--danger-soft);
}
.file-name {
  display: block;
  margin-top: 2px;
  font-size: 12px;
  color: var(--faint);
  word-break: break-all;
}
.save-summary {
  margin-top: 4px;
  font-size: 12px;
  color: var(--success);
}
.snap-note {
  margin-top: 3px;
  color: var(--muted);
  font-size: 12px;
}
.mono {
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 12px;
}
.empty-inline {
  padding: 26px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
@media (max-width: 960px) {
  .stat-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@media (max-width: 700px) {
  .toolbar-row label {
    flex-basis: 100%;
  }
  .quota-text {
    flex-basis: 100%;
  }
  .error-panel {
    flex-direction: column;
    align-items: flex-start;
  }
}
@media (max-width: 460px) {
  .stat-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
