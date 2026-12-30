import { fileURLToPath } from 'node:url'
import type { AstroIntegration } from 'astro'
import { build, type Plugin } from 'vite'

const DASHBOARD = fileURLToPath(new URL('../../dashboard/', import.meta.url))

// The site opts into view transitions between its pages. A page that does not opt in too makes the browser abort the
// transition of a click on the demo link with a console error.
const viewTransition = (): Plugin => ({
  name: 'rollhook:view-transition',
  transformIndexHtml: () => [
    { tag: 'style', children: '@view-transition { navigation: auto }', injectTo: 'head' },
  ],
})

/** Builds the dashboard on its recorded data (apps/dashboard/src/demo) into the site at `/demo`, which the home page
 * also frames (src/home/Demo.astro). */
export function demo(): AstroIntegration {
  return {
    name: 'rollhook:demo',
    hooks: {
      'astro:build:done': async ({ dir }) => {
        await build({
          root: DASHBOARD,
          configFile: `${DASHBOARD}vite.config.ts`,
          mode: 'demo',
          // Absolute: `/demo` answers without a trailing slash, where a relative path would miss.
          base: '/demo/',
          logLevel: 'warn',
          build: { outDir: fileURLToPath(new URL('demo/', dir)) },
          plugins: [viewTransition()],
        })
      },
    },
  }
}
