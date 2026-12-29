import { CloudOff, Images, LoaderCircle, Settings, Upload as UploadIcon } from 'lucide-react'
import { useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { api, ApiError, setSessionEndHandler, uploadFile, type Session } from './api'
import { FilesPage } from './FilesPage'
import { navigate, useRoute } from './hooks'
import { LoginPage } from './LoginPage'
import { SettingsPage } from './SettingsPage'
import { Blank, Button, buttonClass } from './ui'
import { acceptedTypes, UploadQueue } from './uploads'
import { UploadTray } from './UploadTray'

const queue = new UploadQueue(uploadFile)

type State = { kind: 'loading' } | { kind: 'offline'; message: string } | { kind: 'login' } | { kind: 'ready'; session: Session }

export function App() {
  const [state, setState] = useState<State>({ kind: 'loading' })

  const start = (session: Session) => {
    queue.maxSize = session.max_file_size
    setState({ kind: 'ready', session })
  }
  const check = async () => {
    setState({ kind: 'loading' })
    try {
      start(await api.session())
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) setState({ kind: 'login' })
      else setState({ kind: 'offline', message: e instanceof ApiError ? e.message : 'Panel gagal dimuat.' })
    }
  }
  useEffect(() => {
    setSessionEndHandler(() => setState({ kind: 'login' }))
    void check()
  }, [])

  if (state.kind === 'loading')
    return (
      <main className="grid min-h-dvh place-items-center">
        <LoaderCircle className="spin" aria-label="Memuat" />
      </main>
    )
  if (state.kind === 'offline')
    return (
      <main className="grid min-h-dvh place-items-center">
        <Blank icon={CloudOff} title="Panel tidak bisa dibuka" text={state.message}>
          <Button onClick={check}>Coba lagi</Button>
        </Blank>
      </main>
    )
  if (state.kind === 'login') return <LoginPage onLogin={start} />
  return <Shell onLogout={() => setState({ kind: 'login' })} />
}

/** Folder yang sedang dibuka menjadi tujuan upload. */
const currentFolder = () => (location.pathname === '/' ? Number(new URLSearchParams(location.search).get('folder')) || null : null)

function Shell({ onLogout }: { onLogout: () => void }) {
  const { path } = useRoute()
  const [version, setVersion] = useState(0)
  const [dragging, setDragging] = useState(false)
  const picker = useRef<HTMLInputElement>(null)

  useEffect(() => {
    queue.onDone = () => setVersion((v) => v + 1)
    let depth = 0
    const hasFiles = (e: DragEvent) => e.dataTransfer?.types.includes('Files')
    const enter = (e: DragEvent) => {
      if (hasFiles(e) && ++depth === 1) setDragging(true)
    }
    const leave = (e: DragEvent) => {
      if (hasFiles(e) && --depth === 0) setDragging(false)
    }
    const over = (e: DragEvent) => {
      if (hasFiles(e)) e.preventDefault()
    }
    const drop = (e: DragEvent) => {
      if (!hasFiles(e)) return
      e.preventDefault()
      depth = 0
      setDragging(false)
      queue.add(e.dataTransfer!.files, currentFolder())
    }
    const paste = (e: ClipboardEvent) => {
      const files = e.clipboardData?.files
      if (!files?.length) return // tempel teks biasa tetap jalan
      e.preventDefault()
      queue.add(files, currentFolder())
    }
    const unload = (e: BeforeUnloadEvent) => {
      if (queue.items.some((u) => u.status !== 'done' && u.status !== 'failed')) e.preventDefault()
    }
    addEventListener('dragenter', enter)
    addEventListener('dragleave', leave)
    addEventListener('dragover', over)
    addEventListener('drop', drop)
    addEventListener('paste', paste)
    addEventListener('beforeunload', unload)
    return () => {
      removeEventListener('dragenter', enter)
      removeEventListener('dragleave', leave)
      removeEventListener('dragover', over)
      removeEventListener('drop', drop)
      removeEventListener('paste', paste)
      removeEventListener('beforeunload', unload)
    }
  }, [])

  const pick = () => picker.current?.click()
  const logout = async () => {
    await api.logout()
    queue.clear()
    navigate('/', true)
    onLogout()
  }

  return (
    <>
      <header className="sticky top-0 z-20 border-b border-line bg-white">
        <div className="mx-auto flex h-15 max-w-7xl items-center gap-1 px-4">
          <span className="mr-auto text-lg font-bold tracking-tight">AR CDN</span>
          <nav className="flex gap-1">
            <NavLink href="/" current={path === '/'} icon={<Images size={20} aria-hidden />} label="File" />
            <NavLink href="/pengaturan" current={path === '/pengaturan'} icon={<Settings size={20} aria-hidden />} label="Pengaturan" />
          </nav>
          <Button kind="solid" icon={UploadIcon} onClick={pick} className="ml-1">
            Unggah
          </Button>
          <input
            ref={picker}
            type="file"
            multiple
            hidden
            accept={acceptedTypes.join(',')}
            onChange={(e) => {
              queue.add(e.target.files ?? [], currentFolder())
              e.target.value = '' // supaya file yang sama bisa dipilih lagi
            }}
          />
        </div>
      </header>
      <main className="mx-auto max-w-7xl px-4 pt-4 pb-32">
        {path === '/pengaturan' ? <SettingsPage onLogout={logout} /> : <FilesPage version={version} onPick={pick} />}
      </main>
      <UploadTray queue={queue} />
      {dragging && (
        <div className="appear pointer-events-none fixed inset-3 z-50 grid place-items-center rounded-xl border-2 border-dashed border-ink bg-white/95 text-lg font-semibold">
          Lepas untuk mengunggah
        </div>
      )}
    </>
  )
}

function NavLink({ href, current, icon, label }: { href: string; current: boolean; icon: ReactNode; label: string }) {
  const go = (e: MouseEvent) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey) return
    e.preventDefault()
    navigate(href)
  }
  return (
    <a
      href={href}
      onClick={go}
      aria-current={current ? 'page' : undefined}
      className={`${buttonClass('plain')} max-sm:w-11 max-sm:px-0 aria-[current=page]:bg-soft`}
    >
      {icon}
      <span className="max-sm:sr-only">{label}</span>
    </a>
  )
}
