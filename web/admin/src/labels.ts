// Human-readable labels and severities for audit log action names. Shared by
// the audit page and the admin overview dashboard.
const actionLabels: Record<string, string> = {
  setup: "初始化管理员",
  login: "登录",
  login_failed: "登录失败",
  logout: "退出登录",
  register: "自助注册",
  password_change: "修改密码",
  totp_enable: "启用两步验证",
  totp_disable: "关闭两步验证",
  session_revoke: "撤销登录设备",
  user_create: "创建用户",
  user_update: "修改用户",
  user_delete: "删除用户",
  user_force_logout: "强制下线",
  game_register: "登记游戏",
  game_access_update: "修改游戏访问权限",
  user_group_create: "创建用户分组",
  user_group_update: "更新用户分组",
  user_group_members: "更新分组成员",
  user_group_delete: "删除用户分组",
  game_delete: "移除游戏",
  game_refresh: "刷新游戏信息",
  game_source_add: "添加游戏存储源",
  game_source_select: "切换游戏存储源",
  game_source_delete: "删除游戏存储源",
  game_upload_s3: "上传到对象存储",
  game_upload_storage: "上传到存储后端",
  game_upload_archive: "上传压缩包创建游戏",
  game_pack: "转换为压缩包",
  game_download: "下载游戏",
  game_cover_update: "更新游戏封面",
  game_replace_content: "替换游戏内容",
  game_cover_delete: "移除游戏封面",
  import_local_saves: "导入原目录存档",
  backup_download: "下载数据库备份",
  backup_auto: "自动备份数据库",
  backup_restore: "从备份恢复数据库",
  save_import: "导入存档",
  save_export: "导出存档",
  save_delete: "删除存档",
  save_restore: "恢复历史版本",
  snapshot_create: "创建快照",
  snapshot_import: "导入快照",
  snapshot_restore: "回滚快照",
  snapshot_delete: "删除快照",
  admin_save_delete: "管理员删除存档",
  admin_save_restore: "管理员恢复存档",
  admin_snapshot_delete: "管理员删除快照",
  admin_snapshot_restore: "管理员回滚快照",
  review_delete: "删除玩家评价",
  announcement_create: "发布公告",
  announcement_update: "更新公告",
  announcement_delete: "删除公告",
  storage_backend_create: "创建存储后端",
  storage_backend_update: "更新存储后端",
  storage_backend_delete: "删除存储后端",
  storage_backend_check: "测试存储后端",
  storage_backend_default: "设置主存储后端",
  primary_storage_move: "移动主存储文件",
  primary_storage_delete: "删除主存储文件",
  primary_cache_settings: "更新主存储缓存设置",
  primary_cache_clear: "清理主存储缓存",
  game_primary_cache: "缓存游戏到本地",
  game_primary_cache_remove: "移除游戏本地缓存",
};

export function auditActionLabel(action: string): string {
  return actionLabels[action] || action;
}

export function auditActionType(action: string): "success" | "warning" | "danger" | "info" {
  if (
    [
      "login_failed",
      "user_delete",
      "user_force_logout",
      "game_delete",
      "save_delete",
      "snapshot_delete",
      "review_delete",
      "announcement_delete",
      "user_group_delete",
      "backup_restore",
    ].includes(action)
  )
    return "danger";
  if (
    [
      "password_change",
      "user_update",
      "session_revoke",
      "snapshot_restore",
      "save_restore",
      "import_local_saves",
      "game_access_update",
      "user_group_update",
      "user_group_members",
      "announcement_update",
      "game_source_select",
      "game_source_delete",
      "totp_disable",
    ].includes(action)
  )
    return "warning";
  if (
    [
      "setup",
      "login",
      "register",
      "user_create",
      "game_register",
      "game_upload_s3",
      "game_upload_storage",
      "game_upload_archive",
      "game_source_add",
      "user_group_create",
      "announcement_create",
      "totp_enable",
    ].includes(action)
  )
    return "success";
  return "info";
}
