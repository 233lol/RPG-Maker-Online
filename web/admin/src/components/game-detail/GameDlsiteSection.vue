<script setup lang="ts">
import { computed } from "vue";
import type { GameDetail, LocalizedTag } from "../../types";
import { locale, t } from "../../i18n";
import { formatDateTime } from "../../format";
import { gameLocalizedTags, localizedTagName, resolvePageLanguage } from "../../tags";

const props = defineProps<{ detail: GameDetail }>();
const emit = defineEmits<{ (e: "tag-click", key: string): void }>();

const page = computed(() => props.detail.source_page || null);
const resolved = computed(() => resolvePageLanguage(page.value, locale.value));
const content = computed(() => resolved.value?.content || null);
const pageTags = computed<LocalizedTag[]>(() => {
  const tags = page.value?.tags || [];
  if (tags.length) return tags;
  if (props.detail.localized_tags?.length) return props.detail.localized_tags;
  if (props.detail.game.localized_tags?.length) return props.detail.game.localized_tags;
  return gameLocalizedTags(props.detail.game);
});
function dlsiteImageSrc(url: string): string {
  if (props.detail.dlsite_image_mode !== "primary") return url;
  return `/api/v1/games/${props.detail.game.id}/dlsite/image?url=${encodeURIComponent(url)}`;
}
const sections = computed(() => content.value?.sections || []);
const sectionImages = computed(
  () =>
    new Set(
      sections.value.flatMap((section) => [...(section.images || []), ...(section.blocks || []).filter((b) => b.url).map((b) => b.url!)])
    )
);
const images = computed(() => {
  const list = (content.value?.images || []).filter((url) => !sectionImages.value.has(url));
  return list.map((url) => ({ url, src: dlsiteImageSrc(url) }));
});
const infoFields = computed(() => content.value?.info || []);
const availableLanguages = computed(() => Object.keys(page.value?.languages || {}));
</script>

<template>
  <section v-if="content" class="dlsite-page panel">
    <header class="dlsite-head">
      <div class="dlsite-title-wrap">
        <p class="eyebrow">{{ (page?.source || "dlsite").toUpperCase() }}</p>
        <h2>{{ content.title || detail.game.name }}</h2>
      </div>
      <div class="dlsite-head-actions">
        <span v-if="availableLanguages.length" class="dlsite-lang-chip">{{ resolved?.lang }}</span>
        <a v-if="page?.source_url" class="dlsite-link" :href="page.source_url" target="_blank" rel="noopener noreferrer">{{
          t("在 DLsite 查看")
        }}</a>
      </div>
    </header>

    <div v-if="content.developer || content.release_date || page?.fetched_at" class="dlsite-meta">
      <span v-if="content.developer"
        ><em>{{ t("制作厂商") }}</em
        >{{ content.developer }}</span
      >
      <span v-if="content.release_date"
        ><em>{{ t("发行日期") }}</em
        >{{ content.release_date }}</span
      >
      <span v-if="page?.fetched_at"
        ><em>{{ t("获取时间") }}</em
        >{{ formatDateTime(page.fetched_at) }}</span
      >
    </div>

    <div v-if="pageTags.length" class="dlsite-tags">
      <button
        v-for="tag in pageTags"
        :key="tag.key"
        type="button"
        class="tag-pill tag-button"
        :title="t('按标签筛选')"
        @click="emit('tag-click', tag.key)"
      >
        {{ localizedTagName(tag, locale) }}
      </button>
    </div>

    <template v-if="sections.length">
      <article v-for="(section, index) in sections" :key="index" class="dlsite-section">
        <h3 v-if="section.heading">{{ section.heading }}</h3>
        <template v-if="section.blocks?.length">
          <template v-for="(block, blockIndex) in section.blocks" :key="blockIndex">
            <p v-if="block.type === 'text' && block.text" class="dlsite-desc">{{ block.text }}</p>
            <figure v-else-if="block.type === 'image' && block.url" class="dlsite-figure">
              <a :href="block.url" target="_blank" rel="noopener noreferrer">
                <img :src="dlsiteImageSrc(block.url)" :alt="section.heading || content.title || detail.game.name" loading="lazy" />
              </a>
            </figure>
          </template>
        </template>
        <template v-else>
          <div v-if="section.images?.length" class="dlsite-figures">
            <figure v-for="url in section.images" :key="url" class="dlsite-figure">
              <a :href="url" target="_blank" rel="noopener noreferrer">
                <img :src="dlsiteImageSrc(url)" :alt="section.heading || content.title || detail.game.name" loading="lazy" />
              </a>
            </figure>
          </div>
          <p v-if="section.text" class="dlsite-desc">{{ section.text }}</p>
        </template>
        <div v-if="section.links?.length" class="dlsite-links">
          <a v-for="link in section.links" :key="link.url" :href="link.url" target="_blank" rel="noopener noreferrer">{{ link.text }}</a>
        </div>
      </article>
    </template>
    <div v-else-if="content.description" class="dlsite-section">
      <h3>{{ t("作品简介") }}</h3>
      <p class="dlsite-desc">{{ content.description }}</p>
    </div>

    <div v-if="images.length" class="dlsite-section">
      <h3>{{ t("作品图片") }}</h3>
      <div class="dlsite-gallery">
        <a v-for="img in images" :key="img.url" :href="img.url" target="_blank" rel="noopener noreferrer">
          <img :src="img.src" :alt="content.title || detail.game.name" loading="lazy" />
        </a>
      </div>
    </div>

    <div v-if="infoFields.length" class="dlsite-section">
      <h3>{{ t("作品信息") }}</h3>
      <dl class="dlsite-info">
        <div v-for="(field, index) in infoFields" :key="`${field.key}-${index}`" class="dlsite-info-row">
          <dt>{{ field.key }}</dt>
          <dd>{{ field.value }}</dd>
        </div>
      </dl>
    </div>
  </section>
  <section v-else class="dlsite-page panel empty-box">
    <p>{{ t("该游戏还没有可用的来源页面内容。") }}</p>
  </section>
</template>

<style scoped>
.dlsite-page {
  padding: 24px 26px;
  margin-bottom: 18px;
}
.dlsite-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 14px;
  flex-wrap: wrap;
}
.dlsite-title-wrap h2 {
  margin: 4px 0 0;
  color: var(--text-strong);
  font-size: 22px;
  line-height: 1.35;
  word-break: break-word;
}
.dlsite-head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.dlsite-lang-chip {
  display: inline-flex;
  align-items: center;
  padding: 3px 9px;
  border-radius: 99px;
  background: var(--surface-3);
  border: 1px solid var(--line);
  color: var(--muted);
  font-size: 11.5px;
}
.dlsite-link {
  color: var(--accent-2);
  font-size: 13px;
  text-decoration: none;
}
.dlsite-link:hover {
  text-decoration: underline;
}
.dlsite-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 18px;
  margin-top: 12px;
  color: var(--muted);
  font-size: 13px;
  line-height: 1.6;
}
.dlsite-meta em {
  color: var(--faint);
  font-style: normal;
  font-size: 11.5px;
  margin-right: 5px;
}
.dlsite-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 14px;
}
.dlsite-tags .tag-button {
  cursor: pointer;
  font-family: var(--font);
  transition: all 0.15s ease;
}
.dlsite-tags .tag-button:hover {
  color: var(--text);
  border-color: var(--accent-border);
}
.dlsite-section {
  margin-top: 24px;
}
.dlsite-section h3 {
  margin: 0 0 10px;
  color: var(--text-strong);
  font-size: 15px;
  line-height: 1.4;
}
.dlsite-desc {
  margin: 10px 0;
  color: var(--muted);
  font-size: 14px;
  line-height: 1.85;
  white-space: pre-line;
  word-break: break-word;
}
.dlsite-figures {
  display: flex;
  flex-direction: column;
  gap: 14px;
  margin-top: 12px;
}
.dlsite-figure {
  margin: 14px 0;
}
.dlsite-figure a {
  display: block;
  border-radius: 12px;
  overflow: hidden;
  border: 1px solid var(--line);
  background: var(--surface-input);
}
.dlsite-figure img {
  width: 100%;
  height: auto;
  display: block;
}
.dlsite-gallery {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(240px, 1fr));
  gap: 12px;
  align-items: start;
}
.dlsite-gallery a {
  display: block;
  border-radius: 10px;
  overflow: hidden;
  border: 1px solid var(--line);
  background: var(--surface-input);
}
.dlsite-gallery img {
  width: 100%;
  height: auto;
  object-fit: contain;
  display: block;
}
.dlsite-links {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 14px;
  margin-top: 10px;
  font-size: 13px;
}
.dlsite-links a {
  color: var(--accent-2);
  text-decoration: none;
  word-break: break-all;
}
.dlsite-links a:hover {
  text-decoration: underline;
}
.dlsite-info {
  margin: 0;
  border: 1px solid var(--line);
  border-radius: 10px;
  overflow: hidden;
}
.dlsite-info-row {
  display: grid;
  grid-template-columns: minmax(110px, 180px) minmax(0, 1fr);
  gap: 12px;
  padding: 9px 12px;
  border-top: 1px solid var(--line);
  font-size: 13px;
  line-height: 1.6;
}
.dlsite-info-row:first-child {
  border-top: 0;
}
.dlsite-info-row dt {
  color: var(--faint);
  word-break: break-word;
}
.dlsite-info-row dd {
  margin: 0;
  color: var(--muted);
  white-space: pre-line;
  word-break: break-word;
}
@media (max-width: 640px) {
  .dlsite-page {
    padding: 18px 16px;
  }
  .dlsite-info-row {
    grid-template-columns: 1fr;
    gap: 2px;
  }
}
</style>
