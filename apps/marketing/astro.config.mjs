// @ts-check
import react from '@astrojs/react'
import mdx from '@astrojs/mdx'
import sitemap from '@astrojs/sitemap'
import { defineConfig } from 'astro/config'
import { basaltAstro, basaltSearch, basaltShiki } from 'basalt-ui/astro'
import { agentSkills } from './integrations/agent-skills.ts'
import { cspHashes } from './integrations/csp-hashes.ts'
import { demo } from './integrations/demo.ts'
import { keepPreviousAssets } from './integrations/keep-assets.ts'
import { lastModified } from './integrations/sitemap-dates.ts'

export default defineConfig({
  site: 'https://rollhook.com',
  trailingSlash: 'never',
  server: { port: 7701 },
  // Astro's own prefetch puts a module script on every page; link prefetch is the speculation rules below.
  prefetch: false,
  markdown: { shikiConfig: basaltShiki },
  integrations: [
    react(),
    // Tailwind, the basalt sheet, the faces, the head scripts, a share image per page, robots.txt, llms.txt and a
    // Markdown twin of each docs page and guide (docs/quickstart.md beside docs/quickstart/).
    basaltAstro({
      speculation: 'prefetch',
      shareImages: true,
      crawl: {
        llms: {
          title: 'RollHook',
          summary:
            'Docker Compose drops requests when you deploy: `docker compose up -d` stops the old container before the new one answers. RollHook starts the new container beside the old one and switches once its healthcheck passes. It fits one Linux host with Docker, a proxy such as Traefik and healthchecks; not several hosts, scale to zero, builds on the server or managed databases. To set up a repository, read https://rollhook.com/.well-known/agent-skills/rollhook/SKILL.md first. The first command is `rollhook ship <name> --dry-run`, which changes nothing.',
        },
        twins: { 'src/docs': '/docs/', 'src/guides': '/guides/' },
      },
    }),
    basaltSearch(),
    sitemap({
      filter: (page) => !/^\/docs\/?$/.test(new URL(page).pathname),
      serialize: (item) => ({ ...item, lastmod: lastModified(new URL(item.url).pathname) }),
    }),
    mdx(),
    agentSkills(),
    // The dashboard on recorded data, at /demo. Before cspHashes: its page has inline scripts.
    demo(),
    // After demo, whose files it keeps too.
    keepPreviousAssets(),
    // Last: it hashes the inline scripts of the finished pages.
    cspHashes(),
  ],
  vite: {
    // Dev only: the marks toolbar's local server.
    server: { proxy: { '/marks': 'http://127.0.0.1:7796' } },
  },
})
