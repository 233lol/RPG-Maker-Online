export interface User {
  id: number;
  username: string;
  role: "admin" | "user";
  disabled: boolean;
  quota_bytes: number;
  save_count?: number;
  save_bytes?: number;
  created_at: number;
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
  enabled: boolean;
  has_icon: boolean;
  favorite: boolean;
  last_played_at: number | null;
  play_count: number;
  playtime_seconds?: number;
  save_count: number;
  save_bytes: number;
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
  enabled: boolean;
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
  created_at: number;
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
}

export interface GameDetail {
  game: GameFull;
  favorite: boolean;
  last_played_at: number | null;
  play_count: number;
  playtime_seconds?: number;
  saves: SaveMeta[];
  snapshots: Snapshot[];
  snapshot_limit: number;
  max_save_bytes: number;
  is_admin: boolean;
  has_icon: boolean;
  custom_cover?: boolean;
  history_keep: number;
  events?: EventItem[];
  root_exists?: boolean;
  web_root?: string;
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
  game_id?: number;
  game_key?: string;
  directory: string;
}

export interface AdminInfo {
  library_roots: string[];
  max_save_mb: number;
  history_keep: number;
  game_domain: string;
  allow_registration: boolean;
  snapshot_limit: number;
}

export interface GameListResponse {
  games: GameSummary[];
}

export interface SaveListResponse {
  saves: SaveMeta[];
  max_save_bytes: number;
}
