import { afterAll, describe, expect, test } from 'bun:test'
import { chmodSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const SCRIPT = join(import.meta.dirname, 'release-published.sh')
const dirs: string[] = []

afterAll(() => {
  for (const dir of dirs) rmSync(dir, { recursive: true, force: true })
})

/** A checkout holding the notes of 1.2.0, and a gh on PATH that knows the release or does not. */
function run(ghExit: number, heading: string) {
  const cwd = mkdtempSync(join(tmpdir(), 'release-published-'))
  dirs.push(cwd)
  mkdirSync(join(cwd, '.changes'))
  writeFileSync(join(cwd, '.changes', '1.2.0.md'), `${heading}\n\n### Fixed\n\n* A fix\n`)
  writeFileSync(join(cwd, 'gh'), `#!/bin/sh\necho "$@" > gh.args\nexit ${ghExit}\n`)
  chmodSync(join(cwd, 'gh'), 0o755)
  const result = Bun.spawnSync(['bash', SCRIPT, 'v1.2.0'], {
    cwd,
    env: { ...process.env, PATH: `${cwd}:${process.env.PATH}` },
  })
  return { cwd, code: result.exitCode, out: result.stdout.toString() }
}

describe('release-published.sh', () => {
  test('says nothing when the release exists', async () => {
    const { cwd, code, out } = run(0, '## 1.2.0 - 2026-12-02')
    expect(code).toBe(0)
    expect(out).toBe('')
    expect(await Bun.file(join(cwd, 'gh.args')).text()).toBe('release view v1.2.0\n')
  })

  test('says how to finish a release that is missing', () => {
    const { code, out } = run(1, '## 1.2.0 - 2026-12-02')
    expect(code).toBe(1)
    expect(out).toContain(
      "gh release create v1.2.0 --verify-tag --title 'v1.2.0' --notes-file .changes/1.2.0.md\n",
    )
    expect(out).toContain('Re-run failed jobs')
  })

  test('quotes a title for the shell it is pasted into', () => {
    const { out } = run(1, "## 1.2.0 - 2026-12-02 — It's $HOME")
    const title = /--title (.+) --notes-file/.exec(out)?.[1]
    const echoed = Bun.spawnSync(['bash', '-c', `printf %s ${title}`]).stdout.toString()
    expect(echoed).toBe("v1.2.0 — It's $HOME")
  })
})
