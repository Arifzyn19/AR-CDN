import { Check, ExternalLink, FolderInput, Pencil, Plus, RefreshCw, Trash2, X } from 'lucide-react'
import { useState } from 'react'
import { api, ApiError, type CdnFile, type Folder } from './api'
import { formatDateTime, formatSize, formatType, isVideo, toHtml, toMarkdown } from './format'
import { useAction, type useLoad } from './hooks'
import { Button, buttonClass, CopyButton, Dialog, ErrorText, IconButton, inputClass } from './ui'

type Folders = Pick<ReturnType<typeof useLoad<Folder[]>>, 'data' | 'error' | 'reload'>

const copyText = {
  done: 'Sudah ada',
  waiting: 'Sedang disalin',
  failing: 'Gagal, akan dicoba lagi',
  missing: 'Belum ada',
}

function SecondCopy({ file }: { file: CdnFile }) {
  const [state, setState] = useState(file.copy)
  const { busy, error, run } = useAction()
  return (
    <div className="flex flex-col gap-2">
      <p role="status" className="text-[15px]">
        <span className="text-mute">Salinan kedua:</span> {state && copyText[state]}
      </p>
      {state !== 'waiting' && (
        <Button icon={RefreshCw} busy={busy} className="self-start" onClick={() => run(async () => setState((await api.copyFile(file.id)).copy))}>
          {state === 'missing' ? 'Salin sekarang' : 'Salin ulang'}
        </Button>
      )}
      <ErrorText>{error}</ErrorText>
    </div>
  )
}

export function DetailDialog({ file, onClose, onMove, onDelete }: { file: CdnFile; onClose: () => void; onMove: () => void; onDelete: () => void }) {
  return (
    <Dialog title={file.name} onClose={onClose} wide>
      <div className="grid gap-5 md:grid-cols-[minmax(0,1fr)_18rem]">
        <div className="grid min-h-48 place-items-center overflow-hidden rounded-lg bg-soft">
          {isVideo(file) ? (
            <video src={file.url} controls playsInline preload="metadata" className="max-h-[60dvh] w-full" />
          ) : (
            <img src={file.url} alt={file.name} className="max-h-[60dvh] max-w-full object-contain" />
          )}
        </div>
        <div className="flex min-w-0 flex-col gap-5">
          <div className="flex flex-col gap-2">
            <CopyButton kind="solid" label="Salin URL" text={file.url}>
              Salin URL
            </CopyButton>
            <div className="grid grid-cols-2 gap-2">
              <CopyButton label="Salin Markdown" text={toMarkdown(file)}>
                Markdown
              </CopyButton>
              <CopyButton label="Salin HTML" text={toHtml(file)}>
                HTML
              </CopyButton>
            </div>
          </div>
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-[15px] [&_dd]:break-words [&_dt]:text-mute">
            <dt>Tipe</dt>
            <dd>{formatType(file.mime)}</dd>
            <dt>Ukuran</dt>
            <dd>{formatSize(file.size)}</dd>
            <dt>Diunggah</dt>
            <dd>{formatDateTime(file.created_at)}</dd>
            <dt>Folder</dt>
            <dd>{file.folder ?? 'Tanpa folder'}</dd>
          </dl>
          {file.copy && <SecondCopy file={file} />}
          <div className="flex gap-2 md:mt-auto">
            <a href={file.url} target="_blank" rel="noreferrer" aria-label="Buka di tab baru" title="Buka di tab baru" className={buttonClass('outline', true)}>
              <ExternalLink size={20} aria-hidden />
            </a>
            <IconButton label="Pindahkan" icon={FolderInput} kind="outline" onClick={onMove} />
            <IconButton label="Hapus" icon={Trash2} kind="outline" onClick={onDelete} />
          </div>
        </div>
      </div>
    </Dialog>
  )
}

export function DeleteDialog({ files, onClose, onDone }: { files: CdnFile[]; onClose: () => void; onDone: () => void }) {
  const [state, setState] = useState<{ step: 'ask' | 'busy' | 'result'; finished: number; failed: CdnFile[]; review: number; reason?: string }>({
    step: 'ask',
    finished: 0,
    failed: [],
    review: 0,
  })

  const remove = async (targets: CdnFile[]) => {
    let finished = 0
    let review = state.review
    let reason: string | undefined
    const failed: CdnFile[] = []
    setState({ step: 'busy', finished, failed, review })
    const waiting = [...targets]
    const worker = async () => {
      for (let file = waiting.shift(); file; file = waiting.shift()) {
        try {
          review += await api.deleteFile(file.id)
        } catch (e) {
          failed.push(file)
          reason = e instanceof ApiError ? e.message : undefined
        }
        setState((s) => ({ ...s, finished: ++finished }))
      }
    }
    await Promise.all([worker(), worker(), worker()])
    if (failed.length || review) setState({ step: 'result', finished, failed, review, reason })
    else onDone()
  }

  const what = files.length === 1 ? 'file ini' : `${files.length} file`
  return (
    <Dialog title={`Hapus ${what}?`} onClose={state.step === 'result' ? onDone : onClose} locked={state.step === 'busy'}>
      {state.step === 'result' ? (
        <div className="flex flex-col gap-4">
          {state.failed.length > 0 && (
            <ErrorText>{`${state.failed.length} file gagal dihapus. ${state.reason ?? ''}`}</ErrorText>
          )}
          {state.review > 0 && (
            <p>
              File sudah hilang dari CDN, tapi {state.review} bagiannya masih tertinggal di storage. Tinjau di server dengan perintah{' '}
              <strong>arcdn review list</strong>.
            </p>
          )}
          <div className="flex justify-end gap-2">
            <Button onClick={onDone}>Tutup</Button>
            {state.failed.length > 0 && (
              <Button kind="solid" onClick={() => remove(state.failed)}>
                Coba lagi
              </Button>
            )}
          </div>
        </div>
      ) : (
        <div className="flex flex-col gap-4">
          <p className="break-words">
            {files.length === 1 ? <strong>{files[0].name}</strong> : <strong>{files.length} file</strong>} akan dihapus permanen. Salinan di browser pengunjung
            dan cache CDN bisa bertahan sampai satu tahun.
          </p>
          <div className="flex justify-end gap-2">
            <Button onClick={onClose} disabled={state.step === 'busy'}>
              Batal
            </Button>
            <Button kind="solid" busy={state.step === 'busy'} onClick={() => remove(files)}>
              {state.step === 'busy' ? `${state.finished} dari ${files.length}` : `Hapus ${files.length} file`}
            </Button>
          </div>
        </div>
      )}
    </Dialog>
  )
}

export function MoveDialog({ files, folders, onClose, onDone }: { files: CdnFile[]; folders: Folders; onClose: () => void; onDone: () => void }) {
  const [target, setTarget] = useState<number | null>(files.length === 1 ? files[0].folder_id : null)
  const { busy, error, run } = useAction()
  const options = [{ id: null, name: 'Tanpa folder' }, ...(folders.data ?? [])]
  return (
    <Dialog title={`Pindahkan ${files.length} file`} onClose={onClose} locked={busy}>
      <div className="flex flex-col gap-4">
        <fieldset>
          <legend className="sr-only">Folder tujuan</legend>
          {options.map((f) => (
            <label key={f.id ?? 0} className="flex min-h-11 cursor-pointer items-center gap-3 rounded-lg px-2 hover:bg-soft">
              <input type="radio" name="folder" checked={target === f.id} onChange={() => setTarget(f.id)} className="size-5 shrink-0 accent-ink" />
              <span className="min-w-0 break-words">{f.name}</span>
            </label>
          ))}
        </fieldset>
        <NewFolder
          onCreate={async (folder) => {
            await folders.reload()
            setTarget(folder.id)
          }}
        />
        <ErrorText>{error ?? folders.error}</ErrorText>
        <div className="flex justify-end gap-2">
          <Button onClick={onClose}>Batal</Button>
          <Button
            kind="solid"
            busy={busy}
            onClick={() =>
              run(async () => {
                await api.moveFiles(
                  files.map((f) => f.id),
                  target,
                )
                onDone()
              })
            }
          >
            Pindahkan
          </Button>
        </div>
      </div>
    </Dialog>
  )
}

function NewFolder({ onCreate }: { onCreate: (folder: Folder) => Promise<void> }) {
  const [name, setName] = useState('')
  const { busy, error, run } = useAction()
  return (
    <form
      className="flex flex-col gap-2"
      onSubmit={(e) => {
        e.preventDefault()
        void run(async () => {
          await onCreate(await api.createFolder(name))
          setName('')
        })
      }}
    >
      <div className="flex gap-2">
        <input aria-label="Nama folder baru" placeholder="Folder baru" required maxLength={60} value={name} onChange={(e) => setName(e.target.value)} className={inputClass} />
        <Button type="submit" icon={Plus} busy={busy}>
          Buat
        </Button>
      </div>
      <ErrorText>{error}</ErrorText>
    </form>
  )
}

export function FoldersDialog({ folders, onClose, onChange }: { folders: Folders; onClose: () => void; onChange: () => void }) {
  return (
    <Dialog title="Kelola folder" onClose={onClose}>
      <div className="flex flex-col gap-4">
        <NewFolder onCreate={async () => onChange()} />
        <ErrorText>{folders.error}</ErrorText>
        {folders.data?.length === 0 && <p className="text-mute">Belum ada folder.</p>}
        <ul>
          {folders.data?.map((f) => (
            <FolderRow key={f.id} folder={f} onChange={onChange} />
          ))}
        </ul>
      </div>
    </Dialog>
  )
}

function FolderRow({ folder, onChange }: { folder: Folder; onChange: () => void }) {
  const [mode, setMode] = useState<'view' | 'rename' | 'delete'>('view')
  const [name, setName] = useState(folder.name)
  const { busy, error, run } = useAction()
  const act = (action: () => Promise<void>) =>
    run(async () => {
      await action()
      setMode('view')
      onChange()
    })

  return (
    <li className="flex flex-col gap-2 border-t border-line py-2">
      {mode === 'rename' ? (
        <form
          className="flex gap-1"
          onSubmit={(e) => {
            e.preventDefault()
            void act(() => api.renameFolder(folder.id, name))
          }}
        >
          <input aria-label="Nama folder" autoFocus required maxLength={60} value={name} onChange={(e) => setName(e.target.value)} className={inputClass} />
          <IconButton type="submit" label="Simpan nama" icon={Check} disabled={busy} />
          <IconButton label="Batal" icon={X} onClick={() => setMode('view')} />
        </form>
      ) : (
        <div className="flex items-center gap-1">
          <span className="min-w-0 flex-1 break-words">
            {folder.name} <span className="text-mute">({folder.files})</span>
          </span>
          <IconButton
            label={`Ganti nama ${folder.name}`}
            icon={Pencil}
            onClick={() => {
              setName(folder.name)
              setMode('rename')
            }}
          />
          <IconButton label={`Hapus folder ${folder.name}`} icon={Trash2} onClick={() => setMode('delete')} />
        </div>
      )}
      {mode === 'delete' && (
        <div className="appear flex flex-col gap-2 rounded-lg bg-soft p-3">
          <p>{folder.files > 0 ? `Hapus folder ini? ${folder.files} file di dalamnya tidak ikut terhapus.` : 'Hapus folder ini?'}</p>
          <div className="flex justify-end gap-2">
            <Button onClick={() => setMode('view')}>Batal</Button>
            <Button kind="solid" busy={busy} onClick={() => act(() => api.deleteFolder(folder.id))}>
              Hapus folder
            </Button>
          </div>
        </div>
      )}
      <ErrorText>{error}</ErrorText>
    </li>
  )
}
