<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRouter } from "vue-router";
import {
  Refresh,
  User,
  Setting,
  Files,
  Star,
  Camera,
  Monitor,
  Download,
  Coin,
  VideoPlay,
  Warning,
  Bell,
  Document,
} from "@element-plus/icons-vue";
import { api } from "../api";
import { ElMessage } from "element-plus";
import type { AdminOverview } from "../types";
import { t } from "../i18n";
import { formatBytes, formatDateTime, formatDuration } from "../format";
import { auditActionLabel, auditActionType } from "../labels";

const router = useRouter();
const overview = ref<AdminOverview | null>(null);
const loading = ref(true);
const verifying = ref(false);
const error = ref("");
const healthProblemNames = computed(() => {
  const problems = overview.value?.health?.problems || [];
  const names = problems.slice(0, 3).map((p) => p.name);
  if (problems.length > names.length) names.push(t("等 {n} 个", { n: problems.length }));
  return names.join("、");
});

async function load(silent = false) {
  if (!silent) loading.value = true;
  error.value = "";
  try {
    overview.value = await api<AdminOverview>("/admin/overview");
  } catch (e: any) {
    error.value = e?.message || t("读取管理概览失败");
  } finally {
    loading.value = false;
  }
}

onMounted(() => void load());

function downloadBackup() {
  window.location.href = "/api/v1/admin/backup";
}

async function verifyBackup() {
  verifying.value = true;
  try {
    const res = await api<{ ok: boolean; error?: string }>("/admin/backup/verify", { method: "POST" });
    if (res.ok) ElMessage.success(t("备份校验通过"));
    else ElMessage.warning(t("备份校验失败：{error}", { error: res.error || "" }));
    await load(true);
  } catch (e: any) {
    ElMessage.error(e?.message || t("校验备份失败"));
  } finally {
    verifying.value = false;
  }
}
</script>

<template>
  <div class="page overview-page">
    <div class="page-head">
      <div>
        <p class="eyebrow">ADMIN · OVERVIEW</p>
        <h1>{{ t("管理概览") }}</h1>
        <p class="sub">{{ t("集中查看玩家、游戏、云端存档、评价与运行会话的整体状态，并快速进入常用管理页面。") }}</p>
      </div>
      <div class="head-actions">
        <el-button :loading="loading" circle :title="t('刷新')" :aria-label="t('刷新')" @click="load()">
          <el-icon><Refresh /></el-icon>
        </el-button>
        <el-button @click="router.push('/admin/games')">
          <el-icon><Setting /></el-icon>
          <span>{{ t("游戏管理") }}</span>
        </el-button>
        <el-button @click="router.push('/admin/announcements')">
          <el-icon><Bell /></el-icon>
          <span>{{ t("公告管理") }}</span>
        </el-button>
        <el-button type="primary" plain @click="downloadBackup">
          <el-icon><Download /></el-icon>
          <span>{{ t("下载数据库备份") }}</span>
        </el-button>
      </div>
    </div>

    <div v-if="error && overview" class="panel state-box state-error compact" role="alert">
      <span class="state-desc">{{ error }}</span>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-if="error && !overview" class="panel state-box state-error" role="alert">
      <span class="state-icon"
        ><el-icon><Warning /></el-icon
      ></span>
      <div class="state-title">{{ t("读取管理概览失败") }}</div>
      <p class="state-desc">{{ error }}</p>
      <div class="state-actions">
        <el-button type="primary" @click="load()">{{ t("重试") }}</el-button>
      </div>
    </div>

    <div v-else-if="loading && !overview" class="panel state-box">
      <el-icon class="is-loading" :size="26"><Refresh /></el-icon>
      <div class="muted">{{ t("正在读取…") }}</div>
    </div>

    <template v-else-if="overview">
      <section class="stat-grid">
        <div class="panel stat-card">
          <span class="stat-icon"
            ><el-icon><User /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ overview.users }}</div>
            <div class="stat-label">{{ t("用户总数") }}</div>
            <div class="stat-meta">{{ t("管理员 {a} · 已禁用 {d}", { a: overview.admins, d: overview.disabled_users }) }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon green"
            ><el-icon><Setting /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ overview.games }}</div>
            <div class="stat-label">{{ t("已登记游戏") }}</div>
            <div class="stat-meta">{{ t("启用中 {n} 个", { n: overview.enabled_games }) }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon purple"
            ><el-icon><Files /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ overview.save_files }}</div>
            <div class="stat-label">{{ t("云端存档文件") }}</div>
            <div class="stat-meta">{{ formatBytes(overview.save_bytes) }} · {{ t("历史版本 {n}", { n: overview.revisions }) }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon amber"
            ><el-icon><Star /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ overview.reviews }}</div>
            <div class="stat-label">{{ t("玩家评价") }}</div>
            <div class="stat-meta">
              {{ overview.rating_avg > 0 ? t("平均 {n} 星", { n: overview.rating_avg.toFixed(1) }) : t("暂无评分") }}
            </div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon"
            ><el-icon><Camera /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ overview.snapshots }}</div>
            <div class="stat-label">{{ t("存档快照") }}</div>
            <div class="stat-meta">{{ t("独立于历史版本保留") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon green"
            ><el-icon><Monitor /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value">{{ overview.active_sessions }}</div>
            <div class="stat-label">{{ t("活跃管理会话") }}</div>
            <div class="stat-meta">{{ t("正在运行的游戏会话 {n}", { n: overview.active_runtime_sessions }) }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon purple"
            ><el-icon><Coin /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value small">{{ formatDuration(overview.playtime_seconds) }}</div>
            <div class="stat-label">{{ t("全站累计游玩时长") }}</div>
            <div class="stat-meta">{{ t("按 30 秒心跳累计") }}</div>
          </div>
        </div>
        <div class="panel stat-card">
          <span class="stat-icon amber"
            ><el-icon><Document /></el-icon
          ></span>
          <div class="stat-body">
            <div class="stat-value small">{{ formatBytes(overview.db_bytes) }}</div>
            <div class="stat-label">{{ t("数据库占用") }}</div>
            <div class="stat-meta">{{ t("去重内容 {c} 份 · {b}", { c: overview.blob_count, b: formatBytes(overview.blob_bytes) }) }}</div>
            <div v-if="overview.disk?.checked" class="stat-meta">
              {{ t("数据目录剩余 {free}", { free: formatBytes(overview.disk.free_bytes) }) }}
            </div>
          </div>
        </div>
      </section>

      <div
        v-if="overview.error_events > 0 || overview.active_announcements > 0 || overview.disk?.low || (overview.health?.failed || 0) > 0"
        class="notice-row"
      >
        <router-link v-if="(overview.health?.failed || 0) > 0" to="/admin/games" class="notice-item danger">
          <el-icon><Warning /></el-icon>
          <span>{{ t("健康检查发现 {n} 个异常游戏：{names}", { n: overview.health?.failed || 0, names: healthProblemNames }) }}</span>
        </router-link>
        <div v-if="overview.disk?.low" class="notice-item danger">
          <el-icon><Warning /></el-icon>
          <span>{{
            t("数据目录磁盘空间不足：剩余 {free}，保护阈值 {min}。新的存档写入、导入与上传将被拒绝，请尽快清理空间。", {
              free: formatBytes(overview.disk.free_bytes),
              min: formatBytes(overview.disk.min_free_bytes),
            })
          }}</span>
        </div>
        <router-link v-if="overview.error_events > 0" to="/admin/games" class="notice-item danger">
          <el-icon><Warning /></el-icon>
          <span>{{ t("运行诊断中有 {n} 条错误记录，前往游戏详情查看。", { n: overview.error_events }) }}</span>
        </router-link>
        <router-link v-if="overview.active_announcements > 0" to="/admin/announcements" class="notice-item">
          <el-icon><Bell /></el-icon>
          <span>{{ t("当前有 {n} 条生效中的玩家公告。", { n: overview.active_announcements }) }}</span>
        </router-link>
      </div>

      <section
        v-if="overview.backup"
        class="panel backup-card"
        :class="{ warn: overview.backup.stale || overview.backup.last_backup_error || overview.backup.offsite_last_error }"
      >
        <div class="backup-head">
          <div>
            <h2>{{ t("数据库备份") }}</h2>
            <p v-if="overview.backup.last_backup_at">
              {{
                t("上次自动备份：{time} · {size}", {
                  time: formatDateTime(overview.backup.last_backup_at),
                  size: formatBytes(overview.backup.last_backup_bytes || 0),
                })
              }}<template v-if="overview.backup.last_backup_file"> · {{ overview.backup.last_backup_file }}</template>
            </p>
            <p v-else>{{ t("尚未生成自动备份。") }}</p>
          </div>
          <div class="backup-tags">
            <span v-if="overview.backup.encryption_enabled" class="backup-tag ok">{{ t("备份加密已启用") }}</span>
            <span v-else class="backup-tag">{{ t("备份未加密") }}</span>
            <span
              v-if="overview.backup.offsite_enabled"
              class="backup-tag"
              :class="{ ok: !!overview.backup.offsite_last_at && !overview.backup.offsite_last_error }"
              >{{ t("异地 S3：{bucket}", { bucket: overview.backup.offsite_bucket || "" }) }}</span
            >
          </div>
        </div>
        <p v-if="overview.backup.stale" class="backup-warn">
          {{ t("自动备份已过期或尚未成功，请检查 -backup-hours、备份目录权限和备份任务日志。") }}
        </p>
        <p v-if="overview.backup.last_backup_error" class="backup-warn">
          {{ t("最近备份失败：{error}", { error: overview.backup.last_backup_error }) }}
        </p>
        <p v-if="overview.backup.offsite_last_error" class="backup-warn">
          {{ t("最近异地备份上传失败：{error}", { error: overview.backup.offsite_last_error }) }}
        </p>
        <div class="verify-row">
          <div>
            <p v-if="overview.backup.last_verified_at && overview.backup.last_verify_ok" class="backup-ok">
              {{
                t("最近恢复演练通过：{time} · {file}（{users} 个用户 / {games} 个游戏）", {
                  time: formatDateTime(overview.backup.last_verified_at),
                  file: overview.backup.last_verify_file || "-",
                  users: overview.backup.last_verify_users || 0,
                  games: overview.backup.last_verify_games || 0,
                })
              }}
            </p>
            <p v-else-if="overview.backup.last_verified_at" class="backup-warn">
              {{
                t("最近恢复演练失败：{time} · {file}（{error}）", {
                  time: formatDateTime(overview.backup.last_verified_at),
                  file: overview.backup.last_verify_file || "-",
                  error: overview.backup.last_verify_error || "",
                })
              }}
            </p>
            <p v-else class="backup-sub">{{ t("尚未执行备份校验与恢复演练。") }}</p>
          </div>
          <el-button size="small" :loading="verifying" @click="verifyBackup">{{ t("校验最近备份") }}</el-button>
        </div>
      </section>

      <section class="panel capacity-card">
        <div class="section-head">
          <div>
            <h2>{{ t("存储容量构成") }}</h2>
            <p>{{ t("逻辑字节按引用统计；去重内容块只计实际存储的一份。") }}</p>
          </div>
        </div>
        <div class="capacity-grid">
          <div>
            <span>{{ t("有效存档") }}</span>
            <strong>{{ formatBytes(overview.save_bytes) }}</strong>
            <small>{{ t("{n} 个文件", { n: overview.save_files }) }}</small>
          </div>
          <div>
            <span>{{ t("历史版本") }}</span>
            <strong>{{ formatBytes(overview.revision_bytes) }}</strong>
            <small>{{ t("{n} 个版本", { n: overview.revisions }) }}</small>
          </div>
          <div>
            <span>{{ t("存档快照") }}</span>
            <strong>{{ formatBytes(overview.snapshot_bytes) }}</strong>
            <small>{{ t("{n} 个快照", { n: overview.snapshots }) }}</small>
          </div>
          <div>
            <span>{{ t("插件存储") }}</span>
            <strong>{{ formatBytes(overview.plugin_bytes) }}</strong>
            <small>{{ t("键值同步数据") }}</small>
          </div>
          <div>
            <span>{{ t("去重内容块") }}</span>
            <strong>{{ formatBytes(overview.blob_bytes) }}</strong>
            <small>{{ t("{n} 份内容", { n: overview.blob_count }) }}</small>
          </div>
        </div>
      </section>

      <section v-if="overview.cache" class="panel capacity-card cache-card">
        <div class="section-head">
          <div>
            <h2>{{ t("运行期缓存") }}</h2>
            <p>{{ t("缓存命中与占用（进程内，重启后清空）。") }}</p>
          </div>
        </div>
        <div class="capacity-grid">
          <div>
            <span>{{ t("存档摘要") }}</span>
            <strong>{{ t("命中 {h} / 未命中 {m}", { h: overview.cache.summary.hits, m: overview.cache.summary.misses }) }}</strong>
            <small>{{ formatBytes(overview.cache.summary.bytes) }} · {{ overview.cache.summary.entries }} {{ t("项") }}</small>
          </div>
          <div>
            <span>{{ t("启动数据") }}</span>
            <strong>{{ t("命中 {h} / 未命中 {m}", { h: overview.cache.boot.hits, m: overview.cache.boot.misses }) }}</strong>
            <small>{{ formatBytes(overview.cache.boot.bytes) }} · {{ overview.cache.boot.entries }} {{ t("项") }}</small>
          </div>
          <template v-if="overview.cache.pack">
            <div>
              <span>{{ t("Pack 索引") }}</span>
              <strong>{{
                t("命中 {h} / 未命中 {m}", { h: overview.cache.pack.indexes.hits, m: overview.cache.pack.indexes.misses })
              }}</strong>
              <small>{{ overview.cache.pack.indexes.entries }} {{ t("项") }}</small>
            </div>
            <div>
              <span>{{ t("Pack 解码文件") }}</span>
              <strong>{{ t("命中 {h} / 未命中 {m}", { h: overview.cache.pack.files.hits, m: overview.cache.pack.files.misses }) }}</strong>
              <small>{{ formatBytes(overview.cache.pack.files.bytes) }}</small>
            </div>
            <div>
              <span>{{ t("Pack 预读块") }}</span>
              <strong>{{
                t("命中 {h} / 未命中 {m}", { h: overview.cache.pack.blocks.hits, m: overview.cache.pack.blocks.misses })
              }}</strong>
              <small>{{ formatBytes(overview.cache.pack.blocks.bytes) }}</small>
            </div>
            <div>
              <span>{{ t("Pack 跳过判定") }}</span>
              <strong>{{ overview.cache.pack.block_skip.entries }} {{ t("项") }}</strong>
              <small>{{ t("解码器池 {n} 个", { n: overview.cache.pack.decoders }) }}</small>
            </div>
          </template>
        </div>
      </section>

      <section v-if="overview.remote_nodes?.length" class="panel table-panel remote-nodes-card">
        <div class="section-head">
          <div>
            <h2>{{ t("远程存储节点") }}</h2>
            <p>{{ t("节点在线状态、延迟与打包缓存占用。") }}</p>
          </div>
        </div>
        <el-table :data="overview.remote_nodes" style="width: 100%" size="small">
          <el-table-column :label="t('名称')" min-width="140">
            <template #default="{ row }">
              <strong>{{ row.name }}</strong>
              <div v-if="row.last_error && !row.online" class="node-error">{{ row.last_error }}</div>
            </template>
          </el-table-column>
          <el-table-column prop="node_id" :label="t('节点 ID')" min-width="120" />
          <el-table-column :label="t('状态')" width="96">
            <template #default="{ row }">
              <el-tag :type="!row.enabled ? 'info' : row.online ? 'success' : 'danger'" size="small" effect="plain">
                {{ !row.enabled ? t("已停用") : row.online ? t("在线") : t("离线") }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column :label="t('延迟')" width="90">
            <template #default="{ row }">{{ row.latency_ms ? row.latency_ms.toFixed(1) + " ms" : "—" }}</template>
          </el-table-column>
          <el-table-column :label="t('打包缓存')" min-width="170">
            <template #default="{ row }">
              <template v-if="row.cache_max_bytes">
                {{ formatBytes(row.cache_bytes || 0) }} / {{ formatBytes(row.cache_max_bytes) }}
                <small class="node-cache-files">{{ t("{n} 个文件", { n: row.cache_files || 0 }) }}</small>
              </template>
              <template v-else>—</template>
            </template>
          </el-table-column>
          <el-table-column :label="t('模式')" width="130">
            <template #default="{ row }">
              {{ row.connect_mode || "auto" }} / {{ row.pack_mode || "auto" }}
            </template>
          </el-table-column>
        </el-table>
      </section>

      <div class="overview-grid">
        <section class="panel table-panel">
          <div class="section-head">
            <div>
              <h2>{{ t("游戏游玩排行") }}</h2>
              <p>{{ t("按全站累计游玩时长排序，最多显示前 5 个游戏。") }}</p>
            </div>
            <el-button size="small" @click="load(true)">
              <el-icon><Refresh /></el-icon>
              {{ t("刷新") }}
            </el-button>
          </div>
          <el-table v-if="overview.top_games.length" :data="overview.top_games" style="width: 100%">
            <el-table-column :label="t('游戏')" min-width="180">
              <template #default="{ row }">
                <router-link :to="`/games/${row.game_id}`" class="game-link">
                  <el-icon><VideoPlay /></el-icon>
                  {{ row.name }}
                </router-link>
              </template>
            </el-table-column>
            <el-table-column :label="t('引擎')" width="78">
              <template #default="{ row }"
                ><span class="engine-pill" :class="row.engine">{{ row.engine.toUpperCase() }}</span></template
              >
            </el-table-column>
            <el-table-column :label="t('累计游玩时长')" width="126">
              <template #default="{ row }">{{ formatDuration(row.playtime_seconds) }}</template>
            </el-table-column>
            <el-table-column :label="t('启动次数')" width="88">
              <template #default="{ row }">{{ row.play_count }}</template>
            </el-table-column>
          </el-table>
          <div v-else class="empty-inline">{{ t("还没有游戏游玩记录。") }}</div>
        </section>

        <section class="panel table-panel">
          <div class="section-head">
            <div>
              <h2>{{ t("最近管理操作") }}</h2>
              <p>{{ t("来自审计日志的最新 8 条记录。") }}</p>
            </div>
            <el-button size="small" @click="router.push('/admin/audit')">{{ t("全部日志") }}</el-button>
          </div>
          <div v-if="overview.recent_audit.length" class="audit-list">
            <div v-for="log in overview.recent_audit" :key="log.id" class="audit-row">
              <div class="audit-row-head">
                <el-tag :type="auditActionType(log.action)" size="small" effect="plain">{{ t(auditActionLabel(log.action)) }}</el-tag>
                <span class="audit-user">{{ log.username || "—" }}</span>
                <span class="audit-time">{{ formatDateTime(log.created_at) }}</span>
              </div>
              <div v-if="log.detail" class="audit-detail">{{ log.detail }}</div>
            </div>
          </div>
          <div v-else class="empty-inline">{{ t("暂无审计记录") }}</div>
        </section>
      </div>
    </template>
  </div>
</template>

<style scoped>
.head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.error-panel {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 16px 20px;
  color: var(--danger-text);
}
.stat-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 14px;
  margin-bottom: 16px;
}
.stat-card {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 17px;
  min-width: 0;
}
.stat-icon {
  width: 40px;
  height: 40px;
  border-radius: 12px;
  display: grid;
  place-items: center;
  font-size: 19px;
  color: var(--tag-text);
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
  flex: none;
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
  font-size: 22px;
  font-weight: 700;
  color: var(--text);
  line-height: 1.25;
  font-variant-numeric: tabular-nums;
}
.stat-value.small {
  font-size: 17px;
  line-height: 1.6;
  overflow-wrap: anywhere;
}
.stat-label {
  margin-top: 3px;
  color: var(--muted);
  font-size: 12.5px;
}
.stat-meta {
  margin-top: 4px;
  color: var(--faint);
  font-size: 11.5px;
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.notice-row {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-bottom: 16px;
}
.notice-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 14px;
  border-radius: 12px;
  border: 1px solid var(--accent-border);
  background: var(--accent-tint);
  color: var(--tag-text);
  font-size: 12.5px;
  text-decoration: none;
  transition: background 0.15s ease;
}
.notice-item:hover {
  background: var(--accent-soft-strong);
}
.notice-item.danger {
  border-color: var(--danger-border);
  background: var(--danger-soft);
  color: var(--danger-text);
}
.overview-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.1fr) minmax(0, 0.9fr);
  gap: 16px;
  align-items: start;
}
.table-panel {
  padding: 18px 20px;
}
.section-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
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
.game-link {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: var(--tag-text);
}
.engine-pill {
  display: inline-block;
  padding: 2px 7px;
  border-radius: 6px;
  font-size: 11px;
  font-weight: 700;
  background: var(--accent-soft);
  color: var(--tag-text);
}
.engine-pill.mz {
  background: var(--success-soft);
  color: var(--success-text);
}
.audit-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.audit-row {
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: 11px;
  background: var(--surface-sunken);
}
.audit-row-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.audit-user {
  color: var(--text);
  font-size: 12px;
  font-weight: 600;
}
.audit-time {
  margin-left: auto;
  color: var(--faint);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.audit-detail {
  margin-top: 6px;
  color: var(--muted);
  font-size: 12px;
  line-height: 1.55;
  overflow-wrap: anywhere;
}
.capacity-card {
  padding: 16px 20px;
  margin-bottom: 16px;
}
.capacity-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 10px;
}
.capacity-grid > div {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 10px 12px;
  border-radius: 11px;
  border: 1px solid var(--line);
  background: var(--surface-1);
  min-width: 0;
}
.capacity-grid span {
  color: var(--muted);
  font-size: 12px;
}
.capacity-grid strong {
  font-size: 16px;
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}
.capacity-grid small {
  color: var(--faint);
  font-size: 11.5px;
}
@media (max-width: 1080px) {
  .capacity-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
@media (max-width: 560px) {
  .capacity-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
.backup-card {
  padding: 16px 20px;
  margin-bottom: 16px;
}
.backup-card.warn {
  border-color: var(--warn-border);
  background: var(--warn-soft);
}
.backup-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.backup-head h2 {
  margin: 0;
  font-size: 15px;
}
.backup-head p {
  margin: 5px 0 0;
  color: var(--muted);
  font-size: 12.5px;
  overflow-wrap: anywhere;
}
.backup-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.backup-tag {
  padding: 3px 9px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: var(--surface-2);
  color: var(--muted);
  font-size: 11.5px;
}
.backup-tag.ok {
  border-color: var(--success-border);
  background: var(--success-soft);
  color: var(--success-text);
}
.verify-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px solid var(--line);
}
.verify-row p {
  margin: 0;
  font-size: 12.5px;
}
.backup-ok {
  color: var(--success-text);
}
.backup-sub {
  color: var(--muted);
}
.backup-warn {
  margin: 9px 0 0;
  color: var(--warn-text);
  font-size: 12.5px;
  overflow-wrap: anywhere;
}
.empty-inline {
  padding: 26px 0;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
}
@media (max-width: 1080px) {
  .stat-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .overview-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
@media (max-width: 560px) {
  .stat-grid {
    grid-template-columns: minmax(0, 1fr);
  }
  .stat-card {
    align-items: center;
  }
}

.remote-nodes-card {
  margin-bottom: 18px;
}
.node-error {
  margin-top: 2px;
  color: var(--danger-text);
  font-size: 11.5px;
  word-break: break-word;
}
.node-cache-files {
  display: block;
  color: var(--faint);
  font-size: 11.5px;
}
</style>
