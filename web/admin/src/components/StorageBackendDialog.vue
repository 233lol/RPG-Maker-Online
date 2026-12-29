<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import { api } from "../api";
import type { StorageBackendInput, StorageBackendView } from "../types";
import { t } from "../i18n";

const props = defineProps<{ backend: StorageBackendView | null }>();
const emit = defineEmits<{ saved: [] }>();
const visible = defineModel<boolean>({ required: true });

const saving = ref(false);
const form = reactive({
  name: "",
  kind: "s3" as "s3" | "smb" | "local" | "remote",
  enabled: true,
  endpoint: "",
  region: "garage",
  bucket: "",
  prefix: "",
  access_key: "",
  secret_key: "",
  path_style: true,
  archive_direct: false,
  host: "",
  port: 445,
  share: "",
  base_path: "",
  username: "",
  password: "",
  domain: "",
  pack_local_temp: false,
  root_path: "",
  node_id: "",
  token: "",
  old_tokens: "",
  root: "",
  connect_mode: "auto",
  pack_mode: "auto",
  proxy: "",
  tls_insecure_skip_verify: false,
});

const editingId = computed(() => props.backend?.id ?? null);
const dialogTitle = computed(() => (editingId.value ? t("编辑存储后端") : t("添加存储后端")));

watch(visible, (open) => {
  if (!open) return;
  const row = props.backend;
  if (!row) {
    Object.assign(form, {
      name: "",
      kind: "s3",
      enabled: true,
      endpoint: "",
      region: "garage",
      bucket: "",
      prefix: "",
      access_key: "",
      secret_key: "",
      path_style: true,
      archive_direct: false,
      host: "",
      port: 445,
      share: "",
      base_path: "",
      username: "",
      password: "",
      domain: "",
      pack_local_temp: false,
      root_path: "",
      node_id: "",
      token: "",
      old_tokens: "",
      root: "",
      connect_mode: "auto",
      pack_mode: "auto",
      proxy: "",
      tls_insecure_skip_verify: false,
    });
    return;
  }
  const kind = row.kind === "smb" ? "smb" : row.kind === "local" ? "local" : row.kind === "remote" ? "remote" : "s3";
  Object.assign(form, {
    name: row.name,
    kind,
    enabled: row.enabled,
    endpoint: row.endpoint || "",
    region: row.region || "garage",
    bucket: row.bucket || "",
    prefix: row.prefix || "",
    access_key: row.access_key || "",
    secret_key: "",
    path_style: row.path_style !== false,
    archive_direct: row.archive_direct === true,
    host: row.host || "",
    port: row.port || 445,
    share: row.share || "",
    base_path: row.base_path || "",
    username: row.username || "",
    password: "",
    domain: row.domain || "",
    pack_local_temp: row.pack_local_temp === true,
    root_path: row.root_path || "",
    node_id: row.node_id || "",
    token: "",
    old_tokens: "",
    root: row.root || "",
    connect_mode: row.connect_mode || "auto",
    pack_mode: row.pack_mode || "auto",
    proxy: row.proxy || "",
    tls_insecure_skip_verify: row.tls_insecure_skip_verify === true,
  });
});

function buildInput(): StorageBackendInput {
  const body: StorageBackendInput = {
    name: form.name.trim(),
    kind: form.kind,
    enabled: form.enabled,
  };
  if (form.kind === "local") {
    body.root_path = form.root_path.trim();
  } else if (form.kind === "remote") {
    body.node_id = form.node_id.trim();
    body.token = form.token;
    if (form.old_tokens.trim()) {
      body.old_tokens = form.old_tokens
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter(Boolean);
    }
    body.endpoint = form.endpoint.trim();
    body.root = form.root.trim();
    body.connect_mode = form.connect_mode;
    body.pack_mode = form.pack_mode;
    body.proxy = form.proxy.trim();
    body.tls_insecure_skip_verify = form.tls_insecure_skip_verify;
  } else if (form.kind === "smb") {
    body.host = form.host.trim();
    body.port = Number(form.port) || 445;
    body.share = form.share.trim();
    body.base_path = form.base_path.trim();
    body.username = form.username.trim();
    body.password = form.password;
    body.domain = form.domain.trim();
    body.pack_local_temp = form.pack_local_temp;
  } else {
    body.endpoint = form.endpoint.trim();
    body.region = form.region.trim();
    body.bucket = form.bucket.trim();
    body.prefix = form.prefix.trim();
    body.access_key = form.access_key.trim();
    body.secret_key = form.secret_key;
    body.path_style = form.path_style;
    body.archive_direct = form.archive_direct;
  }
  return body;
}

async function saveBackend() {
  if (!form.name.trim()) {
    ElMessage.warning(t("请填写存储后端名称"));
    return;
  }
  saving.value = true;
  try {
    const body = buildInput();
    const savedId = editingId.value;
    if (savedId) {
      await api(`/admin/storage-backends/${savedId}`, { method: "PATCH", body });
      ElMessage.success(t("存储后端已更新"));
    } else {
      await api("/admin/storage-backends", { method: "POST", body });
      ElMessage.success(t("存储后端已添加"));
    }
    visible.value = false;
    emit("saved");
  } catch (e: any) {
    ElMessage.error(e?.message || t("保存存储后端失败"));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="dialogTitle" width="min(620px, 94vw)" class="storage-backend-dialog" append-to-body>
    <el-form label-position="top">
      <div class="form-grid">
        <el-form-item :label="t('名称')">
          <el-input v-model="form.name" :placeholder="t('例如 Garage 主存储、NAS 共享')" />
        </el-form-item>
        <el-form-item :label="t('类型')">
          <el-select v-model="form.kind" :disabled="!!editingId" style="width: 100%">
            <el-option :label="t('对象存储')" value="s3" />
            <el-option :label="t('SMB 共享')" value="smb" />
            <el-option :label="t('本地目录')" value="local" />
            <el-option :label="t('远程存储节点')" value="remote" />
          </el-select>
        </el-form-item>
      </div>
      <el-form-item :label="t('启用')">
        <el-switch v-model="form.enabled" :aria-label="t('启用')" />
      </el-form-item>

      <template v-if="form.kind === 's3'">
        <el-form-item :label="t('Endpoint')">
          <el-input v-model="form.endpoint" placeholder="http://192.168.1.5:3900" />
        </el-form-item>
        <div class="form-grid">
          <el-form-item :label="t('区域')">
            <el-input v-model="form.region" placeholder="garage" />
          </el-form-item>
          <el-form-item :label="t('Bucket')">
            <el-input v-model="form.bucket" />
          </el-form-item>
        </div>
        <el-form-item :label="t('对象前缀（可选）')">
          <el-input v-model="form.prefix" placeholder="rmo/games" />
        </el-form-item>
        <div class="form-grid">
          <el-form-item :label="t('Access Key')">
            <el-input v-model="form.access_key" autocomplete="off" :placeholder="editingId ? t('留空表示保持不变') : ''" />
          </el-form-item>
          <el-form-item :label="t('Secret Key')">
            <el-input
              v-model="form.secret_key"
              type="password"
              show-password
              autocomplete="new-password"
              :placeholder="backend?.has_secret_key && editingId ? t('已保存，留空表示保持不变') : ''"
            />
          </el-form-item>
        </div>
        <el-form-item>
          <el-checkbox v-model="form.path_style">{{ t("使用路径风格寻址（ Garage / SeaweedFS 推荐）") }}</el-checkbox>
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="form.archive_direct">{{ t("转换压缩包时直接通过 Range 读取（不下载本地临时包）") }}</el-checkbox>
          <p class="form-hint">{{ t("仅影响该对象存储上的 .tar / .zip / .7z 转换为 .rmopk；请求数会增加但不需要本地临时归档。") }}</p>
        </el-form-item>
      </template>

      <template v-else-if="form.kind === 'remote'">
        <div class="form-grid">
          <el-form-item :label="t('节点 ID')">
            <el-input v-model="form.node_id" placeholder="node-1" />
          </el-form-item>
          <el-form-item :label="t('根目录名称')">
            <el-input v-model="form.root" :placeholder="t('留空表示节点只有一个根目录')" />
          </el-form-item>
        </div>
        <el-form-item :label="t('节点令牌')">
          <el-input
            v-model="form.token"
            type="password"
            show-password
            autocomplete="new-password"
            :placeholder="backend?.has_token && editingId ? t('已保存，留空表示保持不变') : ''"
          />
        </el-form-item>
        <el-form-item :label="t('旧令牌（轮换期间兼容，每行一个）')">
          <el-input
            v-model="form.old_tokens"
            type="textarea"
            :rows="2"
            autocomplete="off"
            :placeholder="t('可选；填写后会替换已保存的旧令牌，留空保持不变')"
          />
          <p v-if="backend?.old_tokens_count" class="form-hint">
            {{ t("当前已保存 {n} 个旧令牌", { n: backend.old_tokens_count }) }}
          </p>
        </el-form-item>
        <el-form-item :label="t('节点地址（主程序连后端）')">
          <el-input v-model="form.endpoint" :placeholder="t('http://192.168.1.5:9443 或 https://...')" />
          <p class="form-hint">{{ t("反向连接（后端连主程序）时节点地址可留空；主程序需启用 -node-addr 监听。") }}</p>
        </el-form-item>
        <div class="form-grid">
          <el-form-item :label="t('连接模式')">
            <el-select v-model="form.connect_mode" style="width: 100%">
              <el-option :label="t('自动（优先反向，回退正向）')" value="auto" />
              <el-option :label="t('主程序连后端（HTTP/HTTPS）')" value="forward" />
              <el-option :label="t('后端连主程序（ws/wss 长连接）')" value="reverse" />
            </el-select>
          </el-form-item>
          <el-form-item :label="t('打包传输模式')">
            <el-select v-model="form.pack_mode" style="width: 100%">
              <el-option :label="t('自动（按投递目标判断）')" value="auto" />
              <el-option :label="t('流式直写')" value="stream" />
              <el-option :label="t('后端缓存后顺序发送')" value="cached" />
            </el-select>
          </el-form-item>
        </div>
        <el-form-item :label="t('主程序出站代理（可选）')">
          <el-input v-model="form.proxy" placeholder="http://127.0.0.1:7890" />
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="form.tls_insecure_skip_verify">{{ t("跳过节点 HTTPS 证书校验（仅测试/内网使用）") }}</el-checkbox>
        </el-form-item>
        <p v-if="editingId && backend?.reverse_online" class="form-hint">{{ t("反向连接在线") }}</p>
        <p class="form-hint">
          {{ t("在存储节点服务器上运行 rmo node serve -config node.toml，令牌与节点 ID 需和这里保持一致。") }}
        </p>
      </template>

      <template v-else-if="form.kind === 'local'">
        <el-form-item :label="t('目录路径')">
          <el-input v-model="form.root_path" :placeholder="t('例如 D:/Games 或 /srv/games（可为挂载后的 NAS 目录）')" />
        </el-form-item>
      </template>

      <template v-else>
        <div class="form-grid">
          <el-form-item :label="t('服务器地址')">
            <el-input v-model="form.host" placeholder="192.168.1.5" />
          </el-form-item>
          <el-form-item :label="t('端口')">
            <el-input-number v-model="form.port" :min="1" :max="65535" controls-position="right" style="width: 100%" />
          </el-form-item>
        </div>
        <div class="form-grid">
          <el-form-item :label="t('共享名')">
            <el-input v-model="form.share" placeholder="games" />
          </el-form-item>
          <el-form-item :label="t('子目录（可选）')">
            <el-input v-model="form.base_path" placeholder="rmo/games" />
          </el-form-item>
        </div>
        <div class="form-grid">
          <el-form-item :label="t('用户名')">
            <el-input v-model="form.username" autocomplete="off" />
          </el-form-item>
          <el-form-item :label="t('密码')">
            <el-input
              v-model="form.password"
              type="password"
              show-password
              autocomplete="new-password"
              :placeholder="backend?.has_password && editingId ? t('已保存，留空表示保持不变') : ''"
            />
          </el-form-item>
        </div>
        <el-form-item :label="t('域（可选）')">
          <el-input v-model="form.domain" />
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="form.pack_local_temp">{{ t("转换为 .rmopk 时先写本地临时包再上传到 SMB") }}</el-checkbox>
          <p class="form-hint">{{ t("仅影响写入该 SMB 后端的转换任务；当 SMB 实现不支持可靠随机写入时启用。") }}</p>
        </el-form-item>
      </template>
    </el-form>
    <template #footer>
      <el-button @click="visible = false">{{ t("取消") }}</el-button>
      <el-button type="primary" :loading="saving" @click="saveBackend">{{ t("保存") }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 0 14px;
}
.form-hint {
  width: 100%;
  margin: 4px 0 0;
  color: var(--faint);
  font-size: 11.5px;
  line-height: 1.5;
}
@media (max-width: 720px) {
  .form-grid {
    grid-template-columns: 1fr;
  }
}
</style>
