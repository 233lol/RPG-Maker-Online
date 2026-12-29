<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Delete, StarFilled } from "@element-plus/icons-vue";
import { api, auth } from "../../api";
import type { GameDetail, GameReview } from "../../types";
import { t } from "../../i18n";
import { formatDateTime } from "../../format";

const props = defineProps<{ detail: GameDetail; gameId: number }>();
const emit = defineEmits<{ (e: "changed"): void }>();

const REVIEW_PREVIEW_LIMIT = 5;
const draft = reactive({ rating: 0, comment: "" });
const saving = ref(false);
const deletingReviewId = ref<number | null>(null);
const reviewsExpanded = ref(false);
const allReviews = computed(() => props.detail.reviews || []);
const visibleReviews = computed(() => (reviewsExpanded.value ? allReviews.value : allReviews.value.slice(0, REVIEW_PREVIEW_LIMIT)));
const hiddenReviewCount = computed(() => Math.max(0, allReviews.value.length - visibleReviews.value.length));

watch(
  () => props.gameId,
  () => {
    reviewsExpanded.value = false;
  }
);

function syncDraft() {
  const mine = props.detail.my_review;
  draft.rating = mine?.rating || 0;
  draft.comment = mine?.comment || "";
}

watch(
  () => {
    const mine = props.detail.my_review;
    return [props.gameId, mine?.updated_at ?? 0, mine?.rating ?? 0, mine?.comment ?? ""].join("|");
  },
  syncDraft,
  { immediate: true }
);

async function save() {
  if (draft.rating < 1 || draft.rating > 5) {
    ElMessage.warning(t("请先选择 1-5 星评分"));
    return;
  }
  const had = !!props.detail.my_review;
  saving.value = true;
  try {
    await api(`/games/${props.gameId}/review`, {
      method: "POST",
      body: { rating: draft.rating, comment: draft.comment.trim() },
    });
    ElMessage.success(had ? t("评价已更新") : t("评价已提交"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存评价失败"));
  } finally {
    saving.value = false;
  }
}

async function deleteMine() {
  try {
    await ElMessageBox.confirm(t("确定删除你对这个游戏的评价吗？"), t("删除我的评价"), {
      type: "warning",
      confirmButtonText: t("删除评价"),
      cancelButtonText: t("取消"),
      confirmButtonClass: "el-button--danger",
    });
  } catch {
    return;
  }
  saving.value = true;
  try {
    await api(`/games/${props.gameId}/review`, { method: "DELETE" });
    ElMessage.success(t("评价已删除"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除评价失败"));
  } finally {
    saving.value = false;
  }
}

async function deleteReview(rev: GameReview) {
  if (rev.user_id === auth.user?.id) {
    await deleteMine();
    return;
  }
  try {
    await ElMessageBox.confirm(
      t("确定删除玩家“{name}”对游戏的评价吗？", { name: rev.display_name || rev.username || `#${rev.user_id}` }),
      t("删除玩家评价"),
      {
        type: "warning",
        confirmButtonText: t("删除评价"),
        cancelButtonText: t("取消"),
        confirmButtonClass: "el-button--danger",
      }
    );
  } catch {
    return;
  }
  deletingReviewId.value = rev.user_id;
  try {
    await api(`/games/${props.gameId}/reviews/${rev.user_id}`, { method: "DELETE" });
    ElMessage.success(t("评价已删除"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除评价失败"));
  } finally {
    deletingReviewId.value = null;
  }
}
</script>

<template>
  <section class="panel reviews-panel">
    <div class="section-head">
      <div>
        <h2>{{ t("玩家评价") }}</h2>
        <p>{{ t("评分与评价对所有玩家可见；每位玩家每个游戏只能提交一条评价，可随时修改或删除。") }}</p>
      </div>
      <div class="rating-summary">
        <el-rate :model-value="detail.rating_avg || 0" disabled allow-half />
        <span class="rating-score">{{ detail.rating_count ? (detail.rating_avg || 0).toFixed(1) : t("暂无评分") }}</span>
        <span class="rating-count">{{ t("{n} 条评价", { n: detail.rating_count || 0 }) }}</span>
      </div>
    </div>

    <div class="review-editor">
      <div class="review-editor-head">
        <strong>{{ detail.my_review ? t("我的评价") : t("写下你的评价") }}</strong>
        <span v-if="detail.my_review" class="review-edited"> {{ t("上次更新：") }}{{ formatDateTime(detail.my_review.updated_at) }} </span>
      </div>
      <div class="review-form-grid">
        <el-rate v-model="draft.rating" size="large" />
        <el-input
          v-model="draft.comment"
          type="textarea"
          :rows="3"
          maxlength="500"
          show-word-limit
          :placeholder="t('分享你的游玩感受（可选）…')"
        />
      </div>
      <div class="review-editor-actions">
        <el-button type="primary" :loading="saving" :disabled="draft.rating < 1" @click="save">
          {{ detail.my_review ? t("更新评价") : t("提交评价") }}
        </el-button>
        <el-button v-if="detail.my_review" type="danger" plain :loading="saving" @click="deleteMine">
          {{ t("删除我的评价") }}
        </el-button>
      </div>
    </div>

    <div v-if="allReviews.length" class="review-list">
      <div v-for="rev in visibleReviews" :key="rev.user_id" class="review-item">
        <div class="review-item-head">
          <router-link class="review-author" :to="`/users/${rev.user_id}`">{{ rev.display_name || rev.username || t("玩家") }}</router-link>
          <el-rate :model-value="rev.rating" disabled size="small" />
          <span class="review-time">{{ formatDateTime(rev.updated_at) }}</span>
          <el-button
            v-if="detail.is_admin"
            link
            type="danger"
            size="small"
            class="review-admin-del"
            :loading="deletingReviewId === rev.user_id"
            @click="deleteReview(rev)"
          >
            <el-icon><Delete /></el-icon>{{ t("删除评价") }}
          </el-button>
        </div>
        <p v-if="rev.comment" class="review-comment">{{ rev.comment }}</p>
        <p v-else class="review-comment muted">{{ t("该玩家只留下了评分。") }}</p>
      </div>
      <div v-if="allReviews.length > REVIEW_PREVIEW_LIMIT" class="review-more">
        <el-button link type="primary" :aria-expanded="reviewsExpanded" @click="reviewsExpanded = !reviewsExpanded">
          {{ reviewsExpanded ? t("收起评价") : t("展开更多评价（还有 {n} 条）", { n: hiddenReviewCount }) }}
        </el-button>
      </div>
    </div>
    <div v-else class="empty-box small">
      <el-icon :size="30" style="color: var(--faint)"><StarFilled /></el-icon>
      <div class="big">{{ t("还没有玩家评价") }}</div>
      <p>{{ t("成为第一个评价这个游戏的玩家吧。") }}</p>
    </div>
  </section>
</template>

<style scoped>
.reviews-panel {
  padding: 22px 24px 24px;
  margin-bottom: 18px;
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 14px;
  flex-wrap: wrap;
  margin-bottom: 14px;
}
.section-head h2 {
  margin: 0;
  font-size: 17px;
  letter-spacing: 0.2px;
}
.section-head p {
  margin: 5px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.5;
}
.rating-summary {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.rating-score {
  font-size: 18px;
  font-weight: 700;
  color: var(--rating);
  font-variant-numeric: tabular-nums;
}
.rating-count {
  color: var(--muted);
  font-size: 12px;
}
.review-editor {
  padding: 14px 16px;
  border: 1px solid var(--line);
  border-radius: 13px;
  background: var(--surface-sunken);
  margin-bottom: 18px;
}
.review-editor-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  margin-bottom: 10px;
  font-size: 13.5px;
}
.review-edited {
  color: var(--faint);
  font-size: 11.5px;
}
.review-form-grid {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.review-form-grid :deep(.el-textarea__inner) {
  background: var(--surface-input);
  border-radius: 10px;
}
.review-editor-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-top: 12px;
}
.review-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.review-more {
  display: flex;
  justify-content: center;
  padding-top: 4px;
}
.review-item {
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-1);
}
.review-item-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.review-author {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
.review-time {
  color: var(--faint);
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
}
.review-admin-del {
  margin-left: auto;
}
.review-comment {
  margin: 7px 0 0;
  color: var(--muted);
  font-size: 13px;
  line-height: 1.65;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.empty-box.small {
  padding: 34px 16px;
}
@media (max-width: 700px) {
  .reviews-panel {
    padding: 18px 16px;
  }
}
</style>
