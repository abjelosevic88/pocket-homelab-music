-- Multiple music folder sources for the built-in Pocket library.
-- Primary MUSIC_DIR uses source_id = '' so existing track IDs stay unchanged;
-- additional read-in-place folders live in native_sources and merge cleanly
-- into the same albums, artists, genres, search, mixes and Subsonic/Navidrome APIs.

CREATE TABLE native_sources (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL DEFAULT '',
  path       TEXT NOT NULL UNIQUE,
  enabled    INTEGER NOT NULL DEFAULT 1,
  last_scan  TEXT NOT NULL DEFAULT '',
  last_error TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
) WITHOUT ROWID;

ALTER TABLE native_tracks ADD COLUMN source_id TEXT NOT NULL DEFAULT '';
CREATE INDEX native_tracks_source ON native_tracks(source_id);
