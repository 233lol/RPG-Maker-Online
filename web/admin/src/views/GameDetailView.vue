<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { ElMessage, ElMessageBox } from "element-plus";
import { ArrowLeft, Refresh, Warning } from "@element-plus/icons-vue";
import { api } from "../api";
import type {
  GameCollectionBrief,
  GameDetail,
  GameMetadata,
  GameSourcePage,
  LocalizedTag,
  SaveDiffEntry,
  SaveDiffResponse,
  SaveSummary,
} from "../types";
import { t } from "../i18n";
import { formatBytes } from "../format";
import { kindLabel } from "../save_labels";
import { mergeLocalizedTags } from "../tags";
import GameDetailHero from "../components/game-detail/GameDetailHero.vue";
import GameDlsiteSection from "../components/game-detail/GameDlsiteSection.vue";
import GameSavesSection from "../components/game-detail/GameSavesSection.vue";
import GameSnapshotsSection from "../components/game-detail/GameSnapshotsSection.vue";
import GameStorageSection from "../components/game-detail/GameStorageSection.vue";
import GameDetailReviews from "../components/game-detail/GameDetailReviews.vue";
import GameAdminSection from "../components/game-detail/GameAdminSection.vue";
import GameContentSection from "../components/game-detail/GameContentSection.vue";
import GameStatsSection from "../components/game-detail/GameStatsSection.vue";
import GameGallery from "../components/game-detail/GameGallery.vue";

const route = useRoute();
const router = useRouter();
const id = Number(route.params.id);

const detail = ref<GameDetail | null>(null);
const loading = ref(true);
const error = ref("");
const refreshError = ref("");
let loadSeq = 0;
const savesPage = ref(1);
const savesPageSize = ref(50);
const snapshotsPage = ref(1);
const snapshotsPageSize = ref(50);
const activeTab = ref<"overview" | "dlsite">("overview");
const tabOverview = ref<HTMLButtonElement | null>(null);
const tabDlsite = ref<HTMLButtonElement | null>(null);
const iconFailed = ref(false);
const coverInput = ref<HTMLInputElement | null>(null);
const coverUploading = ref(false);
const coverStamp = ref(Date.now());

async function load(silent = false) {
  const seq = ++loadSeq;
  if (!silent) {
    loading.value = true;
    error.value = "";
  }
  try {
    const params = new URLSearchParams({
      saves_page: String(savesPage.value),
      saves_page_size: String(savesPageSize.value),
      snapshots_page: String(snapshotsPage.value),
      snapshots_page_size: String(snapshotsPageSize.value),
    });
    const res = await api<GameDetail>(`/games/${id}?${params.toString()}`);
    if (seq !== loadSeq) return;
    detail.value = res;
    if (typeof res.saves_page === "number" && res.saves_page > 0) savesPage.value = res.saves_page;
    if (typeof res.saves_page_size === "number" && res.saves_page_size > 0) savesPageSize.value = res.saves_page_size;
    if (typeof res.snapshots_page === "number" && res.snapshots_page > 0) snapshotsPage.value = res.snapshots_page;
    if (typeof res.snapshots_page_size === "number" && res.snapshots_page_size > 0) snapshotsPageSize.value = res.snapshots_page_size;
    error.value = "";
    refreshError.value = "";
  } catch (e: any) {
    if (seq !== loadSeq) return;
    const msg = e?.message || t("读取游戏详情失败");
    if (detail.value) refreshError.value = msg;
    else error.value = msg;
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

function onSavesPageChange(page: number) {
  savesPage.value = page;
  void load(true);
}

function onSavesPageSizeChange(size: number) {
  savesPageSize.value = size;
  savesPage.value = 1;
  void load(true);
}

function onSnapshotsPageChange(page: number) {
  snapshotsPage.value = page;
  void load(true);
}

function onSnapshotsPageSizeChange(size: number) {
  snapshotsPageSize.value = size;
  snapshotsPage.value = 1;
  void load(true);
}

onMounted(() => void load());
watch(
  () => detail.value?.source_page,
  (page) => {
    if (!page && activeTab.value === "dlsite") activeTab.value = "overview";
  }
);

function openTagFilter(key: string) {
  void router.push({ path: "/library", query: { tag: key } });
}

function onTabKeydown(event: KeyboardEvent, current: "overview" | "dlsite") {
  if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
  event.preventDefault();
  if (event.key === "Home") activeTab.value = "overview";
  else if (event.key === "End") activeTab.value = "dlsite";
  else activeTab.value = current === "overview" ? "dlsite" : "overview";
  (activeTab.value === "overview" ? tabOverview : tabDlsite).value?.focus();
}

const favoriteBusy = ref(false);
const statusBusy = ref(false);

async function setGameStatus(status: string) {
  if (!detail.value || statusBusy.value) return;
  statusBusy.value = true;
  try {
    const res = await api<{ status: string; status_updated_at: number }>(`/games/${id}/progress`, {
      method: "PUT",
      body: { status },
    });
    detail.value.status = res.status;
    detail.value.status_updated_at = res.status_updated_at;
    ElMessage.success(t("已更新游玩状态"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    statusBusy.value = false;
  }
}

async function toggleFavorite() {
  if (!detail.value || favoriteBusy.value) return;
  favoriteBusy.value = true;
  try {
    const res = await api<{ favorite: boolean }>(`/games/${id}/favorite`, { method: "POST" });
    detail.value.favorite = res.favorite;
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    favoriteBusy.value = false;
  }
}

const collectionBusy = ref(false);

async function toggleCollection(collectionId: number) {
  if (!detail.value || collectionBusy.value) return;
  const list = detail.value.collections || [];
  const target = list.find((c: GameCollectionBrief) => c.id === collectionId);
  if (!target) return;
  collectionBusy.value = true;
  try {
    if (target.has_game) {
      await api(`/collections/${collectionId}/games/${id}`, { method: "DELETE" });
      target.has_game = false;
    } else {
      await api(`/collections/${collectionId}/games/${id}`, { method: "PUT" });
      target.has_game = true;
    }
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    collectionBusy.value = false;
  }
}

async function createCollectionWithGame() {
  if (!detail.value || collectionBusy.value) return;
  let name = "";
  try {
    const res = await ElMessageBox.prompt(t("请输入清单名称"), t("新建游戏清单"), {
      confirmButtonText: t("创建"),
      cancelButtonText: t("取消"),
      inputValidator: (value: string) => (value && value.trim() ? true : t("清单名称不能为空")),
    });
    name = ((res as { value: string }).value || "").trim();
  } catch {
    return;
  }
  if (!name) return;
  collectionBusy.value = true;
  try {
    const created = await api<{ collection: { id: number; name: string; is_public: boolean } }>("/collections", {
      method: "POST",
      body: { name, is_public: false },
    });
    await api(`/collections/${created.collection.id}/games/${id}`, { method: "PUT" });
    if (detail.value) {
      detail.value.collections = [
        ...(detail.value.collections || []),
        { id: created.collection.id, name: created.collection.name, is_public: created.collection.is_public, has_game: true },
      ];
    }
    ElMessage.success(t("已加入清单"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("操作失败"));
  } finally {
    collectionBusy.value = false;
  }
}

function scrollToSection(sectionId: string) {
  const target = document.getElementById(sectionId);
  if (!target) return;
  const reduceMotion = typeof window.matchMedia === "function" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  target.scrollIntoView({ behavior: reduceMotion ? "auto" : "smooth", block: "start" });
}

/* ---------- cover upload (admin edit dialog) ---------- */
function pickCover() {
  coverInput.value?.click();
}

async function onCoverSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const files = Array.from(input.files || []);
  input.value = "";
  if (!files.length) return;
  const fd = new FormData();
  fd.append("cover", files[0], files[0].name);
  coverUploading.value = true;
  try {
    await api(`/admin/games/${id}/cover`, { method: "POST", body: fd });
    ElMessage.success(t("封面已更新"));
    iconFailed.value = false;
    coverStamp.value = Date.now();
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("上传封面失败"));
  } finally {
    coverUploading.value = false;
  }
}

async function removeCover() {
  coverUploading.value = true;
  try {
    await api(`/admin/games/${id}/cover`, { method: "DELETE" });
    ElMessage.success(t("已移除自定义封面"));
    iconFailed.value = false;
    coverStamp.value = Date.now();
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("移除失败"));
  } finally {
    coverUploading.value = false;
  }
}

/* ---------- edit game metadata ---------- */
const editVisible = ref(false);
const editSaving = ref(false);
const metaFetching = ref(false);
const fetchedLocalizedTags = ref<LocalizedTag[] | null>(null);
const fetchedSourcePage = ref<GameSourcePage | null>(null);
const fetchedTagsText = ref("");
const editForm = reactive({
  name: "",
  description: "",
  tags: "",
  developer: "",
  publisher: "",
  releaseDate: "",
  sourceUrl: "",
  enabled: true,
});

function openEdit() {
  if (!detail.value) return;
  const g = detail.value.game;
  editForm.name = g.name;
  editForm.description = g.description;
  editForm.tags = g.tags;
  editForm.developer = g.developer || "";
  editForm.publisher = g.publisher || "";
  editForm.releaseDate = g.release_date || "";
  editForm.sourceUrl = g.source_url || "";
  editForm.enabled = g.enabled;
  fetchedLocalizedTags.value = null;
  fetchedSourcePage.value = null;
  fetchedTagsText.value = "";
  editVisible.value = true;
}

async function fetchMetadata() {
  const url = editForm.sourceUrl.trim();
  if (!url) {
    ElMessage.warning(t("请输入元数据链接"));
    return;
  }
  metaFetching.value = true;
  try {
    const res = await api<{ metadata: GameMetadata }>("/admin/metadata/fetch", {
      method: "POST",
      body: { url },
    });
    const m = res.metadata;
    if (m.title) editForm.name = m.title;
    editForm.description = m.description || "";
    fetchedTagsText.value = (m.tags || []).join(" ");
    editForm.tags = fetchedTagsText.value;
    editForm.developer = m.developer || "";
    editForm.publisher = m.publisher || "";
    editForm.releaseDate = m.release_date || "";
    if (m.source_url) editForm.sourceUrl = m.source_url;
    fetchedLocalizedTags.value = m.localized_tags && m.localized_tags.length ? m.localized_tags : null;
    fetchedSourcePage.value = m.page || null;
    ElMessage.success(t("已获取元数据，请确认后保存"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("获取元数据失败"));
  } finally {
    metaFetching.value = false;
  }
}

async function saveEdit() {
  if (!editForm.name.trim()) {
    ElMessage.warning(t("游戏名称不能为空"));
    return;
  }
  editSaving.value = true;
  try {
    const body: Record<string, unknown> = {
      name: editForm.name.trim(),
      description: editForm.description,
      tags: editForm.tags,
      developer: editForm.developer,
      publisher: editForm.publisher,
      release_date: editForm.releaseDate,
      source_url: editForm.sourceUrl,
      enabled: editForm.enabled,
    };
    if (fetchedLocalizedTags.value) {
      body.localized_tags =
        editForm.tags.trim() === fetchedTagsText.value.trim()
          ? fetchedLocalizedTags.value
          : mergeLocalizedTags(fetchedLocalizedTags.value, editForm.tags);
    }
    if (fetchedSourcePage.value && editForm.sourceUrl.trim() === fetchedSourcePage.value.source_url) {
      body.source_page = fetchedSourcePage.value;
    }
    await api(`/games/${id}`, {
      method: "PATCH",
      body,
    });
    ElMessage.success(t("已保存"));
    editVisible.value = false;
    fetchedLocalizedTags.value = null;
    fetchedSourcePage.value = null;
    fetchedTagsText.value = "";
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存失败"));
  } finally {
    editSaving.value = false;
  }
}

/* ---------- generic diff dialog (revision / snapshot comparisons) ---------- */
const diffVisible = ref(false);
const diffLoading = ref(false);
const diffTitle = ref("");
const diffFiles = ref<SaveDiffEntry[]>([]);
const diffStats = reactive({ added: 0, removed: 0, changed: 0, unchanged: 0 });
const diffShowUnchanged = ref(false);
const diffError = ref("");
const diffRequest = ref<{ title: string; url: string } | null>(null);
let diffSeq = 0;

const visibleDiffFiles = computed(() =>
  diffShowUnchanged.value ? diffFiles.value : diffFiles.value.filter((f) => f.status !== "unchanged")
);

function statusLabel(status: string): string {
  switch (status) {
    case "added":
      return t("新增");
    case "removed":
      return t("移除");
    case "changed":
      return t("已修改");
    default:
      return t("未变化");
  }
}

function summaryLine(s: SaveSummary | undefined, size: number): string {
  if (!s) return size ? formatBytes(size) : "";
  const parts: string[] = [];
  if (s.playtime) parts.push(s.playtime);
  if (s.location) parts.push(s.location);
  if (s.characters?.length) parts.push(s.characters.join("、"));
  if (s.unparsed) parts.push(t("未识别存档格式"));
  if (!parts.length) return formatBytes(size);
  return parts.join(" · ");
}

function changedSummary(e: SaveDiffEntry): string {
  if (e.status === "added") return e.to ? summaryLine(e.to, e.size_to) : formatBytes(e.size_to);
  if (e.status === "removed") return e.from ? summaryLine(e.from, e.size_from) : formatBytes(e.size_from);
  const parts: string[] = [];
  if ((e.from?.playtime || "") !== (e.to?.playtime || ""))
    parts.push(`${t("游玩时间")}: ${e.from?.playtime || "-"} → ${e.to?.playtime || "-"}`);
  if ((e.from?.location || "") !== (e.to?.location || ""))
    parts.push(`${t("地点")}: ${e.from?.location || "-"} → ${e.to?.location || "-"}`);
  if ((e.from?.characters || []).join(",") !== (e.to?.characters || []).join(",")) {
    parts.push(`${t("队伍")}: ${(e.from?.characters || []).join("、") || "-"} → ${(e.to?.characters || []).join("、") || "-"}`);
  }
  if (!parts.length) parts.push(`${formatBytes(e.size_from)} → ${formatBytes(e.size_to)}`);
  return parts.join("；");
}

async function openDiff(payload: { title: string; url: string }) {
  const seq = ++diffSeq;
  diffRequest.value = payload;
  diffVisible.value = true;
  diffLoading.value = true;
  diffError.value = "";
  diffFiles.value = [];
  diffShowUnchanged.value = false;
  diffTitle.value = payload.title;
  Object.assign(diffStats, { added: 0, removed: 0, changed: 0, unchanged: 0 });
  try {
    const res = await api<SaveDiffResponse>(payload.url);
    if (seq !== diffSeq) return;
    diffFiles.value = res.files;
    Object.assign(diffStats, res.stats);
  } catch (e: any) {
    if (seq !== diffSeq) return;
    diffError.value = e?.message || t("对比失败");
    ElMessage.error(diffError.value);
  } finally {
    if (seq === diffSeq) diffLoading.value = false;
  }
}

function retryDiff() {
  if (diffRequest.value) void openDiff(diffRequest.value);
}
</script>

<template>
  <div class="page detail-page">
    <div class="crumb-row">
      <button class="back-link" @click="router.push('/library')">
        <el-icon><ArrowLeft /></el-icon>
        <span>{{ t("返回游戏库") }}</span>
      </button>
    </div>

    <div v-if="error && !detail" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("游戏详情加载失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-else-if="loading" class="panel state-box">
      <el-icon class="is-loading" :size="28"><Refresh /></el-icon>
      <div class="muted">{{ t("正在读取游戏信息…") }}</div>
    </div>

    <template v-else-if="detail">
      <div v-if="refreshError" class="panel state-box state-error compact" role="alert">
        <span class="state-icon"
          ><el-icon><Warning /></el-icon
        ></span>
        <div class="state-title">{{ t("读取游戏详情失败") }}</div>
        <p class="state-desc">{{ refreshError }}</p>
        <div class="state-actions">
          <el-button type="primary" @click="load(true)">{{ t("重试") }}</el-button>
        </div>
      </div>
      <GameDetailHero
        :id="id"
        :detail="detail"
        :icon-failed="iconFailed"
        :cover-stamp="coverStamp"
        :favorite-busy="favoriteBusy"
        :status-busy="statusBusy"
        :collections="detail.collections"
        :collection-busy="collectionBusy"
        @icon-error="iconFailed = true"
        @toggle-favorite="toggleFavorite"
        @set-status="setGameStatus"
        @edit="openEdit"
        @tag-click="openTagFilter"
        @toggle-collection="toggleCollection"
        @new-collection="createCollectionWithGame"
      />

      <div v-if="detail.source_page" class="detail-tabs panel" role="tablist" :aria-label="t('页面切换')">
        <button
          id="detail-tab-overview"
          ref="tabOverview"
          type="button"
          class="detail-tab"
          role="tab"
          :tabindex="activeTab === 'overview' ? 0 : -1"
          aria-controls="detail-panel-overview"
          :class="{ active: activeTab === 'overview' }"
          :aria-selected="activeTab === 'overview'"
          @click="activeTab = 'overview'"
          @keydown="onTabKeydown($event, 'overview')"
        >
          {{ t("游戏详情") }}
        </button>
        <button
          id="detail-tab-dlsite"
          ref="tabDlsite"
          type="button"
          class="detail-tab"
          role="tab"
          :tabindex="activeTab === 'dlsite' ? 0 : -1"
          aria-controls="detail-panel-dlsite"
          :class="{ active: activeTab === 'dlsite' }"
          :aria-selected="activeTab === 'dlsite'"
          @click="activeTab = 'dlsite'"
          @keydown="onTabKeydown($event, 'dlsite')"
        >
          {{ t("来源页面") }}
        </button>
      </div>

      <div
        v-if="activeTab === 'dlsite' && detail.source_page"
        id="detail-panel-dlsite"
        class="detail-tab-panel"
        role="tabpanel"
        aria-labelledby="detail-tab-dlsite"
      >
        <GameDlsiteSection :detail="detail" @tag-click="openTagFilter" />
      </div>

      <div
        v-if="activeTab === 'overview'"
        id="detail-panel-overview"
        class="detail-tab-panel"
        role="tabpanel"
        aria-labelledby="detail-tab-overview"
      >
        <nav class="detail-section-nav panel" :aria-label="t('页面导航')">
          <button
            v-if="(detail.gallery && detail.gallery.length > 0) || detail.is_admin"
            type="button"
            class="detail-section-link"
            @click="scrollToSection('game-gallery')"
          >
            {{ t("游戏画廊") }}
          </button>
          <button type="button" class="detail-section-link" @click="scrollToSection('game-saves')">{{ t("云端存档") }}</button>
          <button type="button" class="detail-section-link" @click="scrollToSection('game-snapshots')">{{ t("存档快照") }}</button>
          <button type="button" class="detail-section-link" @click="scrollToSection('game-storage')">{{ t("插件存储") }}</button>
          <button type="button" class="detail-section-link" @click="scrollToSection('game-reviews')">{{ t("玩家评价") }}</button>
          <template v-if="detail.is_admin">
            <button type="button" class="detail-section-link" @click="scrollToSection('game-stats')">{{ t("游戏统计") }}</button>
            <button type="button" class="detail-section-link" @click="scrollToSection('game-content')">{{ t("内容版本") }}</button>
            <button type="button" class="detail-section-link" @click="scrollToSection('game-admin')">{{ t("管理员信息") }}</button>
          </template>
        </nav>

        <div id="game-gallery" class="detail-section-anchor">
          <GameGallery :id="id" :detail="detail" @changed="load(true)" />
        </div>

        <div id="game-saves" class="detail-section-anchor">
          <GameSavesSection
            :id="id"
            :detail="detail"
            :page="savesPage"
            :page-size="savesPageSize"
            @update:page="onSavesPageChange"
            @update:page-size="onSavesPageSizeChange"
            @changed="load(true)"
            @compare="openDiff"
          />
        </div>

        <div id="game-snapshots" class="detail-section-anchor">
          <GameSnapshotsSection
            :id="id"
            :detail="detail"
            :page="snapshotsPage"
            :page-size="snapshotsPageSize"
            @update:page="onSnapshotsPageChange"
            @update:page-size="onSnapshotsPageSizeChange"
            @changed="load(true)"
            @compare="openDiff"
          />
        </div>
        <div id="game-storage" class="detail-section-anchor">
          <GameStorageSection :id="id" @changed="load(true)" />
        </div>

        <div id="game-reviews" class="detail-section-anchor">
          <GameDetailReviews :detail="detail" :game-id="id" @changed="load(true)" />
        </div>

        <div id="game-stats" class="detail-section-anchor">
          <GameStatsSection :id="id" :detail="detail" />
        </div>

        <div id="game-content" class="detail-section-anchor">
          <GameContentSection :id="id" :detail="detail" @changed="load(true)" />
        </div>

        <div id="game-admin" class="detail-section-anchor">
          <GameAdminSection :id="id" :detail="detail" @changed="load(true)" />
        </div>
      </div>
    </template>

    <el-dialog v-model="diffVisible" :title="`${t('存档对比')} · ${diffTitle}`" width="min(860px, 96vw)" append-to-body>
      <div v-loading="diffLoading" class="diff-body">
        <div class="diff-stats">
          <el-tag type="success" effect="plain">{{ t("新增") }} {{ diffStats.added }}</el-tag>
          <el-tag type="warning" effect="plain">{{ t("已修改") }} {{ diffStats.changed }}</el-tag>
          <el-tag type="danger" effect="plain">{{ t("移除") }} {{ diffStats.removed }}</el-tag>
          <el-tag type="info" effect="plain">{{ t("未变化") }} {{ diffStats.unchanged }}</el-tag>
          <el-checkbox v-model="diffShowUnchanged" style="margin-left: auto">{{ t("显示未变化的文件") }}</el-checkbox>
        </div>
        <div v-if="diffError && !diffLoading" class="diff-error" role="alert">
          <span>{{ diffError }}</span>
          <el-button size="small" :disabled="!diffRequest" @click="retryDiff">{{ t("重试") }}</el-button>
        </div>
        <el-table v-else-if="visibleDiffFiles.length" :data="visibleDiffFiles" max-height="460">
          <el-table-column :label="t('文件')" min-width="170">
            <template #default="{ row }">
              <div class="mono diff-name">{{ row.name }}</div>
              <div class="diff-kind">{{ kindLabel(row.kind) }}</div>
            </template>
          </el-table-column>
          <el-table-column :label="t('状态')" width="90">
            <template #default="{ row }">
              <el-tag
                size="small"
                :type="
                  row.status === 'added' ? 'success' : row.status === 'removed' ? 'danger' : row.status === 'changed' ? 'warning' : 'info'
                "
                effect="plain"
                >{{ statusLabel(row.status) }}</el-tag
              >
            </template>
          </el-table-column>
          <el-table-column :label="t('变化')" min-width="300">
            <template #default="{ row }">
              <div v-if="row.status === 'unchanged'" class="diff-same">
                {{ summaryLine(row.to || row.from, row.size_to || row.size_from) }}
              </div>
              <div v-else class="diff-change">{{ changedSummary(row) }}</div>
            </template>
          </el-table-column>
        </el-table>
        <div v-else-if="!diffLoading" class="empty-box small">
          <p>{{ diffStats.unchanged ? t("两个版本的内容完全一致") : t("没有差异") }}</p>
        </div>
      </div>
      <template #footer>
        <el-button @click="diffVisible = false">{{ t("关闭") }}</el-button>
      </template>
    </el-dialog>

    <el-dialog
      v-model="editVisible"
      :title="t('编辑游戏信息')"
      width="min(560px, 94vw)"
      class="game-edit-dialog"
      append-to-body
      :close-on-click-modal="!editSaving"
    >
      <el-form label-position="top">
        <el-form-item :label="t('游戏封面（PNG / JPEG / GIF / WebP，最大 2 MB）')">
          <div class="cover-edit-row">
            <div class="cover-edit-preview">
              <img
                v-if="detail?.has_icon && !iconFailed"
                :src="`/api/v1/games/${id}/icon?v=${coverStamp}`"
                alt=""
                @error="iconFailed = true"
              />
              <span v-else>{{ t("暂无封面") }}</span>
            </div>
            <div class="cover-edit-actions">
              <input
                ref="coverInput"
                type="file"
                accept="image/png,image/jpeg,image/gif,image/webp"
                class="hidden-input"
                @change="onCoverSelected"
              />
              <div class="cover-edit-buttons">
                <el-button size="small" :loading="coverUploading" @click="pickCover">{{ t("上传封面") }}</el-button>
                <el-button v-if="detail?.custom_cover" size="small" type="danger" plain :loading="coverUploading" @click="removeCover">{{
                  t("移除自定义封面")
                }}</el-button>
              </div>
              <span class="cover-edit-hint">{{
                detail?.custom_cover ? t("当前使用上传的自定义封面") : t("当前使用游戏原目录图标（如有）")
              }}</span>
            </div>
          </div>
        </el-form-item>
        <el-form-item :label="t('元数据链接（bgm.tv / DLsite / Steam / VNDB / Getchu / FANZA）')">
          <div class="meta-fetch-row">
            <el-input
              v-model="editForm.sourceUrl"
              clearable
              placeholder="https://bgm.tv/subject/12345 / https://store.steampowered.com/app/123 / https://vndb.org/v12345 / https://www.getchu.com/soft.phtml?id=12345"
              @keyup.enter="fetchMetadata"
            />
            <el-button :loading="metaFetching" @click="fetchMetadata">{{ t("自动获取") }}</el-button>
          </div>
          <span class="meta-fetch-hint">{{
            t("填入 bgm.tv、DLsite、Steam、VNDB、Getchu 或 FANZA 作品页链接自动获取信息，获取后可继续修改再保存")
          }}</span>
        </el-form-item>
        <el-form-item :label="t('显示名称')">
          <el-input v-model="editForm.name" maxlength="120" show-word-limit />
        </el-form-item>
        <div class="meta-two-col">
          <el-form-item :label="t('制作厂商')">
            <el-input v-model="editForm.developer" maxlength="200" :placeholder="t('例如：某社团 / 某工作室')" />
          </el-form-item>
          <el-form-item :label="t('发行商')">
            <el-input v-model="editForm.publisher" maxlength="200" :placeholder="t('例如：某社团 / 某工作室')" />
          </el-form-item>
        </div>
        <el-form-item :label="t('发行日期')">
          <el-input v-model="editForm.releaseDate" maxlength="40" :placeholder="t('例如：2024-05-01')" />
        </el-form-item>
        <el-form-item :label="t('简介')">
          <el-input
            v-model="editForm.description"
            type="textarea"
            :rows="4"
            maxlength="2000"
            show-word-limit
            :placeholder="t('展示在游戏库卡片和详情页上的介绍')"
          />
        </el-form-item>
        <el-form-item :label="t('标签（空格或逗号分隔）')">
          <el-input v-model="editForm.tags" maxlength="200" :placeholder="t('例如：RPG 奇幻 剧情')" />
        </el-form-item>
        <el-form-item :label="t('启用状态')">
          <div class="enable-switch">
            <el-switch v-model="editForm.enabled" :aria-label="t('启用状态')" />
            <span class="enable-switch-text" :class="{ off: !editForm.enabled }">
              {{ editForm.enabled ? t("已启用，玩家可以启动") : t("已停用，玩家无法启动") }}
            </span>
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="editVisible = false">{{ t("取消") }}</el-button>
        <el-button type="primary" :loading="editSaving" @click="saveEdit">{{ t("保存") }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.crumb-row {
  margin-bottom: 14px;
}
.back-link {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 6px 10px 6px 6px;
  margin-left: -6px;
  border: 0;
  border-radius: 9px;
  background: transparent;
  color: var(--muted);
  font: 500 13.5px var(--font);
  cursor: pointer;
  transition: all 0.15s ease;
}
.back-link:hover {
  color: var(--text-strong);
  background: var(--surface-3);
}
.hidden-input {
  display: none;
}
.detail-tabs {
  display: inline-flex;
  gap: 4px;
  padding: 4px;
  margin-bottom: 18px;
  border-radius: 12px;
}
.detail-tab {
  padding: 8px 14px;
  border: 0;
  border-radius: 9px;
  background: transparent;
  color: var(--muted);
  font: 500 13px var(--font);
  cursor: pointer;
  transition: all 0.15s ease;
}
.detail-tab:hover {
  color: var(--text);
}
.detail-tab.active {
  color: var(--accent-contrast);
  background: var(--accent-soft-strong);
  box-shadow: inset 0 0 0 1px var(--accent-border);
}
.detail-section-nav {
  position: sticky;
  top: 78px;
  z-index: 8;
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  padding: 5px;
  margin-bottom: 18px;
  border-radius: 13px;
  background: var(--panel-solid);
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.22);
}
.detail-section-link {
  padding: 6px 12px;
  border: 0;
  border-radius: 9px;
  background: transparent;
  color: var(--muted);
  font: 500 12.5px var(--font);
  cursor: pointer;
  transition:
    color 0.15s ease,
    background 0.15s ease;
}
.detail-section-link:hover {
  color: var(--text);
  background: var(--surface-3);
}
.detail-section-anchor {
  scroll-margin-top: 138px;
}
@media (max-width: 860px) {
  .detail-section-nav {
    position: static;
    box-shadow: none;
  }
  .detail-section-anchor {
    scroll-margin-top: 108px;
  }
}
.diff-stats {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.diff-name {
  font-size: 12.5px;
  word-break: break-all;
}
.diff-kind {
  color: var(--faint);
  font-size: 11.5px;
  margin-top: 2px;
}
.diff-change {
  font-size: 13px;
  line-height: 1.5;
}
.diff-same {
  color: var(--faint);
  font-size: 13px;
}
.diff-body {
  min-height: 120px;
}
.diff-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 24px 4px;
  color: var(--danger-text);
  font-size: 13px;
}
.meta-fetch-row {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
}
.meta-fetch-row .el-input {
  flex: 1;
  min-width: 0;
}
.meta-fetch-hint {
  display: block;
  margin-top: 6px;
  color: var(--muted);
  font-size: 12px;
  line-height: 1.5;
}
.meta-two-col {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
}
@media (max-width: 560px) {
  .meta-two-col {
    grid-template-columns: 1fr;
    gap: 0;
  }
}
.cover-edit-row {
  display: flex;
  align-items: center;
  gap: 14px;
  width: 100%;
}
.cover-edit-preview {
  width: 82px;
  height: 82px;
  flex: none;
  border-radius: 12px;
  overflow: hidden;
  display: grid;
  place-items: center;
  background: var(--surface-input);
  border: 1px solid var(--line);
  color: var(--muted);
  font-size: 12px;
}
.cover-edit-preview img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.cover-edit-actions {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
.cover-edit-buttons {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.cover-edit-hint {
  color: var(--muted);
  font-size: 12px;
}
.empty-box.small {
  padding: 38px 18px;
}
.empty-box p {
  margin: 0;
  max-width: 520px;
  line-height: 1.7;
  font-size: 13px;
}
.enable-switch {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}
.enable-switch-text {
  color: var(--accent-2);
  font-size: 13px;
  font-weight: 600;
}
.enable-switch-text.off {
  color: var(--muted);
}
</style>
