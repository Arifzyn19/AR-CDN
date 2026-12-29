import { useState } from 'react'
import { api, type Session } from './api'
import { useAction } from './hooks'
import { Button, ErrorText, inputClass } from './ui'

export function LoginPage({ onLogin }: { onLogin: (session: Session) => void }) {
  const [password, setPassword] = useState('')
  const { busy, error, run } = useAction()

  return (
    <main className="mx-auto flex min-h-dvh max-w-sm flex-col justify-center px-6 pb-[15dvh]">
      <h1 className="text-3xl font-bold tracking-tight">AR CDN</h1>
      {window.isSecureContext ? (
        <form
          className="mt-8 flex flex-col gap-3"
          onSubmit={(e) => {
            e.preventDefault()
            void run(async () => onLogin(await api.login(password)))
          }}
        >
          <input type="text" name="username" autoComplete="username" value="admin" readOnly hidden />
          <label htmlFor="password" className="font-medium">
            Password
          </label>
          <input
            id="password"
            type="password"
            autoComplete="current-password"
            required
            autoFocus
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            className={inputClass}
          />
          <ErrorText>{error}</ErrorText>
          <Button type="submit" kind="solid" busy={busy} className="mt-1">
            Masuk
          </Button>
        </form>
      ) : (
        <div className="mt-6">
          <ErrorText>Panel hanya bisa dipakai lewat HTTPS atau localhost, karena browser menolak cookie login di koneksi biasa.</ErrorText>
        </div>
      )}
    </main>
  )
}
