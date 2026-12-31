import { mkdir, readdir, writeFile } from 'node:fs/promises'
import { dirname, join, posix } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { AstroIntegration } from 'astro'

// A deploy replaces the Worker's whole file set, while a browser can still hold the page of the deploy before it (or a
// data center still answer with it) and ask for that page's files. So a deploy takes the hashed files of the earlier
// deploys with it: it reads their names from the live site, downloads them into the build and publishes the list again.

/** Where the build writes its list of hashed files, and reads the live one. */
export const HISTORY = 'asset-history.json'
// The directories whose file names carry a content hash: a name never changes its bytes.
const HASHED = ['_astro', 'demo/assets']
const KEEP_DAYS = 7

/** Each hashed file, with the time of the first deploy that no longer built it; `null` while it is built. */
export type History = Record<string, string | null>

/** The history of the next deploy: what it builds, and what an earlier one built at most `KEEP_DAYS` ago. */
export function nextHistory(previous: History, built: Iterable<string>, now: Date): History {
  const next: History = {}
  const oldest = now.getTime() - KEEP_DAYS * 24 * 60 * 60 * 1000
  for (const [file, retired] of Object.entries(previous)) {
    const since = retired ?? now.toISOString()
    if (Date.parse(since) >= oldest) next[file] = since
  }
  for (const file of built) next[file] = null
  return next
}

const safe = (file: string): boolean =>
  posix.normalize(file) === file && HASHED.some((dir) => file.startsWith(`${dir}/`))

async function hashedFiles(root: string): Promise<string[]> {
  const found = await Promise.all(
    HASHED.map(async (dir) => {
      const entries = await readdir(join(root, dir), { recursive: true, withFileTypes: true })
      return entries
        .filter((e) => e.isFile())
        .map((e) => posix.join(e.parentPath.slice(root.length).replace(/^\//, ''), e.name))
    }),
  )
  return found.flat()
}

/** Adds the earlier deploys' files of the site at `from` to the build in `root`, and writes the history. Returns how
 * many it added. A site without a history (the first deploy with one) adds none; any other failure fails the build,
 * since a deploy without the files would break the pages still open on them. */
export async function keepAssets(root: string, from: string, now = new Date()): Promise<number> {
  const get = async (path: string): Promise<Response | null> => {
    const res = await fetch(new URL(path, from), { signal: AbortSignal.timeout(30_000) })
    if (res.status === 404) return null
    if (!res.ok) throw new Error(`keep-assets: ${res.url} answered ${res.status}`)
    return res
  }
  const base = root.replace(/\/$/, '')
  const built = await hashedFiles(base)
  const listed = await get(`/${HISTORY}`)
  const live = listed ? ((await listed.json()) as { files?: History } | null) : { files: {} }
  if (!live?.files) throw new Error(`keep-assets: ${listed?.url} holds no list of files`)
  const history = nextHistory(live.files, built, now)
  let added = 0
  await Promise.all(
    Object.entries(history)
      .filter(([, retired]) => retired !== null)
      .map(async ([file]) => {
        const res = safe(file) ? await get(`/${file}`) : null
        if (!res) {
          delete history[file]
          return
        }
        await mkdir(dirname(join(base, file)), { recursive: true })
        await writeFile(join(base, file), new Uint8Array(await res.arrayBuffer()))
        added++
      }),
  )
  await writeFile(join(base, HISTORY), JSON.stringify({ files: history }))
  return added
}

/** Runs `keepAssets` against the site `KEEP_ASSETS_FROM` names, which only the production stage sets (infra/alchemy.run.ts). */
export function keepPreviousAssets(): AstroIntegration {
  return {
    name: 'rollhook:keep-assets',
    hooks: {
      'astro:build:done': async ({ dir, logger }) => {
        const from = process.env['KEEP_ASSETS_FROM']
        if (!from) return
        const added = await keepAssets(fileURLToPath(dir), from)
        logger.info(`${added} hashed files of earlier deploys kept`)
      },
    },
  }
}
