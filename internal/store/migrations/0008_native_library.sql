-- Built-in Pocket Music library engine (LIBRARY_DRIVER=native, optional Navidrome).
-- Tracks are indexed once from MUSIC_DIR while playlists, stars, ratings,
-- play queues, listens and mixes remain strictly per person.

CREATE TABLE native_tracks (
  id              TEXT PRIMARY KEY,
  rel_path        TEXT NOT NULL UNIQUE,
  size            INTEGER NOT NULL DEFAULT 0,
  mtime           INTEGER NOT NULL DEFAULT 0,
  title           TEXT NOT NULL DEFAULT '',
  album           TEXT NOT NULL DEFAULT '',
  album_id        TEXT NOT NULL DEFAULT '',
  artist          TEXT NOT NULL DEFAULT '',
  artist_id       TEXT NOT NULL DEFAULT '',
  album_artist    TEXT NOT NULL DEFAULT '',
  album_artist_id TEXT NOT NULL DEFAULT '',
  sort_album      TEXT NOT NULL DEFAULT '',
  sort_artist     TEXT NOT NULL DEFAULT '',
  genre           TEXT NOT NULL DEFAULT '',
  genres          TEXT NOT NULL DEFAULT '',
  year            INTEGER NOT NULL DEFAULT 0,
  track           INTEGER NOT NULL DEFAULT 0,
  disc            INTEGER NOT NULL DEFAULT 0,
  duration        INTEGER NOT NULL DEFAULT 0,
  bitrate         INTEGER NOT NULL DEFAULT 0,
  suffix          TEXT NOT NULL DEFAULT '',
  bit_depth       INTEGER NOT NULL DEFAULT 0,
  sample_rate     INTEGER NOT NULL DEFAULT 0,
  mbid            TEXT NOT NULL DEFAULT '',
  album_mbid      TEXT NOT NULL DEFAULT '',
  artist_mbid     TEXT NOT NULL DEFAULT '',
  bpm             INTEGER NOT NULL DEFAULT 0,
  compilation     INTEGER NOT NULL DEFAULT 0,
  rg_track        REAL,
  rg_album        REAL,
  rg_peak         REAL,
  has_art         INTEGER NOT NULL DEFAULT 0,
  cover_file      TEXT NOT NULL DEFAULT '',
  added_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  updated_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
) WITHOUT ROWID;
CREATE INDEX native_tracks_album ON native_tracks(album_id, disc, track);
CREATE INDEX native_tracks_artist ON native_tracks(artist_id);
CREATE INDEX native_tracks_aartist ON native_tracks(album_artist_id);

CREATE TABLE native_stars (
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL,          -- song | album | artist
  item_id    TEXT NOT NULL,
  starred_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  PRIMARY KEY (user_id, kind, item_id)
) WITHOUT ROWID;

CREATE TABLE native_ratings (
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL,          -- song | album | artist
  item_id    TEXT NOT NULL,
  rating     INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  PRIMARY KEY (user_id, kind, item_id)
) WITHOUT ROWID;

CREATE TABLE native_playlists (
  id         TEXT PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  comment    TEXT NOT NULL DEFAULT '',
  public     INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  changed_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
) WITHOUT ROWID;
CREATE INDEX native_playlists_user ON native_playlists(user_id);

CREATE TABLE native_playlist_songs (
  playlist_id TEXT NOT NULL REFERENCES native_playlists(id) ON DELETE CASCADE,
  position    INTEGER NOT NULL,
  song_id     TEXT NOT NULL,
  PRIMARY KEY (playlist_id, position)
) WITHOUT ROWID;

CREATE TABLE native_play_queues (
  user_id     INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  current_id  TEXT NOT NULL DEFAULT '',
  position_ms INTEGER NOT NULL DEFAULT 0,
  song_ids    TEXT NOT NULL DEFAULT '[]',
  changed_by  TEXT NOT NULL DEFAULT '',
  changed_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
