<script setup lang="ts">
import { computed, ref } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { Delete, Picture, Upload } from "@element-plus/icons-vue";
import { api } from "../../api";
import type { GameDetail, GameGalleryImage } from "../../types";
import { t } from "../../i18n";

const props = defineProps<{
  id: number;
  detail: GameDetail;
}>();
const emit = defineEmits<{ (e: "changed"): void }>();

const fileInput = ref<HTMLInputElement | null>(null);
const caption = ref("");
const uploading = ref(false);
const deletingId = ref<number | null>(null);
const previewIndex = ref<number | null>(null);
const failed = ref<Record<number, boolean>>({});

const images = computed<GameGalleryImage[]>(() => props.detail.gallery || []);
const previewImage = computed<GameGalleryImage | null>(() => {
  if (previewIndex.value === null) return null;
  return images.value[previewIndex.value] || null;
});

function imageUrl(img: GameGalleryImage) {
  return `/api/v1/games/${props.id}/gallery/${img.id}`;
}

function openPreview(index: number) {
  previewIndex.value = index;
}

function stepPreview(delta: number) {
  if (!images.value.length || previewIndex.value === null) return;
  const next = (previewIndex.value + delta + images.value.length) % images.value.length;
  previewIndex.value = next;
}

function pickImage() {
  fileInput.value?.click();
}

async function onFileSelected(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  const fd = new FormData();
  fd.append("image", file, file.name);
  if (caption.value.trim()) fd.append("caption", caption.value.trim());
  uploading.value = true;
  try {
    await api(`/admin/games/${props.id}/gallery`, { method: "POST", body: fd });
    caption.value = "";
    ElMessage.success(t("截图已上传"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("上传截图失败"));
  } finally {
    uploading.value = false;
  }
}

async function removeImage(img: GameGalleryImage) {
  try {
    await ElMessageBox.confirm(t("确定删除这张截图吗？"), t("删除截图"), {
      type: "warning",
      confirmButtonText: t("删除"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  deletingId.value = img.id;
  try {
    await api(`/admin/games/${props.id}/gallery/${img.id}`, { method: "DELETE" });
    ElMessage.success(t("截图已删除"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("删除截图失败"));
  } finally {
    deletingId.value = null;
  }
}

async function editCaption(img: GameGalleryImage) {
  try {
    const res = await ElMessageBox.prompt(t("截图说明"), t("编辑说明"), {
      inputValue: img.caption || "",
      inputValidator: (v: string) => !v || v.length <= 200 || t("截图说明不能超过 200 个字符"),
      confirmButtonText: t("保存"),
      cancelButtonText: t("取消"),
    });
    await api(`/admin/games/${props.id}/gallery/${img.id}`, { method: "PATCH", body: { caption: res.value || "" } });
    ElMessage.success(t("截图说明已保存"));
    emit("changed");
  } catch (e: any) {
    if (e !== "cancel" && e !== "close" && e?.message) ElMessage.error(e.message || t("保存截图说明失败"));
  }
}
</script>

<template>
  <section v-if="images.length || detail.is_admin" class="panel gallery-panel">
    <div class="gallery-head">
      <div>
        <h2>{{ t("游戏画廊") }}</h2>
        <p class="sub">{{ t("管理员可以上传游戏截图画廊，玩家可在详情页查看大图。") }}</p>
      </div>
      <div v-if="detail.is_admin" class="gallery-actions">
        <el-input v-model="caption" size="small" maxlength="200" :placeholder="t('截图说明（可选）')" class="gallery-caption-input" />
        <input
          ref="fileInput"
          type="file"
          accept="image/png,image/jpeg,image/gif,image/webp"
          class="sr-only"
          tabindex="-1"
          @change="onFileSelected"
        />
        <el-button size="small" type="primary" :loading="uploading" @click="pickImage">
          <el-icon><Upload /></el-icon>
          <span>{{ t("上传截图") }}</span>
        </el-button>
      </div>
    </div>

    <div v-if="images.length" class="gallery-grid">
      <figure v-for="(img, index) in images" :key="img.id" class="gallery-item">
        <button type="button" class="gallery-thumb" :aria-label="img.caption || t('查看大图')" @click="openPreview(index)">
          <img
            v-if="!failed[img.id]"
            :src="imageUrl(img)"
            :alt="img.caption || t('游戏截图')"
            loading="lazy"
            @error="failed[img.id] = true"
          />
          <span v-else class="gallery-fallback"
            ><el-icon><Picture /></el-icon
          ></span>
        </button>
        <figcaption v-if="img.caption" class="gallery-item-caption">{{ img.caption }}</figcaption>
        <div v-if="detail.is_admin" class="gallery-item-actions">
          <el-button size="small" link @click="editCaption(img)">{{ t("编辑说明") }}</el-button>
          <el-button size="small" link type="danger" :loading="deletingId === img.id" :aria-label="t('删除截图')" @click="removeImage(img)">
            <el-icon><Delete /></el-icon>
          </el-button>
        </div>
      </figure>
    </div>
    <div v-else class="gallery-empty">{{ t("暂无截图，管理员可以上传游戏截图画廊。") }}</div>

    <el-dialog
      :model-value="previewImage !== null"
      :title="previewImage?.caption || t('游戏截图')"
      width="min(1000px, 96vw)"
      append-to-body
      @close="previewIndex = null"
    >
      <div v-if="previewImage" class="gallery-preview">
        <img :src="imageUrl(previewImage)" :alt="previewImage.caption || t('游戏截图')" />
        <div v-if="images.length > 1" class="gallery-preview-nav">
          <el-button @click="stepPreview(-1)">{{ t("上一张") }}</el-button>
          <span>{{ (previewIndex ?? 0) + 1 }} / {{ images.length }}</span>
          <el-button @click="stepPreview(1)">{{ t("下一张") }}</el-button>
        </div>
      </div>
    </el-dialog>
  </section>
</template>

<style scoped>
.gallery-panel {
  padding: 18px 20px;
  margin-bottom: 18px;
}
.gallery-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 14px;
  margin-bottom: 14px;
}
.gallery-head h2 {
  margin: 0 0 4px;
  font-size: 17px;
}
.gallery-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  justify-content: flex-end;
}
.gallery-caption-input {
  width: 220px;
}
.gallery-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 12px;
}
.gallery-item {
  margin: 0;
  padding: 8px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface-sunken);
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.gallery-thumb {
  display: block;
  width: 100%;
  aspect-ratio: 16 / 9;
  padding: 0;
  border: 0;
  border-radius: 8px;
  overflow: hidden;
  background: var(--line);
  cursor: zoom-in;
}
.gallery-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}
.gallery-fallback {
  display: grid;
  place-items: center;
  width: 100%;
  height: 100%;
  color: var(--muted);
  font-size: 24px;
}
.gallery-item-caption {
  font-size: 12px;
  color: var(--muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.gallery-item-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.gallery-empty {
  padding: 16px 0;
  color: var(--muted);
  font-size: 13px;
}
.gallery-preview {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
}
.gallery-preview img {
  max-width: 100%;
  max-height: 72vh;
  border-radius: 10px;
  object-fit: contain;
}
.gallery-preview-nav {
  display: flex;
  align-items: center;
  gap: 14px;
  font-size: 13px;
  color: var(--muted);
}
@media (max-width: 640px) {
  .gallery-head {
    flex-direction: column;
  }
  .gallery-actions {
    justify-content: flex-start;
    width: 100%;
  }
  .gallery-caption-input {
    width: 100%;
    flex: 1;
  }
}
</style>
