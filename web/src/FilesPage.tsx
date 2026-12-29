import { ChevronLeft, ChevronRight, CloudOff, FolderInput, FolderPen, ImageOff, LayoutGrid, List, Play, Search, SearchX, Trash2, Upload, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { api, type CdnFile, type Folder } from './api'
import { DeleteDialog, DetailDialog, FoldersDialog, MoveDialog } from './dialogs'
import { formatDate, formatSize, formatType, isVideo } from './format'
import { setQuery, useLoad, useRoute } from './hooks'
import { Blank, Button, CopyButton, ErrorText, IconButton, inputClass } from './ui'

const perPage = 48
const viewKey = 'arcdn-view'
type Open = 'delete' | 'move' | 'folders' | null

export function FilesPage({ version, onPick }: { version: number; onPick: () => void }) {
  const { query } = useRoute()
  const [view, setView] = useState(() => (localStorage.getItem(viewKey) === 'list' ? 'list' : 'grid'))
  const [selected, setSelected] = useState<ReadonlyMap<string, CdnFile>>(new Map())
  const [detail, setDetail] = useState<CdnFile | null>(null)
  const [open, setOpen] = useState<Open>(null)

  const page = Math.max(1, Number(query.get('page')) || 1)
  const params = new URLSearchParams({ page: String(page), per_page: String(perPage) })
  for (const k of ['q', 'type', 'folder']) if (query.get(k)) params.set(k, query.get(k)!)
  const filtered = ['q', 'type', 'folder'].some((k) => query.get(k))

  const files = useLoad(() => api.files(params), `${params} ${version}`)
  const folders = useLoad(api.folders, String(version))
  const total = files.data?.total ?? 0
  const pages = Math.max(1, Math.ceil(total / perPage))

  // Halaman terakhir bisa hilang setelah penghapusan.
  useEffect(() => {
    if (files.data && !files.loading && page > pages) setQuery({ page: pages > 1 ? String(pages) : '' }, true)
  }, [files.data, files.loading, page, pages])

  // Pilihan hanya berlaku untuk file yang sedang terlihat.
  const viewed = `${query}`
  useEffect(() => setSelected(new Map()), [viewed])

  const changeView = (v: 'grid' | 'list') => {
    localStorage.setItem(viewKey, v)
    setView(v)
  }
  const toggle = (file: CdnFile) => {
    const next = new Map(selected)
    if (!next.delete(file.id)) next.set(file.id, file)
    setSelected(next)
  }
  const refresh = () => {
    void files.reload()
    void folders.reload()
  }
  const finish = () => {
    setOpen(null)
    setDetail(null)
    setSelected(new Map())
    refresh()
  }

  const list = files.data?.files ?? []
  const targets = detail ? [detail] : [...selected.values()]

  return (
    <>
      <h1 className="sr-only">File</h1>
      <Toolbar query={query} folders={folders.data ?? []} view={view} onView={changeView} onFolders={() => setOpen('folders')} />

      {selected.size > 0 && (
        <div className="appear sticky top-15 z-10 -mx-4 mb-3 flex items-center gap-1 bg-ink px-2 py-1.5 text-white sm:mx-0 sm:rounded-lg">
          <IconButton label="Batal memilih" icon={X} className="hover:bg-white/15" onClick={() => setSelected(new Map())} />
          <span role="status" className="mr-auto font-medium">
            {selected.size} dipilih
          </span>
          {selected.size < list.length && (
            <button type="button" className="min-h-11 rounded-lg px-3 font-medium hover:bg-white/15" onClick={() => setSelected(new Map(list.map((f) => [f.id, f])))}>
              Semua
            </button>
          )}
          <IconButton label="Pindahkan" icon={FolderInput} className="hover:bg-white/15" onClick={() => setOpen('move')} />
          <IconButton label="Hapus" icon={Trash2} className="hover:bg-white/15" onClick={() => setOpen('delete')} />
        </div>
      )}

      {files.data && files.error && (
        <div className="mb-3 flex items-center gap-3">
          <ErrorText>{files.error}</ErrorText>
          <Button onClick={refresh}>Coba lagi</Button>
        </div>
      )}
      {!files.data && files.error ? (
        <Blank icon={CloudOff} title="File gagal dimuat" text={files.error}>
          <Button onClick={refresh}>Coba lagi</Button>
        </Blank>
      ) : !files.data ? (
        <Loading view={view} />
      ) : list.length === 0 ? (
        page > pages ? (
          <Loading view={view} />
        ) : filtered ? (
          <Blank icon={SearchX} title="Tidak ada yang cocok" text="Ubah kata pencarian atau filternya.">
            <Button onClick={() => setQuery({ q: '', type: '', folder: '', page: '' })}>Hapus filter</Button>
          </Blank>
        ) : (
          <Blank icon={Upload} title="Belum ada file" text="Pilih gambar atau video, seret ke halaman ini, atau tempel dari clipboard.">
            <Button kind="solid" onClick={onPick}>
              Pilih file
            </Button>
          </Blank>
        )
      ) : (
        <ul
          aria-busy={files.loading}
          className={view === 'grid' ? 'grid grid-cols-2 gap-x-3 gap-y-4 sm:grid-cols-[repeat(auto-fill,minmax(180px,1fr))]' : 'border-t border-line'}
        >
          {list.map((f) => {
            const props = { file: f, selected: selected.has(f.id), selecting: selected.size > 0, onToggle: () => toggle(f), onOpen: () => setDetail(f) }
            return view === 'grid' ? <Tile key={f.id} {...props} /> : <Row key={f.id} {...props} />
          })}
        </ul>
      )}

      {pages > 1 && page <= pages && (
        <nav aria-label="Halaman" className="mt-6 flex items-center justify-center gap-2">
          <IconButton label="Halaman sebelumnya" icon={ChevronLeft} disabled={page <= 1} onClick={() => goTo(page - 1)} />
          <span className="px-2 tabular-nums">
            {page} dari {pages}
          </span>
          <IconButton label="Halaman berikutnya" icon={ChevronRight} disabled={page >= pages} onClick={() => goTo(page + 1)} />
        </nav>
      )}

      {detail && <DetailDialog file={detail} onClose={() => setDetail(null)} onMove={() => setOpen('move')} onDelete={() => setOpen('delete')} />}
      {open === 'delete' && <DeleteDialog files={targets} onClose={() => setOpen(null)} onDone={finish} />}
      {open === 'move' && <MoveDialog files={targets} folders={folders} onClose={() => setOpen(null)} onDone={finish} />}
      {open === 'folders' && <FoldersDialog folders={folders} onClose={() => setOpen(null)} onChange={refresh} />}
    </>
  )
}

function goTo(page: number) {
  setQuery({ page: page > 1 ? String(page) : '' })
  scrollTo({ top: 0 })
}

type ToolbarProps = { query: URLSearchParams; folders: Folder[]; view: string; onView: (v: 'grid' | 'list') => void; onFolders: () => void }

function Toolbar({ query, folders, view, onView, onFolders }: ToolbarProps) {
  const applied = query.get('q') ?? ''
  const [text, setText] = useState(applied)
  const sent = useRef(applied)

  // Ikuti perubahan dari luar, misalnya tombol kembali.
  useEffect(() => {
    if (applied !== sent.current) {
      sent.current = applied
      setText(applied)
    }
  }, [applied])
  useEffect(() => {
    const q = text.trim()
    if (q === sent.current) return
    const timer = setTimeout(() => {
      sent.current = q
      setQuery({ q, page: '' }, true)
    }, 300)
    return () => clearTimeout(timer)
  }, [text])

  const type = query.get('type') ?? ''
  const folder = query.get('folder') ?? ''
  return (
    <div className="mb-4 flex flex-wrap gap-2">
      <div className="relative w-full lg:w-auto lg:flex-1">
        <Search size={18} className="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2" aria-hidden />
        <input type="search" aria-label="Cari nama file" placeholder="Cari nama file" value={text} onChange={(e) => setText(e.target.value)} className={`${inputClass} h-full pl-10`} />
      </div>
      <div role="group" aria-label="Tipe file" className="flex rounded-lg border border-line p-px max-sm:w-full">
        {[
          ['', 'Semua'],
          ['image', 'Gambar'],
          ['video', 'Video'],
        ].map(([value, label]) => (
          <button
            key={value}
            type="button"
            aria-pressed={type === value}
            onClick={() => setQuery({ type: value, page: '' })}
            className="min-h-11 flex-1 rounded-[7px] px-4 text-[15px] font-medium transition-colors hover:bg-soft aria-pressed:bg-ink aria-pressed:text-white"
          >
            {label}
          </button>
        ))}
      </div>
      <div className="flex min-w-0 flex-1 gap-2 lg:flex-none">
        <select aria-label="Folder" value={folder} onChange={(e) => setQuery({ folder: e.target.value, page: '' })} className={`${inputClass} lg:w-52`}>
          <option value="">Semua folder</option>
          <option value="none">Tanpa folder</option>
          {folders.map((f) => (
            <option key={f.id} value={f.id}>
              {f.name} ({f.files})
            </option>
          ))}
        </select>
        <IconButton label="Kelola folder" icon={FolderPen} kind="outline" onClick={onFolders} />
        <IconButton
          label={view === 'grid' ? 'Tampilkan sebagai daftar' : 'Tampilkan sebagai grid'}
          icon={view === 'grid' ? List : LayoutGrid}
          kind="outline"
          onClick={() => onView(view === 'grid' ? 'list' : 'grid')}
        />
      </div>
    </div>
  )
}

/** Video hanya diwakili ikon, supaya membuka daftar tidak mengunduh isinya. */
function Thumb({ file, small }: { file: CdnFile; small?: boolean }) {
  const [broken, setBroken] = useState(false)
  if (isVideo(file)) return <Play size={small ? 18 : 28} strokeWidth={1.5} aria-hidden />
  if (broken) return <ImageOff size={small ? 18 : 28} strokeWidth={1.5} className="text-mute" aria-hidden />
  return <img src={file.url} alt="" loading="lazy" decoding="async" draggable={false} onError={() => setBroken(true)} className="size-full object-cover" />
}

type ItemProps = { file: CdnFile; selected: boolean; selecting: boolean; onToggle: () => void; onOpen: () => void }

function Checkbox({ file, selected, onToggle, className }: Pick<ItemProps, 'file' | 'selected' | 'onToggle'> & { className: string }) {
  return (
    <label className={`grid size-11 cursor-pointer place-items-center ${className}`}>
      <input type="checkbox" aria-label={`Pilih ${file.name}`} checked={selected} onChange={onToggle} className="size-5 accent-ink" />
    </label>
  )
}

function Tile({ file, selected, selecting, onToggle, onOpen }: ItemProps) {
  return (
    <li className="relative min-w-0">
      <button type="button" className="block w-full text-left" onClick={selecting ? onToggle : onOpen}>
        <span
          className={`grid aspect-square place-items-center overflow-hidden rounded-lg bg-soft transition-shadow ${selected ? 'ring-3 ring-ink' : 'hover:ring-1 hover:ring-ink'}`}
        >
          <Thumb file={file} />
        </span>
        <span className="mt-1.5 block truncate text-[15px] font-medium">{file.name}</span>
        <span className="block truncate text-sm text-mute">
          {formatType(file.mime)}, {formatSize(file.size)}
        </span>
      </button>
      <Checkbox file={file} selected={selected} onToggle={onToggle} className="absolute top-0 left-0" />
    </li>
  )
}

function Row({ file, selected, selecting, onToggle, onOpen }: ItemProps) {
  return (
    <li className={`flex items-center border-b border-line ${selected ? 'bg-soft' : ''}`}>
      <Checkbox file={file} selected={selected} onToggle={onToggle} className="shrink-0" />
      <button type="button" className="flex min-w-0 flex-1 items-center gap-3 py-2 text-left" onClick={selecting ? onToggle : onOpen}>
        <span className="grid size-11 shrink-0 place-items-center overflow-hidden rounded bg-soft">
          <Thumb file={file} small />
        </span>
        <span className="min-w-0 flex-1">
          <span className="block truncate text-[15px] font-medium">{file.name}</span>
          <span className="block truncate text-sm text-mute">
            {formatSize(file.size)}, {formatDate(file.created_at)}
          </span>
        </span>
        {file.folder && <span className="max-w-48 truncate text-sm text-mute max-sm:hidden">{file.folder}</span>}
      </button>
      <CopyButton kind="plain" label={`Salin URL ${file.name}`} text={file.url} />
    </li>
  )
}

function Loading({ view }: { view: string }) {
  return (
    <div role="status" aria-label="Memuat file" className={view === 'grid' ? 'pulse grid grid-cols-2 gap-3 sm:grid-cols-[repeat(auto-fill,minmax(180px,1fr))]' : 'pulse flex flex-col gap-2'}>
      {Array.from({ length: 8 }, (_, i) => (
        <div key={i} className={`rounded-lg bg-soft ${view === 'grid' ? 'aspect-square' : 'h-15'}`} />
      ))}
    </div>
  )
}

