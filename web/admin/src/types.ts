export interface StorageUsage {
  save_count: number;
  save_bytes: number;
  revision_count: number;
  revision_bytes: number;
  snapshot_count: number;
  snapshot_bytes: number;
  plugin_count: number;
  plugin_bytes: number;
  total_bytes: number;
}

export interface User extends Partial<StorageUsage> {
  id: number;
  username: string;
  role: "admin" | "user";
  disabled: boolean;
  quota_bytes: number;
  totp_enabled?: boolean;
  created_at: number;
  bio?: string;
  display_name?: string;
  avatar_updated_at?: number;
}

export interface ProfileStats {
  total_playtime_seconds: number;
  games_played: number;
  games_completed: number;
  favorites: number;
  reviews: number;
  snapshots: number;
  achievements_unlocked: number;
  achievements_total: number;
}

export interface ProfileGame {
  id: number;
  name: string;
  engine: string;
  status: string;
  status_updated_at?: number;
  favorite: boolean;
  playtime_seconds: number;
  play_count: number;
  last_played_at?: number;
  has_icon: boolean;
  enabled: boolean;
}

export interface ProfileReview {
  game_id: number;
  game_name: string;
  rating: number;
  comment: string;
  updated_at: number;
}

export interface UserProfile {
  id: number;
  username: string;
  display_name?: string;
  role: string;
  bio: string;
  avatar_updated_at?: number;
  created_at: number;
  stats: ProfileStats;
  achievements: AchievementProgress[];
  games: ProfileGame[];
  reviews: ProfileReview[];
}

export interface CollectionGame {
  id: number;
  name: string;
  engine: string;
  has_icon: boolean;
  enabled: boolean;
  favorite: boolean;
  status: string;
  playtime_seconds: number;
}

export interface GameCollection {
  id: number;
  user_id: number;
  username?: string;
  name: string;
  description: string;
  is_public: boolean;
  created_at: number;
  updated_at: number;
  game_ids: number[];
  games: CollectionGame[];
}

export interface GameCollectionBrief {
  id: number;
  name: string;
  is_public: boolean;
  has_game: boolean;
}

export interface UserGroup {
  id: number;
  name: string;
  note: string;
  member_ids: number[];
  created_at: number;
  updated_at: number;
}

export interface LocalizedTag {
  key: string;
  names: Record<string, string>;
}

export interface GameInfoField {
  key: string;
  value: string;
}

export interface GameContentLink {
  text: string;
  url: string;
}

export interface GameContentBlock {
  type: "text" | "image" | string;
  text?: string;
  url?: string;
}

export interface GameContentSection {
  heading?: string;
  text?: string;
  images?: string[];
  links?: GameContentLink[];
  blocks?: GameContentBlock[];
}

export interface GamePageLanguage {
  title: string;
  description: string;
  developer: string;
  publisher?: string;
  release_date: string;
  tags?: string[];
  info?: GameInfoField[];
  images?: string[];
  sections?: GameContentSection[];
}

export interface GameSourcePage {
  source: string;
  source_key?: string;
  source_url: string;
  fetched_at?: number;
  tags?: LocalizedTag[];
  languages: Record<string, GamePageLanguage>;
}

export interface GameSummary {
  id: number;
  key: string;
  name: string;
  engine: "mv" | "mz";
  title: string;
  version: string;
  description: string;
  tags: string;
  localized_tags?: LocalizedTag[];
  developer?: string;
  publisher?: string;
  release_date?: string;
  source_url?: string;
  enabled: boolean;
  access_mode?: "public" | "restricted" | string;
  storage_kind?: "local" | "s3" | "smb" | "remote" | "pack" | "tar" | "zip" | "7z" | string;
  storage_backend_id?: number;
  smb?: boolean;
  has_icon: boolean;
  favorite: boolean;
  last_played_at: number | null;
  play_count: number;
  playtime_seconds?: number;
  status?: string;
  status_updated_at?: number;
  save_count: number;
  save_bytes: number;
  rating_avg?: number;
  rating_count?: number;
  created_at?: number;
  updated_at?: number;
  health?: GameHealth | null;
}

export interface GameReview {
  game_id: number;
  user_id: number;
  username: string;
  display_name?: string;
  rating: number;
  comment: string;
  created_at: number;
  updated_at: number;
}

export interface Announcement {
  id: number;
  title: string;
  body: string;
  level: "info" | "success" | "warning" | "error" | string;
  active: boolean;
  created_by?: number;
  created_at: number;
  updated_at: number;
}

export interface OverviewGame {
  game_id: number;
  name: string;
  engine: "mv" | "mz" | string;
  playtime_seconds: number;
  play_count: number;
}

export interface BackupStatus {
  enabled: boolean;
  interval_hours: number;
  last_backup_at?: number;
  last_backup_file?: string;
  last_backup_bytes?: number;
  last_backup_encrypted?: boolean;
  last_backup_error?: string;
  encryption_enabled: boolean;
  offsite_enabled: boolean;
  offsite_bucket?: string;
  offsite_prefix?: string;
  offsite_last_at?: number;
  offsite_last_key?: string;
  offsite_last_error?: string;
  stale: boolean;
  last_verified_at?: number;
  last_verify_ok?: boolean;
  last_verify_file?: string;
  last_verify_error?: string;
  last_verify_users?: number;
  last_verify_games?: number;
}

export interface StorageUsageTotals {
  save_bytes: number;
  save_count: number;
  revision_bytes: number;
  revision_count: number;
  snapshot_bytes: number;
  snapshot_count: number;
  plugin_bytes: number;
  plugin_count: number;
  cover_bytes: number;
  cover_count: number;
  gallery_bytes: number;
  gallery_count: number;
  blob_bytes: number;
  blob_count: number;
  database_bytes: number;
}

export interface StorageUsageGame {
  id: number;
  name: string;
  engine: string;
  save_bytes: number;
  save_count: number;
  revision_bytes: number;
  revision_count: number;
  snapshot_bytes: number;
  snapshot_count: number;
  plugin_bytes: number;
  plugin_count: number;
  cover_bytes: number;
  gallery_bytes: number;
  gallery_count: number;
  total_bytes: number;
}

export interface StorageUsageUser {
  user_id: number;
  username: string;
  quota_bytes: number;
  save_bytes: number;
  save_count: number;
  revision_bytes: number;
  revision_count: number;
  snapshot_bytes: number;
  snapshot_count: number;
  total_bytes: number;
}

export interface CleanupSuggestion {
  id: string;
  count: number;
  bytes: number;
  action?: string;
}

export interface StorageUsageReport {
  totals: StorageUsageTotals;
  games: StorageUsageGame[];
  users: StorageUsageUser[];
  suggestions: CleanupSuggestion[];
  checked_at: number;
}

export interface CacheStats {
  entries: number;
  bytes: number;
  hits: number;
  misses: number;
  evictions: number;
  expirations: number;
}

export interface PackCacheStats {
  indexes: CacheStats;
  files: CacheStats;
  blocks: CacheStats;
  block_skip: CacheStats;
  source_versions: CacheStats;
  decoders: number;
}

export interface RuntimeCacheStats {
  summary: CacheStats;
  boot: CacheStats;
  pack?: PackCacheStats;
}

export interface DiskStatus {
  checked: boolean;
  free_bytes: number;
  min_free_bytes: number;
  low: boolean;
}

export interface RemoteNodeStatus {
  backend_id: number;
  name: string;
  node_id: string;
  enabled: boolean;
  online: boolean;
  connect_mode?: string;
  pack_mode?: string;
  reverse_online: boolean;
  reverse_connected_at?: number;
  latency_ms?: number;
  last_checked_at?: number;
  last_error?: string;
  version?: string;
  cache_files?: number;
  cache_bytes?: number;
  cache_max_bytes?: number;
}

export interface AdminOverview {
  users: number;
  admins: number;
  disabled_users: number;
  games: number;
  enabled_games: number;
  save_files: number;
  save_bytes: number;
  revision_bytes: number;
  snapshot_bytes: number;
  plugin_bytes: number;
  revisions: number;
  snapshots: number;
  reviews: number;
  rating_avg: number;
  announcements: number;
  active_announcements: number;
  active_sessions: number;
  active_runtime_sessions: number;
  blob_count: number;
  blob_bytes: number;
  playtime_seconds: number;
  error_events: number;
  audit_logs: number;
  db_bytes: number;
  top_games: OverviewGame[];
  recent_audit: AuditLog[];
  backup?: BackupStatus;
  cache?: RuntimeCacheStats;
  pack_jobs?: PackJob[];
  upload_jobs?: S3UploadJob[];
  archive_upload_jobs?: ArchiveUploadJob[];
  disk?: DiskStatus;
  health?: OverviewHealth;
  remote_nodes?: RemoteNodeStatus[];
}

export interface TrashGame {
  id: number;
  key: string;
  name: string;
  engine: string;
  storage_kind: string;
  root_path?: string;
  root_exists?: boolean | null;
  deleted_at: number;
  save_count: number;
  save_bytes: number;
}

export interface GameHealth {
  game_id: number;
  status: "ok" | "error" | string;
  message?: string;
  checked_at: number;
}

export interface OverviewHealthProblem {
  game_id: number;
  name: string;
  message: string;
  storage_kind?: string;
  storage_backend_id?: number;
  checked_at: number;
}

export interface OverviewHealth {
  checked: number;
  ok: number;
  failed: number;
  unchecked: number;
  last_checked_at: number;
  problems: OverviewHealthProblem[];
}

export interface GameFull {
  id: number;
  key: string;
  name: string;
  engine: "mv" | "mz";
  root_path: string;
  web_root: string;
  title: string;
  version: string;
  description: string;
  tags: string;
  localized_tags?: LocalizedTag[];
  developer?: string;
  publisher?: string;
  release_date?: string;
  source_url?: string;
  enabled: boolean;
  access_mode?: string;
  storage_kind?: "local" | "s3" | "smb" | "remote" | "pack" | "tar" | "zip" | "7z" | string;
  s3_bucket?: string;
  s3_prefix?: string;
  web_prefix?: string;
  storage_backend_id?: number;
  created_at: number;
  updated_at: number;
}

export interface SaveMeta {
  id: number;
  name: string;
  size: number;
  sha256: string;
  version: number;
  deleted: boolean;
  created_at: number;
  updated_at: number;
  /** Best-effort metadata extracted from the game's save/global files. */
  kind?: "slot" | "autosave" | "config" | "global" | "other" | string;
  slot?: number;
  playtime?: string;
  characters?: string[];
  location?: string;
  timestamp?: number;
  backup?: boolean;
  unparsed?: boolean;
}

export interface SaveInspectResponse {
  name: string;
  version: number;
  size: number;
  format: "json" | "text" | "binary" | string;
  editable: boolean;
  document?: unknown;
  text?: string;
  truncated?: boolean;
  hex_preview?: string;
}

export interface SaveSummary {
  kind?: string;
  slot?: number;
  playtime?: string;
  characters?: string[];
  location?: string;
  timestamp?: number;
  backup?: boolean;
  unparsed?: boolean;
}

export interface SaveDiffEntry {
  name: string;
  status: "added" | "removed" | "changed" | "unchanged";
  kind?: string;
  slot?: number;
  backup?: boolean;
  size_from: number;
  size_to: number;
  sha_from?: string;
  sha_to?: string;
  from?: SaveSummary;
  to?: SaveSummary;
}

export interface SaveDiffResponse {
  files: SaveDiffEntry[];
  stats: { added: number; removed: number; changed: number; unchanged: number };
}

export interface Revision {
  id: number;
  version: number;
  size: number;
  sha256: string;
  reason: string;
  created_at: number;
}

export interface EventItem {
  id: number;
  level: string;
  message: string;
  created_at: number;
}

export interface Snapshot {
  id: number;
  name: string;
  note: string;
  file_count: number;
  total_size: number;
  auto: boolean;
  locked: boolean;
  created_at: number;
}

export interface AccessToken {
  id: number;
  name: string;
  prefix: string;
  scopes: string[];
  expires_at: number;
  last_used_at: number;
  created_at: number;
  expired: boolean;
}

export interface ManagerSession {
  id: string;
  created_at: number;
  expires_at: number;
  last_seen_at: number;
  ip: string;
  user_agent: string;
  current: boolean;
}

export interface AchievementProgress {
  id: string;
  progress: number;
  target: number;
  unit: string;
  unlocked: boolean;
  unlocked_at?: number;
}

export interface StreamEvent {
  source: "audit" | "runtime";
  id: number;
  type: string;
  level: string;
  user_id?: number;
  username: string;
  game_id?: number;
  game_name?: string;
  message: string;
  detail?: string;
  ip?: string;
  created_at: number;
}

export interface StreamCursor {
  created_at: number;
  source: "audit" | "runtime";
  id: number;
}

export interface AuditLog {
  id: number;
  user_id?: number;
  username: string;
  action: string;
  detail: string;
  ip: string;
  created_at: number;
}

export interface PlaytimeDay {
  day: string;
  seconds: number;
}

export interface GamePlaytime {
  game_id: number;
  name: string;
  engine: string;
  seconds: number;
  last_played_at: number | null;
  play_count: number;
}

export interface UserPlaytime {
  user_id: number;
  username: string;
  seconds: number;
  play_count: number;
}

export interface PlaytimeReport {
  days: number;
  total_seconds: number;
  today_seconds: number;
  daily: PlaytimeDay[];
  games: GamePlaytime[];
  users?: UserPlaytime[];
  achievements?: AchievementProgress[];
}

export interface GameMetadata {
  source: string;
  source_url: string;
  title: string;
  description: string;
  tags: string[];
  developer: string;
  publisher: string;
  release_date: string;
  localized_tags?: LocalizedTag[];
  page?: GameSourcePage;
}

export interface GameGalleryImage {
  id: number;
  game_id: number;
  content_type: string;
  size: number;
  caption: string;
  created_at: number;
}

export interface GameDetail {
  collections?: GameCollectionBrief[];
  game: GameFull;
  localized_tags?: LocalizedTag[];
  source_page?: GameSourcePage | null;
  dlsite_image_mode?: "remote" | "primary" | string;
  favorite: boolean;
  last_played_at: number | null;
  play_count: number;
  playtime_seconds?: number;
  status?: string;
  status_updated_at?: number;
  saves: SaveMeta[];
  snapshots: Snapshot[];
  saves_paged?: boolean;
  saves_total?: number;
  saves_page?: number;
  saves_page_size?: number;
  snapshots_paged?: boolean;
  snapshots_total?: number;
  snapshots_page?: number;
  snapshots_page_size?: number;
  saves_active_count?: number;
  saves_active_bytes?: number;
  snapshot_limit: number;
  auto_snapshot_max_bytes?: number;
  history_file_max_bytes?: number;
  max_save_bytes: number;
  is_admin: boolean;
  has_icon: boolean;
  custom_cover?: boolean;
  history_keep: number;
  events?: EventItem[];
  access_mode?: string;
  access_user_ids?: number[];
  access_group_ids?: number[];
  root_exists?: boolean;
  storage_error?: string;
  web_root?: string;
  rating_avg?: number;
  rating_count?: number;
  my_review?: GameReview | null;
  reviews?: GameReview[];
  gallery?: GameGalleryImage[];
}

export interface Candidate {
  path: string;
  name: string;
  engine: "mv" | "mz";
  web_root: string;
  title: string;
  version: string;
  icon_path: string;
  has_icon: boolean;
  already: boolean;
  changed?: boolean;
  game_id?: number;
  game_key?: string;
  directory: string;
  storage_kind?: "local" | "s3" | "smb" | "remote" | "pack" | "tar" | "zip" | "7z" | string;
  s3_bucket?: string;
  s3_prefix?: string;
  storage_backend_id?: number;
  storage_backend_name?: string;
  duplicate_game_id?: number;
  duplicate_name?: string;
  duplicate_key?: string;
}

export interface AdminTask {
  id: string;
  kind: "scan" | "health" | "pack" | "upload" | string;
  title: string;
  status: "running" | "done" | "failed" | "canceled" | string;
  processed?: number;
  total?: number;
  failed?: number;
  started_at: number;
  finished_at?: number;
  error?: string;
  cancellable?: boolean;
  game_id?: number;
}

export interface AdminTasksResponse {
  tasks: AdminTask[];
  counts: {
    total: number;
    running: number;
    failed: number;
    scan: number;
    health: number;
    pack: number;
    upload: number;
    metadata?: number;
  };
}

export interface PackJob {
  game_id: number;
  game_name: string;
  status: "running" | "done" | "failed" | string;
  output_path: string;
  processed_files: number;
  processed_bytes: number;
  total_files: number;
  total_bytes: number;
  stored_bytes: number;
  web_root?: string;
  rebuild?: boolean;
  error?: string;
  started_at: number;
  finished_at?: number;
}

export interface ArchiveUploadSession {
  id: string;
  filename: string;
  size: number;
  received: number;
  started_at: number;
}

export interface ArchiveUploadJob {
  id: string;
  filename: string;
  status: "converting" | "done" | "failed" | string;
  processed_files: number;
  processed_bytes: number;
  total_files: number;
  total_bytes: number;
  stored_bytes: number;
  game_id?: number;
  game_name?: string;
  error?: string;
  started_at: number;
  finished_at?: number;
}

export interface AdminInfo {
  library_roots: string[];
  max_save_mb: number;
  history_keep: number;
  game_domain: string;
  game_routing?: string;
  game_path_prefix?: string;
  allow_registration: boolean;
  snapshot_limit: number;
  s3_configured?: boolean;
  max_archive_upload_mb?: number;
  s3_endpoint?: string;
  s3_region?: string;
  s3_bucket?: string;
  s3_prefix?: string;
  s3_path_style?: boolean;
  pack_dir?: string;
  default_storage_backend_id?: number;
  primary_storage_backend_id?: number;
}

export interface StorageCheck {
  ok: boolean;
  storage_kind: string;
  root_path?: string;
  index_exists?: boolean;
  core_exists?: boolean;
  error?: string;
}

export interface PrimaryCacheEntry {
  game_id: number;
  game_key: string;
  game_name: string;
  storage_kind: string;
  root_path: string;
  pinned: boolean;
  complete: boolean;
  archive: boolean;
  bytes: number;
  files: number;
  updated_at: number;
  last_access: number;
}

export interface PrimaryCacheState {
  auto_cache: boolean;
  max_mb: number;
  cache_dir: string;
  total_bytes: number;
  auto_bytes: number;
  pinned_bytes: number;
  entries: PrimaryCacheEntry[];
}

export interface GamePrimaryCacheStatus {
  eligible: boolean;
  cached: boolean;
  pinned?: boolean;
  complete?: boolean;
  archive?: boolean;
  bytes?: number;
  files?: number;
  updated_at?: number;
  last_access?: number;
}

export interface PrimaryStorageEntry {
  name: string;
  path: string;
  is_dir: boolean;
  size?: number;
  mod_time?: number;
  game_id?: number;
  game_name?: string;
}

export interface PrimaryStorageListing {
  backend_id: number;
  backend_name: string;
  backend_kind: string;
  path: string;
  parent?: string;
  has_parent: boolean;
  entries: PrimaryStorageEntry[];
}

export interface GameSourceView {
  id: number;
  game_id: number;
  label: string;
  storage_kind: string;
  storage_backend_id?: number;
  backend_name?: string;
  root_path: string;
  web_root: string;
  s3_bucket?: string;
  s3_prefix?: string;
  web_prefix?: string;
  active: boolean;
  created_at: number;
  updated_at: number;
}

export interface S3UploadJob {
  game_id: number;
  game_name: string;
  status: "running" | "verifying" | "done" | "failed" | string;
  bucket: string;
  prefix: string;
  target_url: string;
  backend_id?: number;
  backend_kind?: string;
  backend_name?: string;
  total_files: number;
  total_bytes: number;
  processed_files: number;
  processed_bytes: number;
  uploaded_files: number;
  uploaded_bytes: number;
  skipped_files: number;
  skipped_bytes: number;
  error?: string;
  started_at: number;
  finished_at?: number;
}

export interface StorageBackendView {
  id: number;
  name: string;
  kind: "s3" | "smb" | "local" | "remote" | string;
  enabled: boolean;
  is_default?: boolean;
  is_primary?: boolean;
  endpoint?: string;
  region?: string;
  bucket?: string;
  prefix?: string;
  access_key?: string;
  path_style?: boolean;
  archive_direct?: boolean;
  has_secret_key?: boolean;
  host?: string;
  port?: number;
  share?: string;
  base_path?: string;
  username?: string;
  domain?: string;
  pack_local_temp?: boolean;
  has_password?: boolean;
  root_path?: string;
  node_id?: string;
  root?: string;
  connect_mode?: string;
  pack_mode?: string;
  proxy?: string;
  tls_insecure_skip_verify?: boolean;
  has_token?: boolean;
  old_tokens_count?: number;
  reverse_online?: boolean;
  reverse_connected_at?: number;
  game_count: number;
  created_at: number;
  updated_at: number;
}

export interface StorageBackendInput {
  name: string;
  kind: "s3" | "smb" | "local" | "remote";
  enabled: boolean;
  endpoint?: string;
  region?: string;
  bucket?: string;
  prefix?: string;
  access_key?: string;
  secret_key?: string;
  path_style?: boolean;
  archive_direct?: boolean;
  host?: string;
  port?: number;
  share?: string;
  base_path?: string;
  username?: string;
  password?: string;
  domain?: string;
  pack_local_temp?: boolean;
  root_path?: string;
  node_id?: string;
  token?: string;
  old_tokens?: string[];
  root?: string;
  connect_mode?: string;
  pack_mode?: string;
  proxy?: string;
  tls_insecure_skip_verify?: boolean;
}

export interface StorageBackendCheck {
  ok: boolean;
  error?: string;
}

export interface StorageBrowseEntry {
  name: string;
  path: string;
  is_dir: boolean;
}

export interface StorageBrowseRoot {
  name: string;
  path: string;
}

export interface StorageBrowseResult {
  source: string;
  backend_id?: number;
  path: string;
  parent?: string;
  has_parent?: boolean;
  roots?: StorageBrowseRoot[];
  entries: StorageBrowseEntry[];
}

export interface GameListResponse {
  games: GameSummary[];
}

export interface GameScanMissing {
  id: number;
  name: string;
  key: string;
  storage_kind?: string;
  root_path?: string;
}

export interface GameScanJob {
  id: string;
  status: "running" | "done" | "failed" | "canceled" | string;
  source?: string;
  path?: string;
  prefix?: string;
  backend_id?: number;
  scanned: number;
  found: number;
  started_at: number;
  finished_at?: number;
  candidates: Candidate[];
  missing: GameScanMissing[];
  error?: string;
}

export interface GameContentFile {
  path: string;
  size: number;
  sha256: string;
}

export interface GameContentVersion {
  id: number;
  game_id?: number;
  fingerprint: string;
  engine: string;
  version: string;
  file_count: number;
  total_bytes: number;
  files: GameContentFile[];
  reason: "baseline" | "update" | string;
  note?: string;
  locked?: boolean;
  created_at: number;
}

export interface GameContentDiffEntry {
  path: string;
  status: "added" | "removed" | "changed" | "unchanged" | string;
  old_size?: number;
  new_size?: number;
  old_sha256?: string;
  new_sha256?: string;
}

export interface GameContentBackup {
  id: number;
  game_id: number;
  storage_kind: string;
  size: number;
  source_version?: string;
  source_fingerprint?: string;
  note?: string;
  created_at: number;
}

export interface GameContentListResponse {
  latest: GameContentVersion | null;
  versions: GameContentVersion[];
  backups?: GameContentBackup[];
  game_version: string;
}

export interface GameContentCheck {
  status: "baseline" | "up_to_date" | "changed" | "recorded" | string;
  changed: boolean;
  current: GameContentVersion;
  latest: GameContentVersion | null;
  diff: GameContentDiffEntry[];
  game_version: string;
}

export interface AdminGameQueryResponse extends GameListResponse {
  total: number;
  total_all: number;
  page: number;
  page_size: number;
  counts: { all: number; public: number; restricted: number };
  tags: string[];
  sort: string;
  order: string;
  query: string;
  has_filter: boolean;
}

export interface SaveListResponse {
  saves: SaveMeta[];
  max_save_bytes: number;
}
