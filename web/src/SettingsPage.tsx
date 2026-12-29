import { CircleAlert, CircleCheck, KeyRound, LogOut, Plus } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { api, type Token } from './api'
import { formatDate, formatSize } from './format'
import { useAction, useLoad } from './hooks'
import { Button, CopyButton, Dialog, ErrorText, inputClass } from './ui'

export function SettingsPage({ onLogout }: { onLogout: () => Promise<void> }) {
  const logout = useAction()
  return (
    <div className="mx-auto flex max-w-2xl flex-col gap-10 pt-2">
      <h1 className="text-2xl font-bold tracking-tight">Pengaturan</h1>
      <Usage />
      <Tokens />
      <Section title="Sesi">
        <ErrorText>{logout.error}</ErrorText>
        <Button icon={LogOut} busy={logout.busy} onClick={() => logout.run(onLogout)} className="self-start">
          Keluar
        </Button>
      </Section>
    </div>
  )
}

function Section({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-3">
      <div className="flex min-h-11 items-center justify-between gap-3">
        <h2 className="text-lg font-semibold">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  )
}

const driverName: Record<string, string> = { local: 'Disk lokal', telegram: 'Telegram', s3: 'S3' }

function Placeholder({ label }: { label: string }) {
  return <div role="status" aria-label={label} className="pulse h-28 rounded-lg bg-soft" />
}

function Failure({ text, onRetry }: { text: string; onRetry: () => void }) {
  return (
    <div className="flex flex-wrap items-center gap-3">
      <ErrorText>{text}</ErrorText>
      <Button onClick={onRetry}>Coba lagi</Button>
    </div>
  )
}

function Usage() {
  const { data, error, reload } = useLoad(api.status, '')
  if (error) return <Section title="Penyimpanan"><Failure text={error} onRetry={reload} /></Section>
  if (!data) return <Section title="Penyimpanan"><Placeholder label="Memuat status storage" /></Section>
  const used = data.cache_max ? data.cache_used / data.cache_max : 0
  return (
    <>
      <Section title="Penyimpanan">
        <p>
          {data.files.toLocaleString('id-ID')} file, total {formatSize(data.bytes)}.
        </p>
        <ul>
          {data.storage.map((s) => (
            <li key={s.driver} className="flex min-h-12 items-center gap-3 border-t border-line">
              {s.ok ? <CircleCheck size={20} aria-hidden /> : <CircleAlert size={20} aria-hidden />}
              <span className="flex-1 font-medium">{driverName[s.driver] ?? s.driver}</span>
              <span className={s.ok ? 'text-mute' : 'font-semibold'}>{s.ok ? (s.primary ? 'Aktif' : s.copies ? 'Salinan kedua' : 'Siap, untuk file lama') : 'Bermasalah, lihat log'}</span>
            </li>
          ))}
        </ul>
        {data.copies && (
          <p>
            Salinan kedua: {data.copies.copied.toLocaleString('id-ID')} selesai, {data.copies.waiting.toLocaleString('id-ID')} menunggu.
            {data.copies.missing > 0 && ` ${data.copies.missing.toLocaleString('id-ID')} file lama belum diantrekan. Jalankan arcdn copy add di server.`}
          </p>
        )}
        {data.copies && data.copies.failing > 0 && (
          <ErrorText>{`${data.copies.failing} file gagal disalin dan akan dicoba lagi. Lihat sebabnya di server dengan perintah arcdn copy status.`}</ErrorText>
        )}
        {data.leftovers > 0 && (
          <ErrorText>{`${data.leftovers} bagian file gagal dihapus dari storage. Tinjau di server dengan perintah arcdn review list.`}</ErrorText>
        )}
      </Section>
      <Section title="Cache">
        <div role="meter" aria-label="Pemakaian cache" aria-valuenow={Math.round(used * 100)} aria-valuemin={0} aria-valuemax={100} className="h-2 overflow-hidden rounded-full bg-line">
          <div className="h-full origin-left bg-ink" style={{ transform: `scaleX(${Math.min(1, used)})` }} />
        </div>
        <p>
          {formatSize(data.cache_used)} dari {formatSize(data.cache_max)}, berisi {data.cache_files.toLocaleString('id-ID')} file.
        </p>
      </Section>
    </>
  )
}

function Tokens() {
  const { data, error, reload } = useLoad(api.tokens, '')
  const [creating, setCreating] = useState(false)
  const [revoking, setRevoking] = useState<Token | null>(null)
  const active = data?.filter((t) => !t.revoked_at) ?? []

  return (
    <Section
      title="API token"
      action={
        <Button icon={Plus} onClick={() => setCreating(true)}>
          Buat token
        </Button>
      }
    >
      {error ? (
        <Failure text={error} onRetry={reload} />
      ) : !data ? (
        <Placeholder label="Memuat API token" />
      ) : active.length === 0 ? (
        <p className="flex items-center gap-3 border-t border-line py-3 text-mute">
          <KeyRound size={20} className="shrink-0" aria-hidden />
          Belum ada token aktif. Buat satu untuk mengunggah dari skrip atau aplikasi lain.
        </p>
      ) : (
        <ul>
          {active.map((t) => (
            <li key={t.id} className="flex items-center gap-3 border-t border-line py-2">
              <span className="min-w-0 flex-1">
                <span className="block font-medium break-words">{t.name}</span>
                <span className="text-sm text-mute">Dibuat {formatDate(t.created_at)}</span>
              </span>
              <Button aria-label={`Cabut ${t.name}`} onClick={() => setRevoking(t)}>
                Cabut
              </Button>
            </li>
          ))}
        </ul>
      )}
      {creating && (
        <CreateToken
          onClose={() => {
            setCreating(false)
            void reload()
          }}
        />
      )}
      {revoking && (
        <RevokeToken
          token={revoking}
          onClose={() => {
            setRevoking(null)
            void reload()
          }}
        />
      )}
    </Section>
  )
}

function CreateToken({ onClose }: { onClose: () => void }) {
  const [name, setName] = useState('')
  const [secret, setSecret] = useState('')
  const { busy, error, run } = useAction()
  // Dialog dikunci selama token tampil, supaya tidak tertutup tanpa sengaja.
  if (secret)
    return (
      <Dialog title="Token dibuat" onClose={onClose} locked>
        <div className="flex flex-col gap-4">
          <p>Simpan sekarang. Token ini tidak akan ditampilkan lagi.</p>
          <p className="rounded-lg bg-soft p-3 font-medium break-all">{secret}</p>
          <div className="flex justify-end gap-2">
            <CopyButton label="Salin token" text={secret} kind="solid">
              Salin token
            </CopyButton>
            <Button onClick={onClose}>Selesai</Button>
          </div>
        </div>
      </Dialog>
    )
  return (
    <Dialog title="Buat API token" onClose={onClose} locked={busy}>
      <form
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault()
          void run(async () => setSecret((await api.createToken(name)).token))
        }}
      >
        <label htmlFor="token-name" className="font-medium">
          Nama token
        </label>
        <input id="token-name" autoFocus required maxLength={60} placeholder="Misalnya laptop" value={name} onChange={(e) => setName(e.target.value)} className={inputClass} />
        <ErrorText>{error}</ErrorText>
        <Button type="submit" kind="solid" busy={busy} className="self-end">
          Buat token
        </Button>
      </form>
    </Dialog>
  )
}

function RevokeToken({ token, onClose }: { token: Token; onClose: () => void }) {
  const { busy, error, run } = useAction()
  return (
    <Dialog title="Cabut token?" onClose={onClose} locked={busy}>
      <div className="flex flex-col gap-4">
        <p className="break-words">
          Aplikasi yang memakai <strong>{token.name}</strong> langsung kehilangan akses.
        </p>
        <ErrorText>{error}</ErrorText>
        <div className="flex justify-end gap-2">
          <Button onClick={onClose}>Batal</Button>
          <Button
            kind="solid"
            busy={busy}
            onClick={() =>
              run(async () => {
                await api.revokeToken(token.id)
                onClose()
              })
            }
          >
            Cabut token
          </Button>
        </div>
      </div>
    </Dialog>
  )
}
