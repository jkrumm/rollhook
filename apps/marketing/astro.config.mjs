// @ts-check
import sitemap from '@astrojs/sitemap'
import tailwindcss from '@tailwindcss/vite'
import { defineConfig, fontProviders } from 'astro/config'

export default defineConfig({
  site: 'https://rollhook.com',
  integrations: [sitemap()],
  server: { port: 7701 },
  // Astro 7 defaults to 'jsx', which drops whitespace between inline elements in prose.
  compressHTML: true,
  fonts: [
    {
      provider: fontProviders.fontsource(),
      name: 'Instrument Sans',
      cssVariable: '--font-instrument-sans',
      weights: [400, 500, 600, 700],
      styles: ['normal'],
    },
    {
      provider: fontProviders.fontsource(),
      name: 'JetBrains Mono',
      cssVariable: '--font-jetbrains-mono',
      weights: [400, 500, 700],
      styles: ['normal'],
    },
  ],
  vite: {
    plugins: [tailwindcss()],
    // Dev only: the marks toolbar's local server.
    server: { proxy: { '/marks': 'http://127.0.0.1:7796' } },
  },
})
