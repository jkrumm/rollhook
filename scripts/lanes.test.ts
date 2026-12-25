import { afterAll, beforeAll, describe, expect, test } from 'bun:test'
import { spawnSync } from 'node:child_process'
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'

// .github/lanes.sh against a throwaway repository that carries the real .github/lanes: which lanes a change starts.
const github = new URL('../.github/', import.meta.url).pathname
const root = mkdtempSync(join(tmpdir(), 'lanes-'))

function git(...args: string[]): string {
  const out = spawnSync('git', args, { cwd: root, encoding: 'utf8' })
  if (out.status !== 0) throw new Error(`git ${args.join(' ')}: ${out.stderr}`)
  return out.stdout.trim()
}

function put(path: string): void {
  mkdirSync(dirname(join(root, path)), { recursive: true })
  writeFileSync(join(root, path), `${Math.random()}\n`)
}

const TREE = [
  'cmd/main.go',
  'internal/a.go',
  'internal/a_test.go',
  'scripts/coverage.sh',
  'scripts/image-smoke.sh',
  'e2e/fixtures/validate/compose.yml',
  'go.mod',
  'go.sum',
  '.golangci.yml',
  'Dockerfile',
  'package.json',
  'bun.lock',
  'README.md',
  'docs/a.md',
  'scripts/a.ts',
  'e2e/package.json',
  'e2e/tests/a.test.ts',
  '.dockerignore',
  'apps/dashboard/package.json',
  'apps/dashboard/openapi.json',
  'apps/dashboard/src/a.ts',
  'apps/marketing/package.json',
  'apps/marketing/src/a.astro',
  '.github/workflows/ci.yml',
  '.github/workflows/release.yml',
  'Makefile',
]

beforeAll(() => {
  git('init', '-q', '-b', 'master')
  git('config', 'user.email', 't@example.com')
  git('config', 'user.name', 't')
  for (const path of TREE) put(path)
  mkdirSync(join(root, '.github'), { recursive: true })
  for (const name of ['lanes', 'lanes.sh']) cpSync(join(github, name), join(root, '.github', name))
  git('add', '-A')
  git('commit', '-qm', 'base')
})

afterAll(() => rmSync(root, { recursive: true, force: true }))

/** The lines lanes.sh writes to its output file (stdout is a socket under spawnSync on Linux, which `>>/dev/stdout` cannot open). */
function runLanes(before: string): { status: number | null; lines: string[] } {
  const output = join(root, '..', `${root.split('/').pop()}.out`)
  writeFileSync(output, '')
  const out = spawnSync('bash', [join(root, '.github/lanes.sh')], {
    cwd: root,
    encoding: 'utf8',
    env: { PATH: process.env.PATH ?? '', EVENT: 'push', BEFORE: before, GITHUB_OUTPUT: output },
  })
  const lines = readFileSync(output, 'utf8').trim().split('\n').filter(Boolean)
  rmSync(output)
  return { status: out.status, lines }
}

/** The lanes a commit touching `paths` starts, read as a push of that one commit. */
function lanes(...paths: string[]): Record<string, boolean> {
  const before = git('rev-parse', 'HEAD')
  for (const path of paths) put(path)
  git('add', '-A')
  git('commit', '-qm', 'change')
  const { status, lines } = runLanes(before)
  expect(status).toBe(0)
  return Object.fromEntries(
    lines
      .map((line) => line.split('=') as [string, string])
      .map(([lane, value]) => [lane, value === 'true']),
  )
}

describe('lanes.sh', () => {
  test('a change of the website alone skips the container suite and the Go lane', () => {
    expect(lanes('apps/marketing/src/a.astro')).toEqual({
      js: true,
      go: false,
      e2e: false,
      suite: false,
    })
  })

  test('documentation alone skips the container suite and the Go lane', () => {
    expect(lanes('docs/a.md', 'README.md')).toEqual({
      js: true,
      go: false,
      e2e: false,
      suite: false,
    })
  })

  test('a dependency bump of the website (package.json, bun.lock, its package.json) is js only', () => {
    expect(lanes('package.json', 'bun.lock', 'apps/marketing/package.json')).toEqual({
      js: true,
      go: false,
      e2e: false,
      suite: false,
    })
  })

  test('the e2e workspace package.json runs the container suite', () => {
    expect(lanes('e2e/package.json')).toMatchObject({ js: true, e2e: true, suite: true })
  })

  test('the dashboard package.json builds the image and skips the container suite', () => {
    expect(lanes('apps/dashboard/package.json')).toMatchObject({
      js: true,
      e2e: true,
      suite: false,
    })
  })

  test('a Go change runs go and e2e, and not js', () => {
    expect(lanes('internal/a.go')).toEqual({ js: false, go: true, e2e: true, suite: true })
    expect(lanes('go.sum')).toEqual({ js: false, go: true, e2e: true, suite: true })
  })

  test('the dashboard alone builds the image and skips the container suite', () => {
    expect(lanes('apps/dashboard/src/a.ts')).toEqual({
      js: true,
      go: false,
      e2e: true,
      suite: false,
    })
  })

  test('a Go test file alone builds the image and skips the container suite', () => {
    expect(lanes('internal/a_test.go')).toEqual({ js: false, go: true, e2e: true, suite: false })
  })

  test('a Go test file beside a source file runs the container suite', () => {
    expect(lanes('internal/a_test.go', 'internal/a.go')).toMatchObject({ suite: true })
  })

  test('the coverage script runs the Go lane', () => {
    expect(lanes('scripts/coverage.sh')).toEqual({ js: true, go: true, e2e: false, suite: false })
  })

  test('the validate fixtures, which Go tests read, run the Go lane', () => {
    expect(lanes('e2e/fixtures/validate/compose.yml')).toMatchObject({ go: true, suite: true })
  })

  test('the image smoke test runs the job it is part of', () => {
    expect(lanes('scripts/image-smoke.sh')).toMatchObject({ e2e: true, go: false })
  })

  test('the linter configuration is Go only', () => {
    expect(lanes('.golangci.yml')).toEqual({ js: false, go: true, e2e: false, suite: false })
  })

  test('the Dockerfile runs the container suite', () => {
    expect(lanes('Dockerfile')).toMatchObject({ e2e: true, go: false, suite: true })
  })

  test('.dockerignore runs the container suite', () => {
    expect(lanes('.dockerignore')).toMatchObject({ e2e: true, go: false, suite: true })
  })

  test('the root tsconfig.json, which the image copies, runs the container suite', () => {
    expect(lanes('tsconfig.json')).toMatchObject({ js: true, e2e: true, go: false, suite: true })
  })

  test('the OpenAPI spec runs the drift check, builds the image and skips the container suite', () => {
    expect(lanes('apps/dashboard/openapi.json')).toMatchObject({
      go: true,
      e2e: true,
      suite: false,
    })
  })

  test('the workflow, the gate and the Makefile run every lane', () => {
    for (const path of ['.github/workflows/ci.yml', '.github/gate.sh', 'Makefile'])
      expect({ path, ...lanes(path) }).toEqual({
        path,
        js: true,
        go: true,
        e2e: true,
        suite: true,
      })
  })

  test('another workflow runs js only', () => {
    expect(lanes('.github/workflows/release.yml')).toEqual({
      js: true,
      go: false,
      e2e: false,
      suite: false,
    })
  })

  test('a base that cannot be read runs every lane', () => {
    put('docs/a.md')
    git('add', '-A')
    git('commit', '-qm', 'x')
    expect(runLanes('0'.repeat(40)).lines.sort()).toEqual([
      'e2e=true',
      'go=true',
      'js=true',
      'suite=true',
    ])
  })
})

describe('ci.yml', () => {
  type Workflow = {
    jobs: Record<
      string,
      { outputs?: Record<string, string>; steps: { name?: string; run?: string; if?: string }[] }
    >
  }
  const workflow = Bun.YAML.parse(
    readFileSync(join(github, 'workflows/ci.yml'), 'utf8'),
  ) as Workflow

  // An `== 'true'` would skip the suite on an empty output.
  test('the pre-pull and make e2e run unless suite is false', () => {
    expect(workflow.jobs.lanes?.outputs?.suite).toBe('${{ steps.lanes.outputs.suite }}')
    const steps = (workflow.jobs.e2e?.steps ?? []).filter(
      (step) => step.run === 'make e2e' || step.name?.startsWith('Pre-pull'),
    )
    expect(steps.map((step) => step.if)).toEqual([
      "needs.lanes.outputs.suite != 'false'",
      "needs.lanes.outputs.suite != 'false'",
    ])
  })
})
