export type CdnFile = {
  id: string
  url: string
  name: string
  mime: string
  size: number
  folder_id: number | null
  folder: string | null
  created_at: string
  /** Keadaan salinan kedua. null kalau fiturnya mati. */
  copy: 'done' | 'waiting' | 'failing' | 'missing' | null
}
export type Folder = { id: number; name: string; files: number }
export type Token = { id: number; name: string; created_at: string; revoked_at: string | null }
export type Session = { max_file_size: number }
export type FileList = { files: CdnFile[]; page: number; per_page: number; total: number }
export type Status = {
  files: number
  bytes: number
  leftovers: number
  storage: { driver: string; primary: boolean; copies: boolean; ok: boolean }[]
  copies: { copied: number; waiting: number; failing: number; missing: number } | null
  cache_used: number
  cache_max: number
  cache_files: number
}
export type UploadResult = { file: CdnFile; duplicate: boolean }

export class ApiError extends Error {
  constructor(
    readonly status: number, // 0 kalau server tidak terjangkau
    readonly code: string,
    message: string,
  ) {
    super(message)
  }
}

const offline = () => new ApiError(0, 'offline', 'Server tidak terjangkau. Periksa koneksi internet.')

let onSessionEnd = () => {}
/** Dipanggil saat server menolak sesi, supaya panel kembali ke halaman login. */
export function setSessionEndHandler(handler: () => void) {
  onSessionEnd = handler
}

export function toError(status: number, body: string): ApiError {
  try {
    const { code, message } = JSON.parse(body).error
    if (typeof code === 'string' && typeof message === 'string') return new ApiError(status, code, message)
  } catch {
    // Jawaban dari proxy di depan server biasanya HTML.
  }
  return new ApiError(status, 'unknown', `Server menjawab dengan status ${status}.`)
}

function checkSession(error: ApiError): ApiError {
  if (error.code === 'unauthorized') onSessionEnd()
  return error
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  let status: number, ok: boolean, text: string
  try {
    const res = await fetch('/api/v1' + path, {
      method,
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
    ;({ status, ok } = res)
    text = await res.text()
  } catch {
    throw offline()
  }
  if (!ok) throw checkSession(toError(status, text))
  return (text ? JSON.parse(text) : undefined) as T
}

export const api = {
  session: () => request<Session>('GET', '/session'),
  login: (password: string) => request<Session>('POST', '/session', { password }),
  logout: () => request<void>('DELETE', '/session'),

  files: (query: URLSearchParams) => request<FileList>('GET', `/files?${query}`),
  copyFile: (id: string) => request<{ file: CdnFile }>('POST', `/files/${id}/copy`).then((r) => r.file),
  moveFiles: (ids: string[], folderId: number | null) =>
    request<{ moved: number }>('PATCH', '/files', { ids, folder_id: folderId }),
  /** Mengembalikan jumlah part yang tertinggal di storage. */
  async deleteFile(id: string): Promise<number> {
    try {
      const res = await request<{ needs_review: number } | undefined>('DELETE', `/files/${id}`)
      return res?.needs_review ?? 0
    } catch (e) {
      if (e instanceof ApiError && e.code === 'file_not_found') return 0 // sudah terhapus
      throw e
    }
  },

  folders: () => request<{ folders: Folder[] }>('GET', '/folders').then((r) => r.folders),
  createFolder: (name: string) => request<{ folder: Folder }>('POST', '/folders', { name }).then((r) => r.folder),
  renameFolder: (id: number, name: string) => request<void>('PATCH', `/folders/${id}`, { name }),
  deleteFolder: (id: number) => request<void>('DELETE', `/folders/${id}`),

  status: () => request<Status>('GET', '/status'),
  tokens: () => request<{ tokens: Token[] }>('GET', '/tokens').then((r) => r.tokens),
  createToken: (name: string) => request<{ id: number; token: string }>('POST', '/tokens', { name }),
  revokeToken: (id: number) => request<void>('DELETE', `/tokens/${id}`),
}

/** fetch belum bisa melaporkan progres upload di semua browser, jadi memakai XHR. */
export function uploadFile(
  file: File,
  folderId: number | null,
  onProgress: (fraction: number) => void,
  signal: AbortSignal,
): Promise<UploadResult> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', '/api/v1/files' + (folderId ? `?folder_id=${folderId}` : ''))
    xhr.upload.onprogress = (e) => e.lengthComputable && onProgress(e.loaded / e.total)
    xhr.upload.onload = () => onProgress(1)
    xhr.onerror = () => reject(offline())
    xhr.onabort = () => reject(new DOMException('Dibatalkan', 'AbortError'))
    xhr.onload = () => {
      if (xhr.status >= 300) return reject(checkSession(toError(xhr.status, xhr.responseText)))
      try {
        resolve(JSON.parse(xhr.responseText))
      } catch {
        reject(toError(xhr.status, ''))
      }
    }
    signal.addEventListener('abort', () => xhr.abort(), { once: true })
    const form = new FormData()
    form.append('file', file, file.name)
    xhr.send(form)
  })
}
