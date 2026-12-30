import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { parseChangelog } from '../src/lib/changelog.ts'

const SITE = fileURLToPath(new URL('../', import.meta.url))

/** What a page of the site is written in, relative to the site's directory. */
function sources(pathname: string): string[] {
  if (pathname === '/') return ['src/pages/index.astro', 'src/home']
  if (pathname === '/guides') return ['src/pages/guides/index.astro', 'src/guides']
  const [, folder, page] = /^\/(docs|guides)\/(.+)$/.exec(pathname) ?? []
  return [page === undefined ? `src/pages${pathname}.astro` : `src/${folder}/${page}.mdx`]
}

/** The committer date of the last commit that touched the paths; none without the whole history. */
function committed(root: string, paths: string[]): string | undefined {
  const git = (...args: string[]) =>
    execFileSync('git', args, {
      cwd: root,
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'ignore'],
    }).trim()
  try {
    // A shallow clone dates every file with its oldest commit.
    if (git('rev-parse', '--is-shallow-repository') !== 'false') return undefined
    return git('log', '-1', '--format=%cI', '--', ...paths) || undefined
  } catch {
    return undefined
  }
}

/**
 * The `lastmod` of a page in the sitemap: the newest release for the changelog, else the last commit of the page's
 * source. Never the build time: a date that moves with every deploy teaches a search engine to ignore it.
 */
export function lastModified(pathname: string, root = SITE): string | undefined {
  const path = pathname.replace(/(.)\/$/, '$1')
  if (path === '/changelog')
    return parseChangelog(readFileSync(`${root}/../../CHANGELOG.md`, 'utf8'))[0]?.date.toString()
  return committed(root, sources(path))
}
