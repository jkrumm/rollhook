import { afterAll, describe, expect, test } from 'bun:test'
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const SCRIPT = join(import.meta.dirname, 'release-latest.sh')
const dirs: string[] = []

afterAll(() => {
  for (const dir of dirs) rmSync(dir, { recursive: true, force: true })
})

/** The script's run with a git on PATH whose ls-remote lists these tags. */
function latest(version: string, tags: string[], gitExit = 0) {
  const dir = mkdtempSync(join(tmpdir(), 'release-latest-'))
  dirs.push(dir)
  const refs = tags.map((tag) => `${'a'.repeat(40)}\trefs/tags/${tag}\n`).join('')
  writeFileSync(join(dir, 'refs'), refs)
  writeFileSync(join(dir, 'git'), `#!/bin/sh\ncat "${join(dir, 'refs')}"\nexit ${gitExit}\n`)
  chmodSync(join(dir, 'git'), 0o755)
  const result = Bun.spawnSync(['bash', SCRIPT, version], {
    env: { ...process.env, PATH: `${dir}:${process.env.PATH}` },
  })
  return { code: result.exitCode, out: result.stdout.toString().trim() }
}

describe('release-latest.sh', () => {
  const tags = ['v1.8.1', 'v1.9.0', 'v1.10.0']

  test('the newest version is latest', () => {
    expect(latest('v1.10.0', tags)).toEqual({ code: 0, out: 'true' })
  })

  test('an older version is not', () => {
    expect(latest('v1.8.1', tags)).toEqual({ code: 0, out: 'false' })
  })

  test('compares versions, not strings: 1.10.0 is above 1.9.0', () => {
    expect(latest('v1.9.0', tags)).toEqual({ code: 0, out: 'false' })
  })

  test('skips tags that are no version', () => {
    const others = [...tags, 'v2.0.0-rc.1', 'v9', 'nightly', 'v1.10.0^{}', 'cli/v3.0.0']
    expect(latest('v1.10.0', others)).toEqual({ code: 0, out: 'true' })
  })

  test('a dry run is not latest and does not fail', () => {
    expect(latest('dev', tags)).toEqual({ code: 0, out: 'false' })
    expect(latest('dev', [])).toEqual({ code: 0, out: 'false' })
  })

  test('fails when the remote cannot be asked', () => {
    expect(latest('v1.10.0', tags, 128).code).not.toBe(0)
  })
})
