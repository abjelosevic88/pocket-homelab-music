# API

JSON over HTTP at `/api/v1`. Authenticate with the session cookie (the web app), a personal token from
Settings → API & shortcuts (`Authorization: Bearer pmu_…`), a token Pocket Core gave a paired phone, or a Pocket Core
app-link token (`pcx_…`, limited to the scopes below). Everything answers for the person the token belongs to; other
people's ids answer 404. Times are UTC RFC 3339; `?tz=<minutes east of UTC>` sets "today" for day-bucketed answers.

A person without a working music-server connection gets `409 {"code":"not_connected","error":"…"}` from anything
that needs the server.

## The iPhone and Mac apps

They sign in in the browser: the app opens `/app-signin?challenge=<PKCE S256>&device=<name>` in the system's sign-in
sheet (Safari on iPhone, the default browser on the Mac — the Pocket Core session and passkeys are there). Signed in,
the person allows the app; the browser goes to `pocketmusic://signed-in?code=…` and the app trades the code within
three minutes:

| | |
|---|---|
| `POST /auth/app/exchange {"code","verifier"}` | `{"token","info"}` — the app's own API token ("Pocket Music app · <device>"), revoked under Settings → API & shortcuts |

## Library

| | |
|---|---|
| `GET /home` | Everything Home shows: mixes, jump back in, recently added, on this day, rediscover, never played, top artists, requests, today, streak, library totals and index state |
| `GET /albums?sort=&genre=&year=&decade=&artist=&starred=1&unplayed=1&limit=&offset=&seed=` | Albums; `sort` = `added` `played` `plays` `name` `artist` `year` `year_asc` `random` `starred` |
| `GET /albums/{id}?info=1` | An album with songs, more by the artist, quality, notes (Last.fm) |
| `GET /artists?sort=&starred=1&all=1` · `GET /artists/{id}?info=1` | Artists; an artist with albums, appears on, top songs, biography, similar artists in the library |
| `GET /artists/{id}/discography` | The artist's albums in Lidarr matched to the library (`state`: have, partial, missing, downloading, requested, upcoming) |
| `GET /songs?sort=&genre=&artist=&starred=1&lossless=1&decade=` · `GET /songs/{id}` · `POST /songs/by-id {"ids":[…]}` | Songs |
| `GET /genres` | Genres with song/album counts and your plays |
| `GET /search?q=&limit=` | Artists, albums and songs (accents ignored, prefix matching) |
| `POST /star {"kind":"song|album|artist","id":"…","on":true}` · `POST /rate {"kind","id","rating":0-5}` | Saved on the music server |
| `GET /lyrics/{songId}` | `{"source":"server|lrclib|","synced":true,"lines":[{"t":12300,"text":"…"}]}` (`t` in ms, -1 when not synced) |
| `GET /cover/{id}?size=` | Cover art (`al-<album>`, `ar-<artist>`, `pl-<playlist>` or a song id) |
| `GET /artists/{id}/picture` | A large photo for an artist banner (fanart.tv, else Deezer; kept on the box), 404 when there's none — then use `/cover/ar-<id>` |
| `GET /stream/{id}` · `?q=320&format=mp3|aac|opus&offset=<s>` | The original file with byte ranges, or transcoded by the server |
| `GET /download/{id}` | The original file as an attachment |
| `GET /sync` · `POST /sync` · `POST /sync?scan=1` | Index state; rebuild now; ask the server to scan for new files |

## Playing

| | |
|---|---|
| `POST /listens {"song_id","played_at":<unix ms or RFC 3339>,"ms_played","device"}` | Record a play (passed on to the music server when scrobbling is on). The same song at the same second counts once. |
| `DELETE /listens/{id}` | Remove a play |
| `POST /now {"device_id","device_name","song_id","queue":[ids],"queue_index","position_ms","playing","started"}` | A device's report; `queue` only when it changed |
| `GET /devices` · `GET /devices/{id}/queue` · `POST /devices/{id}/command {"action":"play|pause|toggle|next|previous|seek|volume","value"}` · `DELETE /devices/{id}` | Your devices, take one's queue over, remote control |
| `GET /events` | Live updates as server-sent events — see [Live updates](#live-updates) |
| `GET /server/now-playing` | What your other Subsonic players are playing according to the server |

## Lyrics

| | |
|---|---|
| `GET /lyrics/{id}` | `{"source":"server|lrclib|","synced","lines":[{"t":<ms>,"text"}],"saveable"}` — the files' own first, LRCLIB after (as the person prefers) |
| `POST /lyrics/{id}/save` | Admins: write the song's LRCLIB lyrics as a `.lrc` next to it (needs `MUSIC_DIR`) |
| `GET /lyrics-library` | Admins: whether the music folder is writable, running, totals and the last 10 runs |
| `POST /lyrics-library/run` · `{"folder":"Artist/Album"}` | Admins: start a whole-library run (202), or do one folder now and answer with its counts |
| `POST /lyrics-library/stop` | Admins: stop a running run (the next one carries on) |
| `GET /lyrics-index?q=&filter=all\|synced\|plain\|missing&sort=\|path\|recent&limit=&offset=` | Every song file in the music folder with its lyrics: `{"items":[{"id","path","artist","title","album","duration","kind":"synced\|plain\|none","source":"lrc\|tag\|","lines","changed_at","attempt","tried_at","snippet","song_id","album_id"}],"total","counts":{"all","synced","plain","missing"},"status"}`. `q` searches the words, titles, artists and albums (accents ignored, last word as a prefix, `"quoted words"` as a phrase); `snippet` marks matches with `\u0002…\u0003`. Members see the songs their own library has |
| `POST /lyrics-index/refresh` | Admins: read the music folder again (new, changed and removed songs) in the background |
| `POST /lyrics-index/fetch-missing` · `{"q":"…","again":false}` | Admins: look up every song without lyrics (matching `q`) at LRCLIB in the background, as a lyrics run (`trigger: missing`); `again` also asks for songs LRCLIB didn't know within the retry days. Songs edited by hand or kept without lyrics are never looked up |
| `GET /lyrics-files/{id}` | One song file: `{"file","text","song","flac","plain_to","can_edit","edit_detail","can_fetch"}` — `text` is the `.lrc` or the tag as it is |
| `GET /lyrics-files/by-song/{songId}` | `{"id"}` of the file behind one of your songs |
| `PUT /lyrics-files/{id}` · `{"text":"…"}` | Admins: save lyrics — timed ones as a `.lrc` beside the song, plain ones into the FLAC tag (or an untimed `.lrc`, as the box keeps plain lyrics). The nightly run leaves the song alone afterwards |
| `DELETE /lyrics-files/{id}?keep=1` | Admins: remove the `.lrc` and the FLAC lyrics tags; `keep=1` keeps the song from being looked up again |
| `POST /lyrics-files/{id}/fetch` | Admins: look the song up at LRCLIB now and save the best match |
| `GET /lyrics-files/{id}/candidates?artist=&title=` | Admins: LRCLIB's matches to choose from, synced and the right length first (`{"items":[{"id","artist","title","album","duration","instrumental","synced","text"}],"duration"}`) |

## Mixes, radio, playlists

| | |
|---|---|
| `GET /mixes` · `GET /mixes/{key}` | Today's mixes (with `mixes_to_server` on, also written to the music server each morning as “Pocket · …” playlists) (`daily-1`…`daily-4`, `repeat`, `rediscover`, `fresh`, `deep`, `capsule`, `loved`, `focus`) |
| `POST /mix {"prompt","count","save":false}` | Make a mix from a sentence; `save` also creates a playlist |
| `GET /radio?song=|album=|artist=|genre=&limit=` | Radio songs |
| `GET /shuffle?genre=&decade=&starred=1&limit=` | The library shuffled, artists spread out |
| `GET /playlists` · `POST /playlists {"name","comment","song_ids","public"}` · `GET /playlists/{id}` · `PUT /playlists/{id} {"name","comment","public","add":[ids],"remove":[positions],"song_ids":[…]}` · `DELETE /playlists/{id}` | Playlists on the music server |
| `GET /smart` · `POST /smart` · `GET|PUT|DELETE /smart/{id}` · `POST /smart/{id}/refresh` · `POST /smart/preview` | Smart playlists: `{"name","description","rules":{"match":"all|any","conditions":[{"field","op","value","value2"}]},"sort","limit_count","limit_minutes","refresh":"daily|manual"}` |

## History and stats

| | |
|---|---|
| `GET /history?before=&q=&limit=` · `GET /history/export[?format=json]` | Plays, newest first; CSV or JSON |
| `GET /stats?period=week|month|year|all|YYYY|YYYY-MM` | Totals (and the same span before), top artists/albums/songs/genres, timeline, hours, weekdays, streak |
| `GET /recap?period=YYYY` | "Your year in music" |
| `GET /day/{YYYY-MM-DD}` | One day for Pocket Day: summary sentence, totals, top artists and albums, every play |
| `GET /dashboard` | For a Homepage widget: `now_playing`, `minutes_today`, `plays_today`, `minutes_week`, `top_artist_week`, `songs`, `albums`, `artists`, `requests_open`, `streak` |
| `GET /imports` · `POST /imports {"source":"maloja","url"}` / `{"source":"listenbrainz","user","token"}` | Import listening history |
| `GET /export.json` · `POST /import` · `GET /pocket/portable` | Your plays and smart playlists as JSON, and adding such a file (plays already here and playlists with the same name are skipped). Pocket Move can copy your plays and smart playlists out and bring them in (`move:export` / `move:import` links) |

## Lidarr

| | |
|---|---|
| `GET /lidarr/status` | Whether your Lidarr connection works |
| `GET /lidarr/search?q=` | Artists and albums from MusicBrainz (through Lidarr), marked when already in the library |
| `POST /requests {"lidarr_id"}` or `{"foreign_id","artist_foreign_id","artist","title"}` | Monitor and search an album (adding its artist, monitoring nothing else, when needed) |
| `POST /requests/artist {"artist_id"}` or `{"foreign_id","name"}` (`"secondary": true` for live albums, compilations…) | The whole discography: the artist is added (or kept) monitored, following albums that come out later, and every album not in the library is monitored and searched, each a request. Answers `artist`, `requested`, `upcoming`, `have`, `requests` |
| `GET /requests` · `DELETE /requests/{id}` | Your requests: requested, downloading, arrived, failed. An open one has `live`, what Lidarr is doing now: `phase` (searching, queued, downloading, importing, stuck), `progress` (0…1), `size`, `seconds_left`, `client`, `indexer`, `release`, `problem` (why it's stuck, in plain words), `last_search` |
| `POST /requests/{id}/retry` | Try again: a download Lidarr is stuck on is removed and blocklisted, so Lidarr grabs another copy (`"action":"another_copy"`); otherwise the album is searched again (`"searching"`) |
| `GET /link-downloads` | Admins: downloads from links (`items`), whether they work here (`ready`, `detail`) and the folders (`roots`: ambient, music) |
| `POST /link-downloads/inspect {"url"}` | Admins: what a link holds and how it would be filed (`artist`, `album`, `year`, `tracks`, `before` = folders it went into already) |
| `GET /link-downloads/place?root&artist&album&year` | Admins: the album folder it lands in, existing artist and album folders, the next track number |
| `POST /link-downloads {"url","root","artist","album","year","genre","tracks":[{"url","title"}],"playlist_id","playlist_name"}` | Admins: queue a download (with `playlist_id`, the tracks are added to that playlist after the scan) (one at a time; the server scans when it's done) |
| `DELETE /link-downloads/{id}` · `POST /link-downloads/clear` | Stop or forget one (files already downloaded stay) · forget the finished ones |
| `GET /releases` | Lidarr's calendar for the last 45 and next 120 days |

## Live updates

`GET /api/v1/events` is a [server-sent events](https://html.spec.whatwg.org/multipage/server-sent-events.html) stream
for the web app (cookie, bearer or `pmu_` token). Each `data:` line is `{"type","data"}`. Events carry ids and small
facts, never whole objects: a page that shows the thing fetches it again. Each event goes only to the person it is
about; lyrics are files on the box, the same for everyone, so their events go to everyone who is signed in (a lyrics
*run* only to admins).

| `type` | `data` | When |
|---|---|---|
| `hello` | `{"server_time"}` | First on every (re)connect — after a drop, fetch again what is shown |
| `devices` · `device` · `command` | device list · one device · `{"target","action","value","from"}` | Your devices, now playing, remote control |
| `sync` | `{"state":"syncing\|idle\|error","progress","songs",…}` | Library index rebuild; `idle` = the library changed |
| `listens` | `{"ids","song_ids"}` · `{"deleted":[ids]}` · `{"imported":n}` | A play recorded (web, API, or a Subsonic app's `scrobble`), removed, or imported |
| `stars` | `{"kind","ids","on"}` · `{"refreshed":true}` | Starred or unstarred here or through `/rest` `star`/`unstar`; `refreshed` when the index's stars caught up with the music server (an app that talks to it directly) |
| `ratings` | `{"kind","ids","rating"}` | Rated here or through `/rest` `setRating` |
| `playlists` | `{"action":"created\|updated\|deleted","ids","smart_id"?}` | A playlist made, changed or deleted (web, `/rest`, smart playlist refresh, daily mixes written back, "make me a mix") |
| `requests` | `{"action":"added\|updated\|deleted","ids"}` | Album requests; `updated` when Lidarr reports downloading or arrived |
| `link_downloads` | `{"id","state","detail"}` | A download from a link moved on (progress at most once a second) |
| `lyrics` | `{"file_ids"}` · `{"file_ids":[],"many":n}` | Lyrics files changed (edited, fetched, deleted, a run), sent together once a second |
| `lyrics_job` | `{"kind":"run\|index","state","done","total"}` | A lyrics run (admins) or the folder read (everyone): new states at once, progress every two seconds; `idle`/`done`/`error` at the end |
| `import` | `{"id","state"?,"seen","imported"}` | History import progress |

A comment line every 20 seconds keeps proxies from closing the stream, and the sign-in behind it is checked again
then — signing out, deleting the token or the account ends the stream with `event: unauthorized` (at once for the
first two). A stream that can't keep up (64 events queued) is closed rather than waited for; the browser reconnects
and the `hello` tells the page to fetch again. At most 16 streams per person.

Subsonic/OpenSubsonic has no push channel, so phone and car apps don't get these; what they change still reaches
the web at once.

## Subsonic apps (`/rest/*`)

Pocket Music answers the Subsonic API at `/rest/…` for phone, car and desktop apps (Amperfy, play:Sub, Symfonium,
Substreamer, Feishin…). An app signs in with the person's **app login** — a user name and a generated password
from Settings → Phone & car apps (token `t`+`s`, plain `p`/`enc:` or an OpenSubsonic `apiKey` = a `pmu_` token, or the token Pocket Core gave a paired phone — that is how Pocket Homelab signs in), never
their music server password. Every call is passed to the music server with the person's own account; `scrobble`
also lands in their history (device = the app's name) and "now playing" shows the app as a device. Ten wrong
passwords in 15 minutes lock a user name for a while.

| | |
|---|---|
| `GET /subsonic` | Your app login: user name, when it was made and last used, by which app |
| `POST /subsonic/password {"username"}` | Make or renew the app password (returned once); the user name is optional |
| `DELETE /subsonic` | Turn app sign-in off |

## Pocket Core app links

Other Pocket apps may act for a person (who allows it in Pocket Core) with these scopes:

- `listening:read` — `GET /dashboard`, `/history`, `/stats`, `/recap`, `/devices`, `/day/{date}`.
- `playlists:write` — `GET /search`, `/genres`, `/playlists`, `/songs|albums|artists|playlists/{id}`, `/cover/{id}`,
  `POST /playlists`, `PUT /playlists/{id}`.
- `pocket:search`, `pocket:day`, `pocket:widget` — each opens its one route below, for reading, and nothing else.

Events published on the Core bus (each with `user_email`): `music.loved`, `music.playlist_created`,
`music.album_requested`, `music.artist_requested`, `music.album_arrived`, `music.mix_made`.

### For Pocket Search, Pocket Day and Pocket Hub

Pocket Music says in its manifest what the apps that bring the box together may ask it (shelf `Media`), and answers
in the shape every Pocket app uses ([capabilities](https://github.com/abjelosevic88/pocket-homelab-core/blob/main/docs/capabilities.md)).
A person signed in here can call the same routes. None of them plays a song, records a play or touches a playlist.

| | |
|---|---|
| `GET /pocket/search?q=&limit=` | Albums, artists and songs by name, the best match first: `{"items":[{"id":"album:…\|artist:…\|song:…","title","snippet","kind","url","score"}]}`. An album's line is its artist and year, a song's its artist, album and length; a song opens in its album. The same lookup as `GET /search` (the index, and the music server while the index is still empty). No music server account answers an empty list |
| `GET /pocket/day/{YYYY-MM-DD}?tz=<IANA zone>` | The songs listened to that day, each once: `{"date","summary","items":[{"id","time","title","sub","minutes","qty","url","image"}],"metrics"}` — `time` is the first play, `minutes` the time the song got, `qty` its plays, `sub` the artist. The minutes add up to the day's listening; past 199 songs the rest share one last line. Read from the plays kept here, never from the music server |
| `GET /pocket/widget` | What plays now (when a device reported it here) or the last song played, the five songs played last and today's and the last seven days' listening: `{"line","metrics","items":[{"id","title","detail","url"}],"url"}`. Read from the plays kept here |

## Listed fields for analysis (`pocket:records`)

Pocket Insights (or another reader that only analyses) reads `GET /api/v1/pocket/records` with its own scope `pocket:records` (Pocket Core, `docs/records.md`), as the person the link acts for, cut down in the app to these fields:

| Kind | Fields |
|---|---|
| `listen` | `id`, `song_id`, `title`, `artist`, `artist_id`, `album`, `album_id`, `genre`, `duration` (seconds), `played_at`, `ms_played`, `source`, `created_at` |
| `favourite` (loved songs) | `id` (the song), `title`, `artist`, `artist_id`, `album`, `album_id`, `genre`, `year`, `duration`, `starred_at`, `rating` |
| `playlist` (smart playlists) | `id`, `name`, `song_count`, `duration`, `refreshed_at`, `created_at`, `updated_at` |

Never the device, file paths, lyrics, or a playlist's description or rules. `meta` carries `app` (`pocket-music`), `version` and the contract version `schema_version` (`1`). The scope opens this route only; it does not open the export, and `move:export` does not open this route.

## Homepage widget

```yaml
- Music:
    href: https://music.example.com
    icon: https://music.example.com/favicon.svg
    widget:
      type: customapi
      url: https://music.example.com/api/v1/dashboard
      headers: { Authorization: Bearer pmu_… }
      mappings:
        - { field: now_playing, label: Playing }
        - { field: minutes_today, label: Today, suffix: min }
        - { field: top_artist_week, label: Top this week }
        - { field: streak, label: Streak, suffix: days }
```
