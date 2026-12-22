<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { ElMessage, ElMessageBox } from "element-plus";
import { FolderOpened } from "@element-plus/icons-vue";
import { api } from "../../api";
import type { EventItem, GameDetail, User, UserGroup } from "../../types";
import { t } from "../../i18n";
import { formatDateTime } from "../../format";
import { levelLabel } from "../../save_labels";

const props = defineProps<{ id: number; detail: GameDetail }>();
const emit = defineEmits<{ (e: "changed"): void }>();

const importingLocal = ref(false);
const events = ref<EventItem[]>([]);
const eventLevel = ref("all");
const eventsHasMore = ref(false);
const eventsLoading = ref(false);

const compatModules = ref<{ module: string; count: number; last_at: number }[]>([]);
const compatLoading = ref(false);
const compatSaving = ref(false);
const compatDisableCheat = ref(false);
const compatHasEmbeddedCheat = ref(false);

const accessMode = ref<"public" | "restricted">("public");
const accessUserIds = ref<number[]>([]);
const accessGroupIds = ref<number[]>([]);
const accessLoadedMode = ref<"public" | "restricted">("public");
const accessLoadedIds = ref<number[]>([]);
const accessLoadedGroupIds = ref<number[]>([]);
const accessUsers = ref<User[]>([]);
const accessGroups = ref<UserGroup[]>([]);
const accessLoading = ref(false);
const accessSaving = ref(false);
const assignableUsers = computed(() => accessUsers.value.filter((u) => u.role !== "admin"));
const assignableGroups = computed(() => [...accessGroups.value].sort((a, b) => a.name.localeCompare(b.name, "zh-Hans-CN")));
const accessDirty = computed(
  () =>
    accessMode.value !== accessLoadedMode.value ||
    (accessMode.value === "restricted" &&
      (!sameIds(accessUserIds.value, accessLoadedIds.value) || !sameIds(accessGroupIds.value, accessLoadedGroupIds.value)))
);

function normalizeIds(ids: number[]): number[] {
  return [...new Set(ids)].sort((a, b) => a - b);
}

function sameIds(a: number[], b: number[]): boolean {
  const left = normalizeIds(a);
  const right = normalizeIds(b);
  return left.length === right.length && left.every((id, index) => id === right[index]);
}

async function loadAccess() {
  accessLoading.value = true;
  try {
    const [access, userRes, groupRes] = await Promise.all([
      api<{ access_mode: string; user_ids: number[]; group_ids: number[] }>(`/admin/games/${props.id}/access`),
      api<{ users: User[] }>("/admin/users"),
      api<{ groups: UserGroup[] }>("/admin/groups"),
    ]);
    accessUsers.value = userRes.users || [];
    accessGroups.value = groupRes.groups || [];
    const mode = access.access_mode === "restricted" ? "restricted" : "public";
    const eligibleUsers = new Set(assignableUsers.value.map((u) => u.id));
    const eligibleGroups = new Set(accessGroups.value.map((g) => g.id));
    const ids = normalizeIds((access.user_ids || []).filter((id) => eligibleUsers.has(id)));
    const groupIds = normalizeIds((access.group_ids || []).filter((id) => eligibleGroups.has(id)));
    accessMode.value = mode;
    accessUserIds.value = [...ids];
    accessGroupIds.value = [...groupIds];
    accessLoadedMode.value = mode;
    accessLoadedIds.value = [...ids];
    accessLoadedGroupIds.value = [...groupIds];
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取访问权限失败"));
  } finally {
    accessLoading.value = false;
  }
}

async function saveAccess() {
  accessSaving.value = true;
  try {
    const userIds = accessMode.value === "restricted" ? normalizeIds(accessUserIds.value) : [];
    const groupIds = accessMode.value === "restricted" ? normalizeIds(accessGroupIds.value) : [];
    const res = await api<{ access_mode: string; user_ids: number[]; group_ids: number[] }>(`/admin/games/${props.id}/access`, {
      method: "PUT",
      body: { access_mode: accessMode.value, user_ids: userIds, group_ids: groupIds },
    });
    const mode = res.access_mode === "restricted" ? "restricted" : "public";
    const eligibleUsers = new Set(assignableUsers.value.map((u) => u.id));
    const eligibleGroups = new Set(accessGroups.value.map((g) => g.id));
    const ids = normalizeIds((res.user_ids || []).filter((id) => eligibleUsers.has(id)));
    const nextGroupIds = normalizeIds((res.group_ids || []).filter((id) => eligibleGroups.has(id)));
    accessMode.value = mode;
    accessUserIds.value = [...ids];
    accessGroupIds.value = [...nextGroupIds];
    accessLoadedMode.value = mode;
    accessLoadedIds.value = [...ids];
    accessLoadedGroupIds.value = [...nextGroupIds];
    ElMessage.success(t("访问权限已更新"));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存访问权限失败"));
  } finally {
    accessSaving.value = false;
  }
}

async function importLocalSaves() {
  try {
    await ElMessageBox.confirm(
      t(
        "将读取原始游戏目录下 save 文件夹中的存档文件，并导入 / 覆盖到当前管理员账号的云端存档。原目录中的文件只会被读取，不会被修改或删除；被覆盖的云端存档仍保留在历史版本中。"
      ),
      t("导入原目录存档"),
      { type: "warning", confirmButtonText: t("开始导入"), cancelButtonText: t("取消") }
    );
  } catch {
    return;
  }
  importingLocal.value = true;
  try {
    const res = await api<{ source_dir: string; imported: string[]; unchanged: string[]; skipped: { name: string; reason: string }[] }>(
      `/admin/games/${props.id}/import-local-saves`,
      { method: "POST" }
    );
    const parts = [t("新导入 {n} 个", { n: res.imported.length }), t("未变化 {n} 个", { n: res.unchanged.length })];
    if (res.skipped.length) parts.push(t("跳过 {n} 个", { n: res.skipped.length }));
    ElMessage.success(t("原目录存档处理完成：{summary}", { summary: parts.join(t("，")) }));
    emit("changed");
  } catch (e: any) {
    ElMessage.error(e?.message || t("导入原目录存档失败"));
  } finally {
    importingLocal.value = false;
  }
}

async function loadCompat() {
  compatLoading.value = true;
  try {
    const res = await api<{
      missing_modules: { module: string; count: number; last_at: number }[];
      runtime_config: { disable_cheat?: boolean };
      has_embedded_cheat?: boolean;
    }>(`/admin/games/${props.id}/compat`);
    compatModules.value = res.missing_modules || [];
    compatDisableCheat.value = !!res.runtime_config?.disable_cheat;
    compatHasEmbeddedCheat.value = !!res.has_embedded_cheat;
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取兼容性诊断失败"));
  } finally {
    compatLoading.value = false;
  }
}

async function saveCompatConfig() {
  compatSaving.value = true;
  try {
    await api(`/admin/games/${props.id}/compat`, {
      method: "PATCH",
      body: { disable_cheat: compatDisableCheat.value },
    });
    ElMessage.success(t("运行配置已保存"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存失败"));
  } finally {
    compatSaving.value = false;
  }
}

async function loadEvents(more = false) {
  eventsLoading.value = true;
  try {
    const level = eventLevel.value;
    const params = new URLSearchParams({ limit: "20" });
    if (level !== "all") params.set("level", level);
    if (more && events.value.length) params.set("before_id", String(events.value[events.value.length - 1].id));
    const res = await api<{ events: EventItem[] }>(`/admin/games/${props.id}/events?${params.toString()}`);
    const list = res.events || [];
    if (more) events.value = [...events.value, ...list];
    else events.value = list;
    eventsHasMore.value = list.length >= 20;
  } catch (e: any) {
    ElMessage.error(e?.message || t("读取运行诊断失败"));
  } finally {
    eventsLoading.value = false;
  }
}

async function clearEvents() {
  try {
    await ElMessageBox.confirm(t("确定清空这个游戏的全部运行诊断记录吗？"), t("清空运行诊断"), {
      type: "warning",
      confirmButtonText: t("清空"),
      cancelButtonText: t("取消"),
    });
  } catch {
    return;
  }
  try {
    await api(`/admin/games/${props.id}/events`, { method: "DELETE" });
    events.value = [];
    eventsHasMore.value = false;
    ElMessage.success(t("运行诊断已清空"));
  } catch (e: any) {
    ElMessage.error(e?.message || t("清空失败"));
  }
}

watch(
  () => props.detail,
  (d) => {
    if (!d.is_admin) return;
    events.value = d.events || [];
    eventsHasMore.value = (d.events?.length || 0) >= 20;
    eventLevel.value = "all";
    void loadCompat();
    void loadAccess();
  },
  { immediate: true }
);
</script>

<template>
  <section v-if="detail.is_admin" class="panel admin-panel">
    <div class="section-head compact">
      <div>
        <h2>{{ t("管理员信息") }}</h2>
        <p>{{ t("游戏以只读方式原地挂载，下面的目录中的任何文件都不会被修改。") }}</p>
      </div>
      <div class="section-actions">
        <el-button type="primary" plain :loading="importingLocal" :disabled="detail.root_exists === false" @click="importLocalSaves">
          <el-icon><FolderOpened /></el-icon>
          <span>{{ t("导入原目录存档") }}</span>
        </el-button>
      </div>
    </div>
    <dl class="kv">
      <div>
        <dt>{{ t("原始目录") }}</dt>
        <dd class="mono">{{ detail.game.root_path }}</dd>
      </div>
      <div>
        <dt>{{ t("Web 根目录") }}</dt>
        <dd class="mono">{{ detail.game.web_root }}/</dd>
      </div>
      <div>
        <dt>{{ t("游戏 Key") }}</dt>
        <dd class="mono">{{ detail.game.key }}</dd>
      </div>
      <div>
        <dt>{{ t("单文件上限") }}</dt>
        <dd>{{ Math.round(detail.max_save_bytes / 1024 / 1024) }} MB</dd>
      </div>
    </dl>
    <div class="access-card">
      <div class="access-head">
        <div>
          <h3 class="access-title">{{ t("访问权限") }}</h3>
          <p class="access-sub">
            {{ t("控制哪些玩家或用户分组可以在游戏库看到并启动这个游戏；玩家直接授权或属于任一授权分组即可访问，管理员始终可见。") }}
          </p>
        </div>
        <el-radio-group v-model="accessMode" size="small" :disabled="accessLoading || accessSaving">
          <el-radio-button value="public">{{ t("所有玩家") }}</el-radio-button>
          <el-radio-button value="restricted">{{ t("指定玩家") }}</el-radio-button>
        </el-radio-group>
      </div>
      <div v-if="accessMode === 'restricted'" class="access-body">
        <el-select
          v-model="accessUserIds"
          multiple
          filterable
          collapse-tags
          collapse-tags-tooltip
          :loading="accessLoading"
          :placeholder="t('选择可访问的玩家')"
          style="flex: 1; min-width: 220px"
        >
          <el-option
            v-for="u in assignableUsers"
            :key="u.id"
            :label="`${u.username}${u.disabled ? ' · ' + t('已禁用') : ''}`"
            :value="u.id"
          />
        </el-select>
        <el-select
          v-model="accessGroupIds"
          multiple
          filterable
          collapse-tags
          collapse-tags-tooltip
          :loading="accessLoading"
          :placeholder="t('选择可访问的分组')"
          style="flex: 1; min-width: 220px"
        >
          <el-option
            v-for="g in assignableGroups"
            :key="g.id"
            :label="`${g.name}（${t('{n} 人', { n: g.member_ids.length })}）`"
            :value="g.id"
          />
        </el-select>
        <router-link to="/admin/groups" target="_blank" class="access-manage-link">{{ t("管理分组") }}</router-link>
      </div>
      <p v-else class="access-sub access-public-note">{{ t("当前所有玩家都可以看到并游玩该游戏。") }}</p>
      <div class="access-foot">
        <span class="access-hint">{{ t("修改后该游戏正在进行的运行会话会失效，需要重新从游戏库启动。") }}</span>
        <el-button type="primary" size="small" plain :loading="accessSaving" :disabled="!accessDirty || accessLoading" @click="saveAccess">
          {{ t("保存访问权限") }}
        </el-button>
      </div>
    </div>
    <div class="compat-card">
      <div class="compat-head">
        <div>
          <h3 class="events-title">{{ t("兼容性诊断") }}</h3>
          <p class="compat-sub">{{ t("汇总游戏内插件请求但运行时尚未实现的 Node 模块；出现较多时说明该游戏插件可能需要额外兼容。") }}</p>
        </div>
        <el-button size="small" :loading="compatLoading" @click="loadCompat">{{ t("刷新") }}</el-button>
      </div>
      <div v-if="compatModules.length" class="compat-mods">
        <el-tag v-for="m in compatModules" :key="m.module" type="warning" effect="plain"> {{ m.module }} × {{ m.count }} </el-tag>
      </div>
      <div v-else class="compat-ok">{{ t("暂未发现缺失模块") }}</div>
      <div v-if="compatHasEmbeddedCheat" class="compat-toggle">
        <el-checkbox v-model="compatDisableCheat">{{ t("为此游戏禁用内置作弊 UI") }}</el-checkbox>
        <el-button size="small" type="primary" plain :loading="compatSaving" @click="saveCompatConfig">{{ t("保存运行配置") }}</el-button>
      </div>
    </div>
    <div class="events-head">
      <h3 class="events-title">{{ t("最近运行诊断") }}</h3>
      <div class="events-tools">
        <el-select v-model="eventLevel" size="small" style="width: 120px" @change="loadEvents(false)">
          <el-option :label="t('全部级别')" value="all" />
          <el-option :label="t('错误')" value="error" />
          <el-option :label="t('警告')" value="warn" />
          <el-option :label="t('信息')" value="info" />
        </el-select>
        <el-button size="small" :loading="eventsLoading" @click="loadEvents(false)">{{ t("刷新") }}</el-button>
        <el-button size="small" type="danger" plain :disabled="!events.length || eventsLoading" @click="clearEvents">{{
          t("清空")
        }}</el-button>
      </div>
    </div>
    <div v-if="events.length" class="event-list">
      <div v-for="ev in events" :key="ev.id" class="event-row" :class="ev.level">
        <span class="event-level">{{ levelLabel(ev.level) }}</span>
        <span class="event-msg">{{ ev.message }}</span>
        <span class="event-time">{{ formatDateTime(ev.created_at) }}</span>
      </div>
    </div>
    <div v-else class="events-empty">{{ t("暂无运行诊断记录") }}</div>
    <div v-if="eventsHasMore" class="events-more">
      <el-button size="small" :loading="eventsLoading" @click="loadEvents(true)">{{ t("加载更多") }}</el-button>
    </div>
  </section>
</template>

<style scoped>
.admin-panel {
  padding: 22px 24px 24px;
  margin-bottom: 18px;
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.section-head h2 {
  margin: 0;
  font-size: 18px;
  letter-spacing: 0.2px;
}
.section-head p {
  margin: 6px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  line-height: 1.6;
}
.section-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.kv {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px 22px;
  margin: 0;
}
.kv > div {
  min-width: 0;
}
.kv dt {
  color: var(--faint);
  font-size: 11.5px;
  margin-bottom: 4px;
}
.kv dd {
  margin: 0;
  color: var(--text);
  font-size: 13px;
  word-break: break-all;
  line-height: 1.55;
}
.events-title {
  margin: 20px 0 9px;
  font-size: 14px;
  color: var(--muted);
  font-weight: 600;
}
.access-card {
  margin-top: 16px;
  padding: 14px 16px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: rgba(255, 255, 255, 0.025);
}
.access-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.access-title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--muted);
}
.access-sub {
  margin: 4px 0 0;
  color: var(--faint);
  font-size: 12px;
  line-height: 1.55;
}
.access-body {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  margin-top: 12px;
}
.access-public-note {
  margin-top: 10px;
}
.access-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  margin-top: 12px;
}
.access-hint {
  color: var(--faint);
  font-size: 11.5px;
  line-height: 1.5;
}
.access-manage-link {
  color: var(--accent);
  font-size: 12px;
  font-weight: 600;
  white-space: nowrap;
}
.access-manage-link:hover {
  text-decoration: underline;
}
.compat-card {
  margin-top: 16px;
  padding: 14px 16px;
  border-radius: 12px;
  border: 1px solid var(--line);
  background: rgba(255, 255, 255, 0.025);
}
.compat-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
}
.compat-sub {
  margin: 4px 0 8px;
  color: var(--faint);
  font-size: 12px;
  line-height: 1.55;
}
.compat-mods {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin: 8px 0;
}
.compat-ok {
  color: var(--faint);
  font-size: 12.5px;
  margin: 6px 0;
}
.compat-toggle {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 8px;
}
.events-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 20px;
  margin-bottom: 9px;
}
.events-head .events-title {
  margin: 0;
}
.events-tools {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.events-empty {
  padding: 14px 10px;
  color: var(--muted);
  font-size: 12.5px;
}
.events-more {
  display: flex;
  justify-content: center;
  margin-top: 10px;
}
.event-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 230px;
  overflow: auto;
}
.event-row {
  display: grid;
  grid-template-columns: 46px 1fr auto;
  gap: 9px;
  align-items: start;
  padding: 8px 10px;
  border-radius: 9px;
  background: rgba(255, 255, 255, 0.03);
  font-size: 12px;
  line-height: 1.55;
}
.event-level {
  font-weight: 700;
  color: #ffb3ba;
}
.event-row.warn .event-level {
  color: #ffd18a;
}
.event-row.info .event-level {
  color: #9fb0ff;
}
.event-msg {
  color: #ccd1e3;
  word-break: break-word;
}
.event-time {
  color: var(--faint);
  white-space: nowrap;
  font-size: 11px;
}
@media (max-width: 700px) {
  .admin-panel {
    padding: 18px 16px;
  }
  .kv {
    grid-template-columns: 1fr;
  }
  .event-row {
    grid-template-columns: 42px 1fr;
  }
  .event-time {
    display: none;
  }
}
</style>
