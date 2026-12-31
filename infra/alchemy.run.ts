// rollhook.com on Cloudflare Workers: the Astro site of apps/marketing as static assets, no adapter, no SSR.
// Run from the repo root: `bun run alchemy <deploy|plan|destroy> infra/alchemy.run.ts --stage <stage>`.
// Deploy, preview stages and the one-time setup: docs/ci.md (Marketing site).
import * as Cloudflare from '@alchemy.run/cloudflare'
import * as Alchemy from 'alchemy'
import * as RemovalPolicy from 'alchemy/RemovalPolicy'
import * as Effect from 'effect/Effect'

const DOMAIN = 'rollhook.com'
const COMPATIBILITY = { date: '2026-12-01' }

// www answers a permanent redirect to the apex, path and query kept. A second Worker rather than a zone redirect rule,
// so a deploy needs no ruleset or DNS permission.
const WWW_REDIRECT = `export default {
  fetch(request) {
    const url = new URL(request.url)
    url.protocol = 'https:'
    url.hostname = '${DOMAIN}'
    url.port = ''
    return Response.redirect(url.toString(), 308)
  },
}`

export default Alchemy.Stack(
  'rollhook-com',
  { providers: Cloudflare.providers(), state: Cloudflare.state() },
  Effect.gen(function* () {
    const stage = yield* Alchemy.Stage
    // Only `prod` owns the domain. Every other stage is a preview on workers.dev.
    const prod = stage === 'prod'
    // Read by the site build: production keeps the hashed files of the deploys before it
    // (apps/marketing/integrations/keep-assets.ts). Set here so that a deploy by hand keeps them too.
    if (prod) process.env['KEEP_ASSETS_FROM'] = `https://${DOMAIN}`

    const site = yield* Cloudflare.Website.Astro('Website', {
      name: prod ? 'rollhook-com' : `rollhook-com-${stage}`,
      rootDir: 'apps/marketing',
      // Alchemy defaults to `server`; this site is assets-only.
      astro: { output: 'static' },
      prerenderEnvironment: 'node',
      assets: { htmlHandling: 'drop-trailing-slash', notFoundHandling: '404-page' },
      compatibility: COMPATIBILITY,
      domain: prod ? DOMAIN : undefined,
      workersDev: !prod,
    }).pipe(RemovalPolicy.retain(prod))

    if (prod) {
      yield* Cloudflare.Worker('Www', {
        name: 'rollhook-com-www',
        script: WWW_REDIRECT,
        compatibility: COMPATIBILITY,
        domain: `www.${DOMAIN}`,
        workersDev: false,
      }).pipe(RemovalPolicy.retain())
    }

    return { url: site.url }
  }),
)
