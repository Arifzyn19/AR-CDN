import { expect, test, vi } from 'vitest'
import { ApiError, toError, type UploadResult } from './api'
import { UploadQueue, type Send } from './uploads'

const file = (name: string, size = 1, type = 'image/png') => new File(['x'.repeat(size)], name, { type })
const tick = () => new Promise((r) => setTimeout(r))
const result = { file: { url: 'u' }, duplicate: false } as UploadResult

/** Pengirim palsu yang selesai atau gagal saat diperintah. */
function setup() {
  const calls: { name: string; folder: number | null; progress: (n: number) => void; ok: () => void; fail: (e: unknown) => void }[] = []
  const send: Send = (f, folder, progress, signal) =>
    new Promise((resolve, reject) => {
      calls.push({ name: f.name, folder, progress, ok: () => resolve(result), fail: reject })
      signal.addEventListener('abort', () => reject(new DOMException('', 'AbortError')))
    })
  const queue = new UploadQueue(send)
  return { queue, calls, statuses: () => queue.items.map((u) => u.status).join(' ') }
}

test('paling banyak tiga upload berjalan bersamaan, sampai semuanya selesai', async () => {
  const { queue, calls } = setup()
  queue.onDone = vi.fn()
  queue.add(Array.from({ length: 10 }, (_, i) => file(`${i}.png`)), 7)
  expect(calls.length).toBe(3)
  for (let i = 0; i < 10; i++) {
    calls[i].ok()
    await tick()
    expect(calls.length).toBe(Math.min(10, i + 4))
  }
  expect(queue.items.every((u) => u.status === 'done')).toBe(true)
  expect(queue.onDone).toHaveBeenCalledTimes(10)
  expect(calls.map((c) => c.folder)).toEqual(Array(10).fill(7))
})

test('progres, lalu menunggu storage', () => {
  const { queue, calls } = setup()
  queue.add([file('a.png')], null)
  calls[0].progress(0.5)
  expect(queue.items[0]).toMatchObject({ status: 'sending', progress: 0.5 })
  calls[0].progress(1)
  expect(queue.items[0].status).toBe('saving')
})

test('gagal lalu dicoba lagi', async () => {
  const { queue, calls, statuses } = setup()
  queue.add([file('a.png'), file('b.png')], null)
  calls[0].fail(new ApiError(503, 'storage_unavailable', 'Storage terganggu.'))
  calls[1].fail(new ApiError(415, 'unsupported_type', 'Tipe ditolak.'))
  await tick()
  expect(queue.items[0]).toMatchObject({ status: 'failed', error: 'Storage terganggu.', retryable: true })
  expect(queue.items[1].retryable).toBe(false)
  queue.retry(queue.items[0].id)
  expect(queue.items[0].error).toBeUndefined()
  calls[2].ok()
  await tick()
  expect(statuses()).toBe('done failed')
})

test('penolakan yang pasti tidak dikirim', () => {
  const { queue, calls } = setup()
  queue.maxSize = 5
  queue.add([file('besar.png', 6), file('kosong.png', 0), file('a.mov', 1, 'video/quicktime'), file('tanpa-tipe', 1, '')], null)
  expect(queue.items.map((u) => u.status)).toEqual(['failed', 'failed', 'failed', 'sending'])
  expect(calls.length).toBe(1)
})

test('membatalkan memberi giliran ke antrean berikutnya', async () => {
  const { queue, calls, statuses } = setup()
  queue.add(['a', 'b', 'c', 'd'].map((n) => file(n)), null)
  queue.remove(queue.items[0].id)
  await tick()
  expect(calls.map((c) => c.name)).toEqual(['a', 'b', 'c', 'd'])
  expect(statuses()).toBe('sending sending sending')
})

test('error dari server dan dari proxy', () => {
  expect(toError(413, '{"error":{"code":"file_too_large","message":"Besar."}}')).toMatchObject({ code: 'file_too_large', message: 'Besar.' })
  expect(toError(502, '<html>')).toMatchObject({ code: 'unknown', status: 502 })
})
