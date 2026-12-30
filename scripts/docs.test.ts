import { describe, expect, test } from 'bun:test'
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'

const root = new URL('..', import.meta.url).pathname
const docsDir = 'apps/marketing/src/docs'

const read = (path: string) => readFileSync(join(root, path), 'utf8')

/** Every file under path, relative to the repo; a missing path holds none. */
function files(path: string, keep: (file: string) => boolean = () => true): string[] {
  const full = join(root, path)
  if (!existsSync(full)) return []
  if (!statSync(full).isDirectory()) return keep(path) ? [path] : []
  return readdirSync(full).flatMap((name) => files(relative(root, join(full, name)), keep))
}

const goSources = ['cmd', 'internal']
  .flatMap((dir) => files(dir, (f) => f.endsWith('.go') && !f.endsWith('_test.go')))
  .map(read)
  .join('\n')

/** The first group of every match, without repeats. */
const found = (source: string, pattern: RegExp) => [
  ...new Set([...source.matchAll(pattern)].map((match) => match[1] ?? '')),
]

/** Names whole, so that ROLLHOOK_URL does not pass for ROLLHOOK_URL_X or the other way round. */
const names = (page: string, name: string) =>
  new RegExp(`(?<![A-Za-z0-9_])${name}(?![A-Za-z0-9_])`).test(page)

function missing(page: string, wanted: string[], has = names): string[] {
  expect(wanted.length).toBeGreaterThan(0)
  const text = read(`${docsDir}/${page}.mdx`)
  return wanted.filter((name) => !has(text, name))
}

const code = (page: string, value: string) => page.includes(`\`${value}\``)

describe('the docs cover the code', () => {
  test('settings names every environment variable', () => {
    // Why a variable may be left out.
    const allowed: Record<string, string> = {
      ROLLHOOK_OIDC_ISSUER: 'only the end-to-end stack sets it, to point at its mock issuer',
    }
    const variables = found(
      goSources,
      /(?:os\.Getenv|os\.LookupEnv|\bgetenv|\benvInt|\benvAbsDir)\(\s*"([A-Z][A-Z0-9_]*)"/g,
    ).filter((name) => !(name in allowed))
    expect(missing('settings', variables)).toEqual([])
  })

  test('troubleshooting names every failure and problem kind', () => {
    const failures = found(goSources, /\bFailure[A-Za-z]+\s+FailureKind\s*=\s*"([a-z_]+)"/g)
    const problems = found(goSources, /\b[Pp]roblem[A-Z][A-Za-z]*\s*=\s*"([a-z_]+)"/g)
    expect(problems.length).toBeGreaterThan(0)
    expect(missing('troubleshooting', failures, code)).toEqual([])
    expect(missing('troubleshooting', problems, code)).toEqual([])
  })

  // A Go struct tag takes no constant, so the two enum tags repeat the list.
  test('the failure kinds of openapi.json are the constants', () => {
    const failures = found(goSources, /\bFailure[A-Za-z]+\s+FailureKind\s*=\s*"([a-z_]+)"/g)
    const { schemas } = (
      JSON.parse(read('apps/dashboard/openapi.json')) as {
        components: { schemas: Record<string, { properties: { kind: { enum: string[] } } }> }
      }
    ).components
    for (const schema of ['Failure', 'ServiceJobFailure']) {
      expect(schemas[schema]?.properties.kind.enum.toSorted()).toEqual(failures.toSorted())
    }
  })

  test('cli names every verb and exit code', () => {
    const table = /var verbs = map\[string\]verb\{([\s\S]*?)\n\}/.exec(goSources)?.[1] ?? ''
    const verbs = found(table, /"([a-z]+)":/g)
    const verbRow = (page: string, verb: string) =>
      new RegExp(`^\\| \`${verb}[ \`]`, 'm').test(page)
    expect(missing('cli', verbs, verbRow)).toEqual([])

    const exits = found(goSources, /\bExit[A-Za-z]+\s*=\s*(\d+)/g)
    const exitRow = (page: string, exit: string) =>
      new RegExp(`^\\| ${exit} +\\|`, 'm').test(page.split('## Exit codes')[1] ?? '')
    expect(missing('cli', exits, exitRow)).toEqual([])
  })

  test('api names every path of openapi.json', () => {
    const spec = JSON.parse(read('apps/dashboard/openapi.json')) as { paths: object }
    const has = (page: string, path: string) =>
      new RegExp(`\`(?:[A-Z]+ )?${path.replace(/[{}]/g, '\\$&')}\``).test(page)
    expect(missing('api', Object.keys(spec.paths), has)).toEqual([])
  })

  test('every /docs link resolves to a page', () => {
    const sources = [
      ...files(docsDir),
      ...files('apps/marketing/src/guides'),
      ...files('apps/marketing/src/lib/site.ts'),
      ...files('apps/marketing/src/pages/index.astro'),
      ...files('apps/marketing/src/home'),
      ...files('README.md'),
      ...files('compose.yml'),
      ...files('skills'),
    ]
    // A relative link, or a full one to rollhook.com; docs/*.md of the repo is neither.
    const link =
      /(?:rollhook\.com|(?<![\w./-]))\/docs\/([a-z0-9-]+(?:\/[a-z0-9-]+)*)(?![\w.-]*\.md)/g
    const links = sources.flatMap((source) =>
      found(read(source), link).map((slug) => ({ source, slug })),
    )
    expect(links.length).toBeGreaterThan(0)
    expect(links.filter(({ slug }) => !existsSync(join(root, docsDir, `${slug}.mdx`)))).toEqual([])
  })
})
