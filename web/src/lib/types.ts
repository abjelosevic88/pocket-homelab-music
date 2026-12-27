export interface User { id: number; email: string; name: string; role: 'admin' | 'member'; created_at: string }
export interface APIToken { id: number; name: string; prefix: string; last_used_at: string | null; created_at: string }

export interface Song {
  id: string; title: string; album: string; album_id: string; artist: string; artist_id: string; album_artist: string; album_artist_id: string
  genre: string; year: number; track: number; disc: number; duration: number; bitrate: number; suffix: string; size: number
  bit_depth: number; sample_rate: number; added_at: string; mbid: string; bpm: number
  rg_track: number | null; rg_album: number | null; rg_peak: number | null
  starred_at: string; rating: number; plays?: number; last_played?: string
}
export interface Album {
  id: string; name: string; artist: string; artist_id: string; year: number; genre: string; song_count: number; duration: number
  added_at: string; compilation: boolean; mbid: string; starred_at: string; rating: number; plays?: number; last_played?: string
}
export interface Artist { id: string; name: string; album_count: number; song_count: number; mbid: string; starred_at: string; rating: number; plays?: number; last_played?: string }
export interface Genre { name: string; songs: number; albums: number; plays: number }

export interface Playlist {
  id: string; name: string; comment: string; owner: string; public: boolean; songCount: number; duration: number; created: string; changed: string
  coverArt: string; readonly: boolean; mine: boolean; smart_id?: number; covers: string[]
}
export interface Rule { field: string; op: string; value: string; value2?: string }
export interface SmartPlaylist {
  id: number; name: string; description: string; rules: { match: 'all' | 'any'; conditions: Rule[] }; sort: string; limit_count: number; limit_minutes: number
  playlist_id: string; song_count: number; duration: number; refresh: 'daily' | 'manual'; refreshed_at: string; error: string; created_at: string; updated_at: string
}

export interface Mix { key: string; name: string; description: string; kind: string; song_count: number; duration: number; covers: string[]; color: string }

export interface Listen {
  id: number; song_id: string; title: string; artist: string; album: string; album_id: string; artist_id: string; genre: string
  duration: number; played_at: string; ms_played: number; source: string; device: string
}
export interface Top { key: string; name: string; artist?: string; album?: string; album_id?: string; artist_id?: string; plays: number; seconds: number }
export interface Totals { plays: number; seconds: number; artists: number; albums: number; songs: number; days: number; new_songs: number }
export interface Bucket { key: string; plays: number; seconds: number }
export interface Stats {
  period: { key: string; label: string; from: string; to: string }; totals: Totals; previous: Totals
  artists: Top[]; albums: Top[]; songs: Top[]; genres: Top[]; timeline: Bucket[]; timeline_by: 'day' | 'month'; hours: Bucket[]; weekdays: Bucket[]
  streak: { current: number; longest: number }; all_plays: number; first_play: string; years: string[]
}

export interface SyncState { last_scan: string; synced_at: string; checked_at: string; state: string; progress: number; error: string; songs: number; albums: number; artists: number }
export interface Connection {
  connected: boolean; message?: string; mode: 'native' | 'direct' | 'core' | 'bundled' | 'off'; via?: 'native' | 'direct' | 'core' | 'bundled'; account?: string; username?: string; custom_url?: string
  native?: boolean; driver?: string; music_dir?: string; upload_ready?: boolean; upload_detail?: string
  bundled: boolean; bundled_admin?: { user: string; password: string }
  server_type?: string; server_version?: string; public_url?: string; server_url: boolean; core: boolean; core_configured: boolean; sync: SyncState; syncing: boolean
}

export interface Device {
  id: string; name: string; song_id: string; queue_index: number; position_ms: number; playing: boolean; updated_at: string
  song: Song | null; active: boolean; queue_length: number
  kind: 'web' | 'app'; until?: string // app = a Subsonic app through /rest: reports once per song, can't be controlled
}

export interface Request {
  id: number; artist: string; album: string; year: number; artist_mbid: string; album_mbid: string; lidarr_album_id: number; cover_url: string
  state: 'requested' | 'downloading' | 'arrived' | 'failed'; detail: string; arrived_at: string; created_at: string; updated_at: string
}
export interface DiscAlbum {
  lidarr_id: number; foreign_id: string; title: string; year: number; type: string; secondary: boolean; monitored: boolean; have: number; total: number
  cover: string; library_id: string; state: 'have' | 'partial' | 'missing' | 'downloading' | 'requested' | 'upcoming'; download_left?: number; download_total?: number
}
export interface Release extends DiscAlbum { artist: string; artist_id: string; date: string }

export interface Lyrics { source: '' | 'server' | 'lrclib'; synced: boolean; lines: { t: number; text: string }[]; saveable?: boolean }

export interface ImportRun { id: number; source: string; account: string; state: 'running' | 'done' | 'error'; seen: number; imported: number; matched: number; error: string; started_at: string; finished_at: string }

export interface Settings {
  core_configured: boolean; core_registered?: boolean
  title: string; date_format: string; time_format: string
  quality: string; format: string; replay_gain: string; crossfade: number; scrobble: boolean; scrobble_pct: number
  skip_ambient: boolean; ambient_genres: string; hide_genres: string
  notify_url: string; notify_format: string; notify_arrived: boolean; notify_weekly: boolean; notify_configured: boolean
  lidarr_mode: 'core' | 'direct' | 'off'; lidarr_url: string; lidarr_key: string
  maloja_url: string; maloja_default: string; listenbrainz_user: string; listenbrainz_token: string
  lyrics_online: boolean; lyrics_available: boolean; lyrics_prefer: 'synced' | 'library'; lyrics_size: 's' | 'm' | 'l'; lyrics_auto: boolean
  mixes_to_server: boolean; navidrome_api?: boolean
  lyrics_library: boolean; lyrics_writer: boolean; lyrics_hour: number; lyrics_retry_days: number; lyrics_plain: 'tag' | 'lrc' | 'skip'
  lyrics_delay_ms: number; lyrics_order: 'added' | 'path'; lyrics_notify: boolean; lyrics_rescan: boolean
  ai_provider: 'auto' | 'pocket' | 'openai'; ai_pocket_model: string; openai_api_key: string; openai_model: string; openai_base_url: string
  setup_complete: boolean; base_url: string; navidrome_url: boolean; navidrome_public_url: string
}

export interface Home {
  sync: SyncState; syncing: boolean; not_connected?: string; mode?: string; music_dir?: string; upload_ready?: boolean
  totals: { songs: number; albums: number; artists: number; seconds: number; starred: number }
  jump_back?: Album[]; recently_added?: Album[]; on_this_day?: Album[]; rediscover?: Album[]; never_played?: Album[]; top_artists?: Top[]
  mixes?: Mix[]; requests?: Request[]; today?: Totals; streak?: { current: number; longest: number }
}

export interface LyricsRun { id: number; started_at: string; finished_at: string; state: 'running' | 'done' | 'stopped' | 'error'; trigger: 'schedule' | 'manual' | 'folder' | 'missing'; total: number; checked: number; have: number; fetched: number; plain: number; not_found: number; backoff: number; missing: number; errors: number; note: string }
export interface LyricsFile {
  id: number; path: string; artist: string; title: string; album: string; duration: number
  kind: 'synced' | 'plain' | 'none'; source: 'lrc' | 'tag' | ''; lines: number; changed_at: string
  attempt: '' | 'synced' | 'plain' | 'none' | 'skip' | 'edited'; tried_at: string; snippet: string; song_id: string; album_id: string
}
export interface LyricsIndexStatus {
  available: boolean; online: boolean
  index: { running: boolean; done: number; total: number; indexed_at: string }
  writable?: boolean; detail?: string; can_fetch?: boolean; fetch_detail?: string; plain_to?: 'tag' | 'lrc' | 'skip'
  nightly?: { enabled: boolean; hour: number; retry_days: number }
  job?: { running: boolean; run: LyricsRun | null }
}
export interface LyricsIndexPage { items: LyricsFile[]; total: number; counts: { all: number; synced: number; plain: number; missing: number }; status: LyricsIndexStatus }
export interface LyricsFileDetail { file: LyricsFile; text: string; song: Song | null; flac: boolean; plain_to: 'tag' | 'lrc' | 'skip'; can_edit: boolean; edit_detail: string; can_fetch: boolean }
export interface LrclibMatch { id: number; artist: string; title: string; album: string; duration: number; instrumental: boolean; synced: boolean; text: string }
export interface LyricsLibrary { writable: boolean; detail: string; music_dir: string; running: boolean; enabled: boolean; attempts: number; synced_total: number; runs: LyricsRun[] }
export interface SubsonicLogin { enabled: boolean; server_url: string; suggested: string; username?: string; created_at?: string; last_used_at?: string; last_client?: string; password?: string }

export interface NativeSource {
  id: string; name: string; path: string; enabled: boolean; songs: number; last_scan: string; last_error: string; created_at: string; updated_at: string
}
export interface NativeSourcesResponse {
  primary: { name: string; path: string; songs: number; writable: boolean; last_scan: string; last_error: string }
  sources: NativeSource[]
}

/** How far a download from a link is (only while it runs). fraction -1 = can't tell. */
export interface LinkProgress { fraction: number; phase: 'prepare' | 'download' | 'convert' | 'scan'; speed: number; eta: number; track: number; tracks: number }
