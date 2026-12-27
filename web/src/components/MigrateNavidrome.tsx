// One-click migration / import from an existing Navidrome (or Subsonic) server
// into Pocket Music's built-in Pocket library: pulls playlists, loves, ratings,
// relinks listening history and refreshes smart playlists. Navidrome is never modified.
import React, { useEffect, useState } from 'react'
import { api } from '../lib/api'
import { V1 } from '../lib/music'
import { Icon } from './icons'
import { Field, Modal, Spinner, errMsg, useToast } from './ui'

interface Preview {
  ready: boolean
  detail?: string
  connected_navidrome?: boolean
  music_dir?: string
  playlists?: number
  starred_songs?: number
  starred_albums?: number
  starred_artists?: number
  rated?: number
  listens?: number
  smart_playlists?: number
}

interface MigrateReport {
  ok: boolean
  songs: number
  playlists_migrated: number
  playlist_tracks_matched: number
  playlist_tracks_missing: number
  stars_migrated: number
  ratings_migrated: number
  listens_relinked: number
  smart_refreshed: number
}

export function MigrateNavidromeModal({ onClose, onDone }: { onClose: () => void; onDone?: () => void }) {
  const { toast } = useToast()
  const [preview, setPreview] = useState<Preview | null>(null)
  const [url, setUrl] = useState('')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [report, setReport] = useState<MigrateReport | null>(null)

  useEffect(() => {
    api.get<Preview>(`${V1}/migrate/navidrome/preview`).then(setPreview).catch(e => setErr(errMsg(e)))
  }, [])

  const needsCreds = Boolean(preview && !preview.connected_navidrome)

  const run = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy) return
    setBusy(true); setErr('')
    try {
      const body = needsCreds ? { url: url.trim(), username: username.trim(), password } : {}
      const r = await api.post<MigrateReport>(`${V1}/migrate/navidrome`, body)
      setReport(r)
      toast('Moved to Pocket library')
      window.dispatchEvent(new CustomEvent('pmu:synced'))
      window.dispatchEvent(new CustomEvent('pmu:playlists'))
      onDone?.()
    } catch (e2) {
      setErr(errMsg(e2))
    } finally {
      setBusy(false)
    }
  }

  const totalStars = (preview?.starred_songs || 0) + (preview?.starred_albums || 0) + (preview?.starred_artists || 0)

  return (
    <Modal title={preview?.connected_navidrome ? 'Move from Navidrome to Pocket library' : 'Import from Navidrome'} onClose={onClose}>
      {err && <div className="callout danger mb-s"><Icon name="alert" size={15} /><span>{err}</span></div>}
      {preview && !preview.ready && <div className="callout warn mb-s"><Icon name="alert" size={15} /><span>{preview.detail}</span></div>}

      {report ? (
        <div className="stack">
          <div className="callout">
            <Icon name="check-circle" size={16} />
            <div>
              <b>Done! You are now on Pocket Music’s built-in library.</b>
              <p className="muted small" style={{ margin: '4px 0 0' }}>Your Navidrome server was not modified — you can keep it as a backup or turn it off.</p>
            </div>
          </div>
          <dl className="set-dl">
            <div><dt>Songs indexed</dt><dd>{report.songs.toLocaleString()}</dd></div>
            <div><dt>Playlists moved</dt><dd>{report.playlists_migrated} ({report.playlist_tracks_matched} tracks matched{report.playlist_tracks_missing > 0 ? `, ${report.playlist_tracks_missing} not found in folder` : ''})</dd></div>
            <div><dt>Loves moved</dt><dd>{report.stars_migrated}</dd></div>
            {report.ratings_migrated > 0 && <div><dt>Ratings moved</dt><dd>{report.ratings_migrated}</dd></div>}
            {report.listens_relinked > 0 && <div><dt>Plays relinked</dt><dd>{report.listens_relinked}</dd></div>}
            {report.smart_refreshed > 0 && <div><dt>Smart playlists</dt><dd>{report.smart_refreshed} refreshed</dd></div>}
          </dl>
          <div className="row" style={{ justifyContent: 'flex-end' }}>
            <button type="button" className="btn primary" onClick={onClose}>Done</button>
          </div>
        </div>
      ) : (
        <form className="stack" onSubmit={run}>
          <p className="muted small" style={{ margin: 0 }}>
            Pocket Music copies your <b>playlists, loves, ratings and listening history</b> from Navidrome into its built-in library and switches you over in one step. Make sure your music folder (<code>{preview?.music_dir || '/music'}</code>) points to the same files Navidrome reads. Your Navidrome server is never changed.
          </p>

          {preview?.connected_navidrome && (
            <dl className="set-dl">
              <div><dt>Playlists to move</dt><dd>{preview.playlists ?? 0}</dd></div>
              <div><dt>Loves to move</dt><dd>{totalStars}</dd></div>
              {(preview.rated ?? 0) > 0 && <div><dt>Ratings to move</dt><dd>{preview.rated}</dd></div>}
              {(preview.listens ?? 0) > 0 && <div><dt>Plays to relink</dt><dd>{preview.listens}</dd></div>}
              {(preview.smart_playlists ?? 0) > 0 && <div><dt>Smart playlists</dt><dd>{preview.smart_playlists}</dd></div>}
            </dl>
          )}

          {needsCreds && (
            <div className="stack">
              <Field label="Navidrome server address" help="e.g. http://navidrome:4533 or https://music.example.com">
                <input value={url} onChange={e => setUrl(e.target.value)} placeholder="https://music.example.com" required disabled={busy} />
              </Field>
              <div className="two-col">
                <Field label="Username">
                  <input value={username} onChange={e => setUsername(e.target.value)} autoComplete="username" required disabled={busy} />
                </Field>
                <Field label="Password">
                  <input type="password" value={password} onChange={e => setPassword(e.target.value)} autoComplete="current-password" required disabled={busy} />
                </Field>
              </div>
            </div>
          )}

          {busy && (
            <div className="row small">
              <Spinner />
              <span>Reading your Navidrome playlists &amp; loves, scanning your music folder, and switching over…</span>
            </div>
          )}

          <div className="row" style={{ justifyContent: 'flex-end' }}>
            <button type="button" className="btn" onClick={onClose} disabled={busy}>Cancel</button>
            <button type="submit" className="btn primary" disabled={busy || !preview || !preview.ready || (needsCreds && (!url.trim() || !username.trim() || !password))}>
              {busy ? <Spinner /> : <Icon name="server" size={15} />}
              {busy ? 'Migrating…' : (preview?.connected_navidrome ? 'Move to Pocket library' : 'Import from Navidrome')}
            </button>
          </div>
        </form>
      )}
    </Modal>
  )
}
