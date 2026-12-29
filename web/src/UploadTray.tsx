import { Check, ChevronDown, ChevronUp, RotateCw, X } from 'lucide-react'
import { useState, useSyncExternalStore } from 'react'
import { formatSize } from './format'
import { CopyButton, IconButton } from './ui'
import type { Upload, UploadQueue } from './uploads'

export function UploadTray({ queue }: { queue: UploadQueue }) {
  const items = useSyncExternalStore(queue.subscribe, queue.snapshot)
  const [open, setOpen] = useState(true)
  if (items.length === 0) return null

  const done = items.filter((u) => u.status === 'done')
  const failed = items.filter((u) => u.status === 'failed').length
  const active = items.length - done.length - failed
  const title = active
    ? `Mengunggah ${done.length + failed + 1} dari ${items.length}`
    : failed
      ? `${done.length} selesai, ${failed} gagal`
      : `${done.length} file selesai`

  return (
    <section
      aria-label="Upload"
      className="appear fixed inset-x-0 bottom-0 z-30 border-t border-line bg-white pb-[env(safe-area-inset-bottom)] shadow-[0_-4px_24px_rgb(0_0_0/0.08)] sm:right-4 sm:bottom-4 sm:left-auto sm:w-96 sm:rounded-xl sm:border sm:pb-0"
    >
      <header className="flex items-center gap-1 py-1.5 pr-2 pl-4">
        <h2 role="status" className="min-w-0 flex-1 truncate font-semibold">
          {title}
        </h2>
        <IconButton label={open ? 'Ciutkan' : 'Buka daftar upload'} icon={open ? ChevronDown : ChevronUp} aria-expanded={open} onClick={() => setOpen(!open)} />
        {!active && <IconButton label="Tutup daftar upload" icon={X} onClick={() => queue.clear()} />}
      </header>
      {open && (
        <>
          <ul className="max-h-[45dvh] overflow-y-auto border-t border-line">
            {items.map((u) => (
              <Row key={u.id} upload={u} queue={queue} />
            ))}
          </ul>
          {!active && done.length > 1 && (
            <div className="border-t border-line p-2">
              <CopyButton kind="solid" className="w-full" label="Salin semua URL" text={done.map((u) => u.result!.file.url).join('\n')}>
                Salin {done.length} URL
              </CopyButton>
            </div>
          )}
        </>
      )}
    </section>
  )
}

function Row({ upload: u, queue }: { upload: Upload; queue: UploadQueue }) {
  const percent = Math.round(u.progress * 100)
  const detail = {
    queued: 'Menunggu',
    sending: `${percent}% dari ${formatSize(u.size)}`,
    saving: 'Menyimpan ke storage',
    done: u.result?.duplicate ? 'Sudah pernah diunggah' : formatSize(u.size),
    failed: u.error,
  }[u.status]

  return (
    <li className="flex items-center gap-1 py-1.5 pr-2 pl-4 not-first:border-t not-first:border-line">
      <div className="min-w-0 flex-1">
        <p className="truncate text-[15px] font-medium">{u.name}</p>
        <p className="flex items-center gap-1 text-sm text-mute">
          {u.status === 'done' && <Check size={14} className="shrink-0" aria-hidden />}
          <span className="min-w-0">{detail}</span>
        </p>
        {(u.status === 'sending' || u.status === 'saving') && (
          <div role="progressbar" aria-label={`Progres ${u.name}`} aria-valuenow={percent} className="mt-1 h-1 overflow-hidden rounded-full bg-line">
            <div className={`h-full origin-left bg-ink transition-transform ${u.status === 'saving' ? 'pulse' : ''}`} style={{ transform: `scaleX(${u.progress})` }} />
          </div>
        )}
      </div>
      {u.status === 'failed' && u.retryable && <IconButton label={`Coba lagi ${u.name}`} icon={RotateCw} onClick={() => queue.retry(u.id)} />}
      {u.status === 'done' ? (
        <CopyButton kind="plain" label={`Salin URL ${u.name}`} text={u.result!.file.url} />
      ) : (
        <IconButton label={u.status === 'failed' ? `Hapus ${u.name} dari daftar` : `Batalkan ${u.name}`} icon={X} onClick={() => queue.remove(u.id)} />
      )}
    </li>
  )
}
