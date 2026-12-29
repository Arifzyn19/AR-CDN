import { ApiError, type UploadResult } from './api'
import { formatSize } from './format'

export const acceptedTypes = ['image/jpeg', 'image/png', 'image/webp', 'image/gif', 'image/avif', 'video/mp4', 'video/webm']

export type Upload = {
  id: number
  name: string
  size: number
  status: 'queued' | 'sending' | 'saving' | 'done' | 'failed'
  progress: number // 0 sampai 1
  error?: string
  retryable?: boolean
  result?: UploadResult
}

export type Send = (
  file: File,
  folderId: number | null,
  onProgress: (fraction: number) => void,
  signal: AbortSignal,
) => Promise<UploadResult>

type Job = { file: File; folderId: number | null; abort?: AbortController }

const concurrency = 3
// Mengirim ulang file yang sama tidak akan mengubah penolakan ini.
const permanent = new Set(['unsupported_type', 'file_too_large', 'file_empty', 'folder_not_found'])

/** Antrean upload. Dipakai lewat useSyncExternalStore, jadi items selalu diganti, tidak diubah. */
export class UploadQueue {
  items: readonly Upload[] = []
  maxSize = Infinity
  onDone: () => void = () => {}

  private jobs = new Map<number, Job>()
  private listeners = new Set<() => void>()
  private nextId = 1

  constructor(private send: Send) {}

  subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }
  snapshot = () => this.items

  add(files: Iterable<File>, folderId: number | null) {
    const added: Upload[] = []
    for (const file of files) {
      const id = this.nextId++
      this.jobs.set(id, { file, folderId })
      added.push({ id, name: file.name, size: file.size, status: 'queued', progress: 0, ...this.reject(file) })
    }
    this.update([...this.items, ...added])
    this.pump()
  }

  retry(id: number) {
    this.patch(id, { status: 'queued', progress: 0, error: undefined, retryable: undefined })
    this.pump()
  }

  /** Membatalkan kalau masih berjalan, lalu menghapus dari daftar. */
  remove(id: number) {
    this.jobs.get(id)?.abort?.abort()
    this.jobs.delete(id)
    this.update(this.items.filter((u) => u.id !== id))
    this.pump()
  }

  clear() {
    for (const u of this.items) this.jobs.get(u.id)?.abort?.abort()
    this.jobs.clear()
    this.update([])
  }

  /** Penolakan yang sudah pasti, supaya kuota data tidak terbuang. */
  private reject(file: File): Partial<Upload> {
    if (file.size > this.maxSize) return { status: 'failed', error: `Melebihi batas ${formatSize(this.maxSize)}.` }
    if (file.size === 0) return { status: 'failed', error: 'File kosong.' }
    if (file.type && !acceptedTypes.includes(file.type))
      return { status: 'failed', error: 'Tipe file tidak didukung. Gunakan JPEG, PNG, WebP, GIF, AVIF, MP4, atau WebM.' }
    return {}
  }

  private pump() {
    let running = this.items.filter((u) => u.status === 'sending' || u.status === 'saving').length
    for (const u of this.items) {
      if (running >= concurrency) break
      if (u.status !== 'queued') continue
      running++
      void this.run(u.id)
    }
  }

  private async run(id: number) {
    const job = this.jobs.get(id)
    if (!job) return
    job.abort = new AbortController()
    this.patch(id, { status: 'sending' })
    try {
      const result = await this.send(
        job.file,
        job.folderId,
        // Setelah terkirim penuh, server masih menyimpan file ke storage.
        (progress) => this.patch(id, { progress, status: progress >= 1 ? 'saving' : 'sending' }),
        job.abort.signal,
      )
      if (!this.jobs.delete(id)) return // sudah dihapus dari daftar
      this.patch(id, { status: 'done', progress: 1, result })
      this.onDone()
    } catch (e) {
      if (!this.jobs.has(id)) return
      this.patch(id, {
        status: 'failed',
        error: e instanceof ApiError ? e.message : 'Upload gagal.',
        retryable: !(e instanceof ApiError && permanent.has(e.code)),
      })
    }
    this.pump()
  }

  private patch(id: number, change: Partial<Upload>) {
    this.update(this.items.map((u) => (u.id === id ? { ...u, ...change } : u)))
  }

  private update(items: readonly Upload[]) {
    this.items = items
    this.listeners.forEach((l) => l())
  }
}
