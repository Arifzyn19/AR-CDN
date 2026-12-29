import type { CdnFile } from './api'

const number = new Intl.NumberFormat('id-ID', { maximumFractionDigits: 1 })
const date = new Intl.DateTimeFormat('id-ID', { day: 'numeric', month: 'short', year: 'numeric' })
const dateTime = new Intl.DateTimeFormat('id-ID', { dateStyle: 'long', timeStyle: 'short' })

export function formatSize(bytes: number): string {
  const units = ['byte', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (bytes >= 1024 && i < units.length - 1) {
    bytes /= 1024
    i++
  }
  return `${number.format(bytes)} ${units[i]}`
}

export const formatDate = (iso: string) => date.format(new Date(iso))
export const formatDateTime = (iso: string) => dateTime.format(new Date(iso))
export const formatType = (mime: string) => ({ 'image/webp': 'WebP', 'video/webm': 'WebM' })[mime] ?? mime.split('/')[1].toUpperCase()
export const isVideo = (file: { mime: string }) => file.mime.startsWith('video/')

const escapeHtml = (s: string) =>
  s.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]!)
const escapeMarkdown = (s: string) => s.replace(/[\\[\]`*_<>]/g, '\\$&')

type Linkable = Pick<CdnFile, 'url' | 'name' | 'mime'>

/** Markdown tidak punya sintaks video, jadi video menjadi tautan biasa. */
export const toMarkdown = (f: Linkable) => `${isVideo(f) ? '' : '!'}[${escapeMarkdown(f.name)}](${f.url})`

export const toHtml = (f: Linkable) =>
  isVideo(f)
    ? `<video src="${escapeHtml(f.url)}" controls></video>`
    : `<img src="${escapeHtml(f.url)}" alt="${escapeHtml(f.name)}">`
