import { expect, test } from 'vitest'
import { formatSize, formatType, toHtml, toMarkdown } from './format'

test('ukuran memakai satuan yang pas', () => {
  expect([0, 1023, 1536, 50 * 1024 ** 2, 1024 ** 3].map(formatSize)).toEqual(['0 byte', '1.023 byte', '1,5 KB', '50 MB', '1 GB'])
})

test('tipe', () => {
  expect(['image/jpeg', 'image/webp', 'video/mp4'].map(formatType)).toEqual(['JPEG', 'WebP', 'MP4'])
})

test('nama file tidak bisa merusak Markdown atau HTML', () => {
  const file = { url: 'https://img.test/f/a.png', name: 'a](x) "><script>', mime: 'image/png' }
  expect(toMarkdown(file)).toBe('![a\\](x) "\\>\\<script\\>](https://img.test/f/a.png)')
  expect(toHtml(file)).toBe('<img src="https://img.test/f/a.png" alt="a](x) &quot;&gt;&lt;script&gt;">')
})

test('video', () => {
  const file = { url: 'https://vid.test/f/a.mp4', name: 'liburan', mime: 'video/mp4' }
  expect(toMarkdown(file)).toBe('[liburan](https://vid.test/f/a.mp4)')
  expect(toHtml(file)).toBe('<video src="https://vid.test/f/a.mp4" controls></video>')
})
