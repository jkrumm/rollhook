import { afterAll, expect, test } from 'bun:test'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { lastModified } from '../apps/marketing/integrations/sitemap-dates.ts'

const dir = mkdtempSync(join(tmpdir(), 'sitemap-dates-'))
afterAll(() => rmSync(dir, { recursive: true, force: true }))

const repo = join(dir, 'repo')
const site = join(repo, 'apps/marketing')

const git = (args: string[], date?: string) =>
  execFileSync('git', args, {
    cwd: repo,
    stdio: 'ignore',
    env: { ...process.env, ...(date && { GIT_AUTHOR_DATE: date, GIT_COMMITTER_DATE: date }) },
  })

function commit(date: string, ...paths: string[]) {
  for (const path of paths) {
    mkdirSync(dirname(join(repo, path)), { recursive: true })
    writeFileSync(join(repo, path), date)
  }
  git(['add', '.'])
  git(['commit', '--no-verify', '--no-gpg-sign', '-m', date], date)
}

mkdirSync(repo)
git(['init', '--quiet'])
git(['config', 'user.name', 'test'])
git(['config', 'user.email', 'test@example.com'])
writeFileSync(
  join(repo, 'CHANGELOG.md'),
  '# Changelog\n\n## 1.1.0 - 2026-03-04\n\n## 1.0.0 - 2026-01-02\n',
)
commit(
  '2026-01-01T10:00:00+00:00',
  'apps/marketing/src/docs/cli.mdx',
  'apps/marketing/src/pages/index.astro',
)
commit('2026-02-01T10:00:00+00:00', 'apps/marketing/src/docs/api.mdx')
commit('2026-02-01T11:00:00+00:00', 'apps/marketing/src/guides/compose.mdx')
commit('2026-02-02T10:00:00+00:00', 'apps/marketing/src/home/words.ts')

const date = (path: string, root = site) => lastModified(path, root)?.slice(0, 10)

test('a page takes the last commit of its source', () => {
  expect(date('/docs/cli')).toBe('2026-01-01')
  expect(date('/docs/api/')).toBe('2026-02-01')
  expect(date('/')).toBe('2026-02-02')
  expect(date('/guides/compose')).toBe('2026-02-01')
  expect(date('/guides')).toBe('2026-02-01')
  expect(date('/docs/unknown')).toBeUndefined()
})

test('the changelog takes the newest release', () => {
  expect(date('/changelog')).toBe('2026-03-04')
})

test('no history gives no date', () => {
  const shallow = join(dir, 'shallow')
  execFileSync('git', ['clone', '--quiet', '--depth=1', `file://${repo}`, shallow], {
    stdio: 'ignore',
  })
  expect(date('/docs/cli', join(shallow, 'apps/marketing'))).toBeUndefined()

  const bare = join(dir, 'no-git/apps/marketing')
  mkdirSync(bare, { recursive: true })
  expect(date('/docs/cli', bare)).toBeUndefined()
})
