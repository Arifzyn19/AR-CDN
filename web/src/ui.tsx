import { Check, CircleAlert, Copy, LoaderCircle, X, type LucideIcon } from 'lucide-react'
import { useEffect, useRef, useState, type ComponentProps, type ReactNode } from 'react'

const look = {
  solid: 'bg-ink text-white hover:bg-ink/85',
  outline: 'border border-line hover:border-ink',
  plain: 'hover:bg-soft',
}
type Look = keyof typeof look

export const buttonClass = (kind: Look, square = false) =>
  `inline-flex min-h-11 shrink-0 items-center justify-center gap-2 rounded-lg text-[15px] font-medium transition-colors disabled:opacity-40 ${square ? 'w-11' : 'px-4'} ${look[kind]}`

type ButtonProps = ComponentProps<'button'> & { kind?: Look; icon?: LucideIcon; busy?: boolean }

export function Button({ kind = 'outline', icon: Icon, busy, children, className = '', disabled, ...rest }: ButtonProps) {
  return (
    <button type="button" className={`${buttonClass(kind)} ${className}`} disabled={disabled || busy} {...rest}>
      {busy ? <LoaderCircle size={18} className="spin" aria-hidden /> : Icon && <Icon size={18} aria-hidden />}
      {children}
    </button>
  )
}

export function IconButton({ label, icon: Icon, kind = 'plain', className = '', ...rest }: ButtonProps & { label: string; icon: LucideIcon }) {
  return (
    <button type="button" aria-label={label} title={label} className={`${buttonClass(kind, true)} ${className}`} {...rest}>
      <Icon size={20} aria-hidden />
    </button>
  )
}

/** Tombol salin yang mengabarkan hasilnya di tempat. Tanpa children hanya tampil ikon. */
export function CopyButton({ text, label, children, kind = 'outline', className = '' }: { text: string; label: string; children?: ReactNode; kind?: Look; className?: string }) {
  const [state, setState] = useState<'idle' | 'copied' | 'failed'>('idle')
  useEffect(() => {
    if (state === 'idle') return
    const timer = setTimeout(() => setState('idle'), 1800)
    return () => clearTimeout(timer)
  }, [state])
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      setState('copied')
    } catch {
      setState('failed')
    }
  }
  const Icon = { idle: Copy, copied: Check, failed: CircleAlert }[state]
  const result = { idle: '', copied: 'Tersalin', failed: 'Gagal menyalin' }[state]
  return (
    <button type="button" aria-label={label} title={label} onClick={copy} className={`${buttonClass(kind, !children)} ${className}`}>
      <Icon size={18} aria-hidden />
      {children && (result || children)}
      <span role="status" className="sr-only">
        {result}
      </span>
    </button>
  )
}

export function Dialog({ title, onClose, children, wide, locked }: { title: string; onClose: () => void; children: ReactNode; wide?: boolean; locked?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    return () => dialog.close()
  }, [])
  return (
    <dialog
      ref={ref}
      aria-label={title}
      onCancel={(e) => {
        e.preventDefault()
        if (!locked) onClose()
      }}
      // Browser bisa menutup paksa, misalnya lewat Escape dua kali.
      onClose={() => {
        if (ref.current?.open === false) {
          if (locked) ref.current.showModal()
          else onClose()
        }
      }}
      onClick={(e) => e.target === ref.current && !locked && onClose()}
      className={`w-[calc(100%-2rem)] rounded-xl bg-white p-0 text-ink ${wide ? 'max-w-4xl' : 'max-w-md'}`}
    >
      <div className="flex max-h-[calc(100dvh-2rem)] flex-col">
        <header className="flex items-center gap-2 border-b border-line py-1.5 pr-2 pl-4">
          <h2 className="min-w-0 flex-1 truncate text-base font-semibold">{title}</h2>
          <IconButton label="Tutup" icon={X} onClick={onClose} disabled={locked} />
        </header>
        <div className="min-h-0 overflow-y-auto p-4">{children}</div>
      </div>
    </dialog>
  )
}

export function ErrorText({ children }: { children?: string }) {
  if (!children) return null
  return (
    <p role="alert" className="flex items-start gap-2 text-[15px] font-medium">
      <CircleAlert size={18} className="mt-0.5 shrink-0" aria-hidden />
      <span className="min-w-0">{children}</span>
    </p>
  )
}

/** Tampilan satu halaman atau bagian penuh: kosong maupun gagal. */
export function Blank({ icon: Icon, title, text, children }: { icon: LucideIcon; title: string; text: string; children?: ReactNode }) {
  return (
    <div className="flex flex-col items-center gap-2 px-4 py-16 text-center">
      <Icon size={32} strokeWidth={1.5} aria-hidden />
      <h2 className="mt-2 text-lg font-semibold">{title}</h2>
      <p className="max-w-sm text-mute">{text}</p>
      {children && <div className="mt-3 flex flex-wrap justify-center gap-2">{children}</div>}
    </div>
  )
}

export const inputClass = 'min-h-11 w-full min-w-0 rounded-lg border border-line bg-white px-3 placeholder:text-mute hover:border-mute'
