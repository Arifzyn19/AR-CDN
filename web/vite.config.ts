import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  build: {
    // Hasil build ditanam ke binary Go oleh internal/panel.
    outDir: '../internal/panel/dist',
    emptyOutDir: true,
    // CSP panel tidak mengizinkan data: URL.
    assetsInlineLimit: 0,
  },
  server: {
    proxy: { '/api': 'http://127.0.0.1:8080', '/f': 'http://127.0.0.1:8080' },
  },
})
