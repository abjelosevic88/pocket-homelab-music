import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { api } from '../lib/api'
import { useApp } from '../lib/app-context'
import { V1, longDuration, tz } from '../lib/music'
import { player } from '../lib/player-react'
import type { Home as HomeT, Mix, Song } from '../lib/types'
import { Icon } from '../components/icons'
import { AlbumCard, ArtistCard, Cover, MixCard, Shelf } from '../components/music'
import { openCreate, shuffleLibrary } from '../components/Layout'
import { MigrateNavidromeModal } from '../components/MigrateNavidrome'
import { Loading, errMsg, useAsync, useToast } from '../components/ui'
import { isLibraryChange, useLiveRefresh } from '../lib/live'

export async function playMix(m: Pick<Mix, 'key' | 'name'>) {
  const r = await api.get<{ mix: Mix; songs: Song[] }>(`${V1}/mixes/${m.key}`)
  player.playSongs(r.songs, 0, { kind: 'mix', name: r.mix.name, link: `/mixes/${m.key}` })
}

function greeting() {
  const h = new Date().getHours()
  return h < 5 ? 'Good night' : h < 12 ? 'Good morning' : h < 18 ? 'Good afternoon' : 'Good evening'
}

export default function Home() {
  const { user } = useApp()
  const { toast } = useToast()
  const { data: h, error, reload } = useAsync(() => api.get<HomeT>(`${V1}/home?tz=${tz()}`), [])
  useEffect(() => {
    const r = () => reload()
    window.addEventListener('pmu:synced', r)
    return () => window.removeEventListener('pmu:synced', r)
  }, [reload])
  // plays (here, another tab, a phone app), stars and playlists change what Home shows
  useLiveRefresh(ev => ev.type === 'listens' || ev.type === 'playlists' || isLibraryChange(ev), reload, 600)
  if (error) return <div className="callout danger"><Icon name="alert" size={15} />{error}</div>
  if (!h) return <Loading />
  const first = (user?.name || '').split(' ')[0]
  if (h.not_connected) return <NotConnected message={h.not_connected} />
  if (!h.sync.synced_at) return <FirstSync progress={h.sync.progress} error={h.sync.error} />
  if (h.totals.songs === 0) return <EmptyLibrary mode={h.mode} musicDir={h.music_dir} canUpload={user?.role === 'admin' && !!h.upload_ready} onScan={() => api.post(`${V1}/sync?scan=1`).then(() => toast('Scanning music folder')).catch(e => toast(errMsg(e), 'err'))} onMigrated={reload} />
  const t = h.today
  return (
    <div className="home">
      <header className="home-hero">
        <div className="grow">
          <h1>{greeting()}{first ? `, ${first}` : ''}</h1>
          <p className="muted">
            {t && t.plays > 0 ? <>{longDuration(t.seconds)} of music today</> : <>{h.totals.albums.toLocaleString()} albums · {h.totals.songs.toLocaleString()} songs · {longDuration(h.totals.seconds)} of music</>}
            {h.streak && h.streak.current > 1 && <> · <span className="streak"><Icon name="zap" size={13} />{h.streak.current}-day streak</span></>}
          </p>
        </div>
        <div className="row wrap">
          <button type="button" className="btn" onClick={() => shuffleLibrary().catch(e => toast(errMsg(e), 'err'))}><Icon name="shuffle" size={16} />Shuffle all</button>
          <button type="button" className="btn primary" onClick={() => openCreate('mix')}><Icon name="sparkles" size={16} />Make a mix</button>
        </div>
      </header>

      {h.mixes && h.mixes.length > 0 && (
        <Shelf title="Made for you" sub="New every day, from what you play" to="/mixes">
          {h.mixes.map(m => <MixCard key={m.key} m={m} onPlay={() => playMix(m).catch(e => toast(errMsg(e), 'err'))} />)}
        </Shelf>
      )}
      {h.jump_back && h.jump_back.length > 0 && <Shelf title="Jump back in" to="/history">{h.jump_back.map(a => <AlbumCard key={a.id} a={a} />)}</Shelf>}
      {h.requests && h.requests.some(r => r.state === 'arrived') && (
        <Shelf title="Just arrived" sub="Albums you asked for" to="/requests">
          {h.requests.filter(r => r.state === 'arrived').map(r => (
            <Link key={r.id} to={`/requests`} className="card-tile"><span className="tile-art"><Cover src={r.cover_url} label={r.album} /></span><span className="tile-title ellipsis">{r.album}</span><span className="tile-sub ellipsis">{r.artist}</span></Link>
          ))}
        </Shelf>
      )}
      {h.recently_added && h.recently_added.length > 0 && <Shelf title="Recently added" to="/albums?sort=added">{h.recently_added.map(a => <AlbumCard key={a.id} a={a} />)}</Shelf>}
      {h.top_artists && h.top_artists.length > 0 && (
        <Shelf title="Your top artists" sub="The last 30 days" to="/stats">
          {h.top_artists.filter(a => a.artist_id || a.key).map(a => <ArtistCard key={a.key || a.name} a={{ id: a.artist_id || a.key, name: a.name }} sub={`${a.plays} plays`} />)}
        </Shelf>
      )}
      {h.on_this_day && h.on_this_day.length > 0 && <Shelf title="On this day" sub="What you played on this date in earlier years">{h.on_this_day.map(a => <AlbumCard key={a.id} a={a} />)}</Shelf>}
      {h.rediscover && h.rediscover.length > 0 && <Shelf title="Rediscover" sub="Albums you loved and haven't played in half a year">{h.rediscover.map(a => <AlbumCard key={a.id} a={a} sub={`${a.artist} · ${a.plays} plays`} />)}</Shelf>}
      {h.never_played && h.never_played.length > 0 && <Shelf title="Never played" sub="From your own shelves, picked for today" to="/albums?unplayed=1&sort=random">{h.never_played.map(a => <AlbumCard key={a.id} a={a} />)}</Shelf>}
    </div>
  )
}

export function NotConnected({ message }: { message: string }) {
  return (
    <div className="empty big">
      <span className="empty-ico"><Icon name="server" size={22} /></span>
      <h3>Connect your music library</h3>
      <p className="muted" style={{ maxWidth: 460 }}>{message}</p>
      <p className="muted small" style={{ maxWidth: 460 }}>Use Pocket Music’s built-in library straight from your music folder, or connect your own Navidrome / Subsonic account.</p>
      <Link to="/settings/library" className="btn primary"><Icon name="settings" size={15} />Settings → Library</Link>
    </div>
  )
}

function EmptyLibrary({ mode, musicDir, canUpload, onScan, onMigrated }: { mode?: string; musicDir?: string; canUpload: boolean; onScan: () => void; onMigrated: () => void }) {
  const [migrateOpen, setMigrateOpen] = useState(false)
  return (
    <div className="empty big">
      <span className="empty-ico"><Icon name="music" size={22} /></span>
      <h3>Your library is empty</h3>
      <p className="muted" style={{ maxWidth: 500 }}>
        {mode === 'native'
          ? <>Pocket Music’s built-in library is ready. Upload audio files here, import your playlists &amp; loves from Navidrome, add another music folder, or copy albums into <code>{musicDir || '/music'}</code>.</>
          : <>No songs found yet. Add albums to your music folder and scan, or move your playlists &amp; loves from Navidrome into Pocket Music’s built-in library.</>}
      </p>
      <div className="row wrap" style={{ justifyContent: 'center' }}>
        {canUpload && <button type="button" className="btn primary" onClick={() => openCreate('upload')}><Icon name="upload" size={15} />Upload music</button>}
        <button type="button" className={`btn ${canUpload ? '' : 'primary'}`} onClick={() => setMigrateOpen(true)}><Icon name="server" size={15} />Import from Navidrome</button>
        {canUpload && <button type="button" className="btn" onClick={() => openCreate('link')}><Icon name="link" size={15} />Add from a link</button>}
        <button type="button" className="btn" onClick={onScan}><Icon name="refresh" size={15} />Scan now</button>
        <Link to="/settings/library" className="btn ghost"><Icon name="settings" size={15} />Music folders &amp; Settings</Link>
      </div>
      {migrateOpen && <MigrateNavidromeModal onClose={() => setMigrateOpen(false)} onDone={onMigrated} />}
    </div>
  )
}

function FirstSync({ progress, error }: { progress: number; error: string }) {
  return (
    <div className="empty big">
      <span className="empty-ico"><Icon name="disc" size={22} /></span>
      <h3>{error ? 'Your library could not be read' : 'Reading your library…'}</h3>
      {error ? <p className="muted">{error}</p> : <>
        <p className="muted" style={{ maxWidth: 440 }}>Every album, artist and song your account can see is copied into a small index, so browsing, search, mixes and stats are instant. It takes a few seconds per ten thousand songs.</p>
        <div className="sync-bar"><span style={{ width: `${Math.max(4, progress)}%` }} /></div>
      </>}
      {error && <Link to="/settings/library" className="btn">Settings → Library</Link>}
    </div>
  )
}
