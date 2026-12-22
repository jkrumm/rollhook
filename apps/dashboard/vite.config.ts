import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { basalt } from 'basalt-ui/vite'
import { defineConfig, type Plugin } from 'vite'

const __dirname = dirname(fileURLToPath(import.meta.url))

// Dev only: injects the marks toolbar script; absent from `vite build`.
const marksToolbar = (): Plugin => ({
  name: 'marks-toolbar',
  apply: 'serve',
  transformIndexHtml: () => [
    {
      tag: 'script',
      attrs: { src: '/marks/toolbar.js', 'data-repo': 'rollhook' },
      injectTo: 'body',
    },
  ],
})

// `--mode demo` builds the page on the recorded data of src/demo as static files that run at any path.
export default defineConfig(({ mode }) => ({
  base: mode === 'demo' ? './' : '/',
  plugins: [react(), tailwindcss(), basalt(), marksToolbar()],
  server: {
    port: 7702,
    strictPort: true,
    proxy: {
      '/jobs': 'http://localhost:7700',
      '/services': 'http://localhost:7700',
      '/openapi': 'http://localhost:7700',
      '/deploy': 'http://localhost:7700',
      '/health': 'http://localhost:7700',
      '/ready': 'http://localhost:7700',
      '/whoami': 'http://localhost:7700',
      '/marks': 'http://127.0.0.1:7796',
    },
  },
  build: {
    outDir: resolve(__dirname, mode === 'demo' ? 'dist-demo' : 'dist'),
    emptyOutDir: true,
  },
}))
