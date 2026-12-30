// @ts-check
import react from '@astrojs/react'
import mdx from '@astrojs/mdx'
import sitemap from '@astrojs/sitemap'
import { defineConfig } from 'astro/config'
import { basaltAstro, basaltSearch, basaltShiki } from 'basalt-ui/astro'
import { agentSkills } from './integrations/agent-skills.ts'
import { cspHashes } from './integrations/csp-hashes.ts'
import { demo } from './integrations/demo.ts'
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
    // Markdown twin of each docs page (docs/quickstart.md beside docs/quickstart/).
    basaltAstro({
      speculation: 'prefetch',
      shareImages: true,
      crawl: {
        llms: {
          title: 'RollHook',
          summary:
            'Rolling zero-downtime Docker Compose deployments: `rollhook ship` builds and pushes an image, RollHook starts it beside the old container and switches once it is healthy. To set up a repository, read https://rollhook.com/.well-known/agent-skills/rollhook/SKILL.md first.',
        },
        twins: { 'src/docs': '/docs/' },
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
    // Last: it hashes the inline scripts of the finished pages.
    cspHashes(),
  ],
  vite: {
    // Dev only: the marks toolbar's local server.
    server: { proxy: { '/marks': 'http://127.0.0.1:7796' } },
  },
})
