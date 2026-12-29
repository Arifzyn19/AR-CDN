import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { ApiError } from './api'

const messageOf = (e: unknown) => (e instanceof ApiError ? e.message : 'Terjadi kesalahan di panel.')

/** Memuat data setiap kali key berubah. Data lama tetap ada selama memuat ulang. */
export function useLoad<T>(load: () => Promise<T>, key: string) {
  const [state, setState] = useState<{ data?: T; error?: string; loading: boolean }>({ loading: true })
  const latest = useRef(0)
  const loader = useRef(load)
  loader.current = load

  const reload = useCallback(async () => {
    const call = ++latest.current
    setState((s) => ({ ...s, loading: true }))
    try {
      const data = await loader.current()
      if (call === latest.current) setState({ data, loading: false })
    } catch (e) {
      if (call === latest.current) setState((s) => ({ data: s.data, error: messageOf(e), loading: false }))
    }
  }, [])

  useEffect(() => {
    void reload()
    return () => void latest.current++ // jawaban yang terlambat diabaikan
  }, [key, reload])
  return { ...state, reload }
}

/** Menjalankan satu aksi, sambil mencatat status dan pesan gagalnya. */
export function useAction() {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const run = async (action: () => Promise<void>) => {
    setBusy(true)
    setError(undefined)
    try {
      await action()
    } catch (e) {
      setError(messageOf(e))
    } finally {
      setBusy(false)
    }
  }
  return { busy, error, run }
}

const routeEvent = 'panel:navigate'

function subscribeRoute(listener: () => void) {
  addEventListener('popstate', listener)
  addEventListener(routeEvent, listener)
  return () => {
    removeEventListener('popstate', listener)
    removeEventListener(routeEvent, listener)
  }
}

export function navigate(url: string, replace = false) {
  history[replace ? 'replaceState' : 'pushState'](null, '', url)
  dispatchEvent(new Event(routeEvent))
}

export function useRoute() {
  const url = useSyncExternalStore(subscribeRoute, () => location.pathname + location.search)
  const { pathname, searchParams } = new URL(url, location.origin)
  return { path: pathname, query: searchParams }
}

/** Mengubah filter di alamat, supaya tombol kembali dan muat ulang tetap benar. */
export function setQuery(changes: Record<string, string>, replace = false) {
  const query = new URLSearchParams(location.search)
  for (const [k, v] of Object.entries(changes)) {
    if (v) query.set(k, v)
    else query.delete(k)
  }
  navigate(location.pathname + (query.size ? `?${query}` : ''), replace)
}
