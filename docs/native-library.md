# The Pocket library (native driver)

`LIBRARY_DRIVER=native` (the default when no Navidrome is configured) runs Pocket Music completely standalone — **no Navidrome container needed**. Audio files live in `MUSIC_DIR` (defaults to `./music` in Docker Compose or `$DATA_DIR/music` in a bare binary) and the catalog lives in Pocket Music's own SQLite database.

Navidrome stays 100% optional: switch per person under **Settings → Library**, or set `NAVIDROME_URL` / `COMPOSE_PROFILES=navidrome` to use Navidrome instead.

## What it does

| | |
| --- | --- |
| **Scanner & tags** | Incremental walk over `MUSIC_DIR` keyed by `(rel_path, size, mtime)` — unchanged files are skipped in milliseconds, removed files are pruned automatically. Reads tags (artist, album artist, album, year, disc/track, multi-genre, ReplayGain, MusicBrainz IDs, BPM, compilation, embedded art & lyrics) in pure Go (`dhowden/tag` + FLAC/MP3/WAV/Ogg probes) with `ffprobe` enrichment when installed, and falls back to `Artist/YYYY - Album/01. Title.ext` paths when tags are missing. |
| **Streaming & transcoding** | Original files are streamed directly from disk with HTTP byte-range support (`Accept-Ranges`, seeking, `ETag`). Bitrate transcoding (`320`/`256`/`192`/`128` kbps MP3, AAC or Opus) and `timeOffset` seeking use `ffmpeg` on the fly. |
| **Cover art** | Reads embedded cover art first, then folder images (`cover.*`, `folder.*`, `front.*`, `album.*`), resizes cleanly and caches thumbnails in `DATA_DIR/cache/covers/`. |
| **Multiple music folders** | Add any number of extra read-in-place folders in **Settings → Library → Music folders** (or seed them with `EXTRA_MUSIC_DIRS=/sources/a,/sources/b`). Matching artists and albums merge seamlessly into one unified library; extra folders are never modified or deleted by Pocket Music, and each source has its own empty-mount safety guard. |
| **Web uploads** | Admins can upload single tracks, whole albums or folders from **+ New → Upload music…** (or Settings → Library). Tags place each file cleanly under `<Artist>/<YYYY - Album>/<NN. Title.ext>`, duplicate files (by SHA-256) are skipped, and the library scans immediately. |
| **Per-person isolation** | Audio files are shared across the household while playlists (`native_playlists`), loves (`native_stars`), ratings (`native_ratings`), play queues (`native_play_queues`), listening history, stats, smart playlists and daily mixes stay strictly per person. |
| **Phone & car Subsonic apps** | `/rest/*` speaks OpenSubsonic directly against the Pocket library (both XML and JSON) — Amperfy, Symfonium, play:Sub, Feishin and Substreamer connect through **Settings → Phone & car apps** with no Navidrome required. |
| **Move / import from Navidrome** | One-click migration right on the empty Home screen (**Import from Navidrome**) or under **Settings → Library → Move to Pocket library…**: copies playlists, loves, ratings, relinks listening history and refreshes smart playlists over the Subsonic API without modifying Navidrome. |
| **Navidrome API layer** | Optional Navidrome-compatible REST API (`/ping`, `/auth/login`, `/api/album`, `/api/artist`, `/api/song`, `/api/genre`, `/api/playlist`, `/api/library`, `/api/user`, `/api/keepalive/keepalive`) using the same app username & password from **Settings → Phone & car apps**, so Navidrome-native clients (Feishin, Supersonic, Symfonium, Sonixd…) connect directly to Pocket Music as a Navidrome server. Toggleable in **Settings → Phone & car apps**. |

## Driver selection (`LIBRARY_DRIVER`)

| `LIBRARY_DRIVER` | What it does | When chosen automatically |
| --- | --- | --- |
| `native` | Built-in Pocket library over `MUSIC_DIR` | Default when neither `NAVIDROME_URL` nor `COMPOSE_PROFILES=navidrome` / `NAVIDROME_BUNDLED` is set |
| `navidrome-bundled` | Pocket Music + its bundled Navidrome (`COMPOSE_PROFILES=navidrome`) | When `COMPOSE_PROFILES` contains `navidrome` or `NAVIDROME_BUNDLED` is set |
| `navidrome-external` | Connects to an existing Navidrome / Subsonic server | When `NAVIDROME_URL` is set without `navidrome-bundled` |
