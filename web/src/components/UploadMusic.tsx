// Upload music files (or whole album folders) directly into MUSIC_DIR.
// Works with both the built-in Pocket library and an optional Navidrome over the same folder.
import React, { useEffect, useRef, useState } from 'react'
import { api } from '../lib/api'
import { V1 } from '../lib/music'
import { fmtBytes } from '../lib/format'
import { Icon } from './icons'
import { Field, Modal, Spinner, errMsg, useToast } from './ui'

interface UploadStatus { ready: boolean; detail: string; music_dir: string; native: boolean }
interface UploadReply { uploaded?: { name: string; path: string }[]; skipped?: string[]; errors?: string[]; scanning?: boolean }

const ACCEPT = '.flac,.mp3,.m4a,.mp4,.aac,.opus,.ogg,.oga,.wav,.aiff,.aif,.wv,.ape,.dsf,.dff,.wma,.jpg,.jpeg,.png,.webp,.lrc'

export function UploadMusicModal({ onClose }: { onClose: () => void }) {
  const { toast } = useToast()
  const [status, setStatus] = useState<UploadStatus | null>(null)
  const [files, setFiles] = useState<File[]>([])
  const [artist, setArtist] = useState('')
  const [album, setAlbum] = useState('')
  const [year, setYear] = useState('')
  const [drag, setDrag] = useState(false)
  const [busy, setBusy] = useState(false)
  const [pct, setPct] = useState(0)
  const [result, setResult] = useState<UploadReply | null>(null)
  const [err, setErr] = useState('')
  const fileRef = useRef<HTMLInputElement>(null)
  const folderRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    api.get<UploadStatus>(`${V1}/upload/status`).then(setStatus).catch(e => setErr(errMsg(e)))
  }, [])

  const addFiles = (list: FileList | File[]) => {
    const incoming = Array.from(list).filter(f => f.size > 0)
    if (!incoming.length) return
    setResult(null)
    setErr('')
    setFiles(prev => {
      const seen = new Set(prev.map(f => `${f.name}:${f.size}:${f.lastModified}`))
      const next = [...prev]
      for (const f of incoming) {
        const k = `${f.name}:${f.size}:${f.lastModified}`
        if (!seen.has(k)) { seen.add(k); next.push(f) }
      }
      return next
    })
  }

  const totalBytes = files.reduce((a, f) => a + f.size, 0)

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!files.length || busy) return
    setBusy(true); setErr(''); setPct(0); setResult(null)
    const fd = new FormData()
    if (artist.trim()) fd.append('artist', artist.trim())
    if (album.trim()) fd.append('album', album.trim())
    if (year.trim()) fd.append('year', year.trim())
    for (const f of files) fd.append('file', f, f.name)

    try {
      const reply = await new Promise<UploadReply>((resolve, reject) => {
        const xhr = new XMLHttpRequest()
        xhr.open('POST', `${V1}/upload`)
        xhr.withCredentials = true
        xhr.upload.onprogress = ev => {
          if (ev.lengthComputable) setPct(Math.round((ev.loaded / ev.total) * 100))
        }
        xhr.onload = () => {
          let data: UploadReply & { error?: string } = {}
          try { data = JSON.parse(xhr.responseText || '{}') } catch {}
          if (xhr.status >= 200 && xhr.status < 300) resolve(data)
          else reject(new Error(data.error || `Upload failed (${xhr.status})`))
        }
        xhr.onerror = () => reject(new Error('Network error during upload'))
        xhr.send(fd)
      })
      setResult(reply)
      const n = reply.uploaded?.length || 0
      if (n > 0) {
        toast(`Added ${n} file${n === 1 ? '' : 's'} to your library`)
        window.dispatchEvent(new CustomEvent('pmu:synced'))
        setFiles([])
      }
    } catch (e2) {
      setErr(errMsg(e2))
    } finally {
      setBusy(false)
    }
  }

  const notReady = status && !status.ready

  return (
    <Modal title="Upload music" onClose={onClose} size="lg">
      {err && <div className="callout danger mb-s"><Icon name="alert" size={15} /><span>{err}</span></div>}
      {notReady && <div className="callout warn mb-s"><Icon name="alert" size={15} /><span>{status.detail}</span></div>}

      <form className="stack" onSubmit={submit}>
        <div
          onDragOver={e => { e.preventDefault(); setDrag(true) }}
          onDragLeave={() => setDrag(false)}
          onDrop={e => { e.preventDefault(); setDrag(false); if (e.dataTransfer.files) addFiles(e.dataTransfer.files) }}
          style={{
            border: `2px dashed ${drag ? 'var(--accent)' : 'var(--border)'}`,
            borderRadius: 'var(--r-md, 12px)',
            padding: '24px 16px',
            textAlign: 'center',
            background: drag ? 'var(--bg-subtle)' : 'transparent',
            transition: 'border-color 120ms, background 120ms',
          }}
        >
          <Icon name="upload" size={24} />
          <p style={{ margin: '8px 0 4px', fontWeight: 500 }}>Drop audio files or album covers here</p>
          <p className="muted small" style={{ margin: '0 0 12px' }}>
            FLAC, MP3, M4A, Opus, OGG, WAV, AIFF… Tags decide the artist and album folders automatically.
          </p>
          <div className="row wrap" style={{ justifyContent: 'center' }}>
            <button type="button" className="btn" disabled={busy || !!notReady} onClick={() => fileRef.current?.click()}>Choose files…</button>
            <button type="button" className="btn" disabled={busy || !!notReady} onClick={() => folderRef.current?.click()}>Choose folder…</button>
          </div>
          <input ref={fileRef} type="file" multiple accept={ACCEPT} hidden onChange={e => { if (e.target.files) addFiles(e.target.files); e.target.value = '' }} />
          <input ref={folderRef} type="file" multiple {...({ webkitdirectory: '', directory: '' } as Record<string, string>)} hidden onChange={e => { if (e.target.files) addFiles(e.target.files); e.target.value = '' }} />
        </div>

        {files.length > 0 && (
          <div className="stack" style={{ gap: 6 }}>
            <div className="row">
              <span className="small"><b>{files.length}</b> file{files.length === 1 ? '' : 's'} ({fmtBytes(totalBytes)})</span>
              <span className="spacer" />
              {!busy && <button type="button" className="link-btn small" onClick={() => setFiles([])}>Clear</button>}
            </div>
            <div style={{ maxHeight: 160, overflowY: 'auto', border: '1px solid var(--border)', borderRadius: 8, padding: '6px 10px' }}>
              {files.map((f, i) => (
                <div key={`${f.name}-${i}`} className="row small" style={{ padding: '2px 0' }}>
                  <span className="ellipsis grow">{f.name}</span>
                  <span className="muted tnum">{fmtBytes(f.size)}</span>
                </div>
              ))}
            </div>
          </div>
        )}

        <details>
          <summary className="small muted" style={{ cursor: 'pointer' }}>Optional: override artist / album folder for untagged files</summary>
          <div className="two-col" style={{ marginTop: 10 }}>
            <Field label="Artist"><input value={artist} onChange={e => setArtist(e.target.value)} placeholder="Read from tags" disabled={busy} /></Field>
            <Field label="Album"><input value={album} onChange={e => setAlbum(e.target.value)} placeholder="Read from tags" disabled={busy} /></Field>
          </div>
          <div style={{ marginTop: 8, maxWidth: 140 }}>
            <Field label="Year"><input value={year} onChange={e => setYear(e.target.value)} placeholder="e.g. 2024" inputMode="numeric" disabled={busy} /></Field>
          </div>
        </details>

        {busy && (
          <div className="stack" style={{ gap: 4 }}>
            <div className="row small"><Spinner /><span>{pct < 100 ? `Uploading… ${pct}%` : 'Indexing new tracks…'}</span></div>
            <div className="sync-bar"><span style={{ width: `${Math.max(4, pct)}%` }} /></div>
          </div>
        )}

        {result && (
          <div className="callout">
            <Icon name="check-circle" size={15} />
            <div className="stack" style={{ gap: 2 }}>
              <span>
                Uploaded <b>{result.uploaded?.length || 0}</b> file{(result.uploaded?.length || 0) === 1 ? '' : 's'}
                {result.skipped?.length ? ` · skipped ${result.skipped.length}` : ''}
                {result.errors?.length ? ` · ${result.errors.length} failed` : ''}.
              </span>
              {result.errors?.slice(0, 5).map((e, i) => <span key={i} className="danger-text small">{e}</span>)}
            </div>
          </div>
        )}

        {status?.music_dir && <p className="muted small">Files are saved into <code>{status.music_dir}</code>.</p>}

        <div className="row" style={{ justifyContent: 'flex-end' }}>
          <button type="button" className="btn" onClick={onClose}>{result && !files.length ? 'Done' : 'Cancel'}</button>
          <button type="submit" className="btn primary" disabled={busy || !files.length || !!notReady}>
            {busy ? <Spinner /> : <Icon name="upload" size={15} />}
            {busy ? 'Uploading…' : `Upload${files.length ? ` (${files.length})` : ''}`}
          </button>
        </div>
      </form>
    </Modal>
  )
}
