import { describe, expect, test } from 'bun:test'
import { mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

// scripts/coverage.sh against hand-written profiles: each line is a block of N statements, hit or not.
const root = new URL('..', import.meta.url).pathname
const mod = 'github.com/jkrumm/rollhook'

type Block = { file: string; stmts: number; hit: boolean; line?: number }

function floor(blocks: Block[], env: Record<string, string> = {}): { code: number; out: string } {
  const lines = blocks.map(
    (b, i) =>
      `${mod}/${b.file}:${b.line ?? i + 1}.1,${b.line ?? i + 1}.9 ${b.stmts} ${b.hit ? 1 : 0}`,
  )
  const profile = join(mkdtempSync(join(tmpdir(), 'coverage-')), 'cover.out')
  writeFileSync(profile, ['mode: set', ...lines].join('\n') + '\n')
  const run = Bun.spawnSync(['bash', join(root, 'scripts/coverage.sh'), profile], {
    env: { PATH: process.env.PATH ?? '', ...env },
    stdout: 'pipe',
    stderr: 'pipe',
  })
  return { code: run.exitCode, out: run.stdout.toString() + run.stderr.toString() }
}

/** n statements of a package, `hit` of them covered. */
function pkg(dir: string, n: number, hit: number): Block[] {
  return [
    { file: `${dir}/a.go`, stmts: hit, hit: true },
    { file: `${dir}/b.go`, stmts: n - hit, hit: false },
  ].filter((b) => b.stmts > 0)
}

describe('the coverage floor', () => {
  test('passes at 80 % of internal/ and 60 % of each package', () => {
    const { code, out } = floor([...pkg('internal/a', 100, 80), ...pkg('internal/b', 100, 80)])
    expect(code).toBe(0)
    expect(out).toContain('internal/ total')
  })

  test('fails below 80 % over internal/, naming the total', () => {
    const { code, out } = floor([...pkg('internal/a', 100, 79), ...pkg('internal/b', 100, 80)])
    expect(code).toBe(1)
    expect(out).toMatch(/FAIL internal\/: 79\.5% is below the floor of 80%/)
  })

  test('fails when one package is below 60 %, though the total holds', () => {
    const { code, out } = floor([
      ...pkg('internal/big', 1000, 1000),
      ...pkg('internal/small', 10, 5),
    ])
    expect(code).toBe(1)
    expect(out).toMatch(/FAIL internal\/small: 50\.0% is below the package floor of 60%/)
    expect(out).not.toMatch(/FAIL internal\/:/)
  })

  test('a package without a single covered statement fails', () => {
    const { code, out } = floor([
      ...pkg('internal/big', 1000, 1000),
      ...pkg('internal/untested', 3, 0),
    ])
    expect(code).toBe(1)
    expect(out).toContain('FAIL internal/untested: 0.0%')
  })

  test('cmd packages count for the package floor, not for the total', () => {
    const { code, out } = floor([...pkg('internal/a', 100, 100), ...pkg('cmd/rollhook', 100, 50)])
    expect(code).toBe(1)
    expect(out).toContain('FAIL cmd/rollhook')
    expect(out).toMatch(/internal\/ total\s+100\.0%/)
  })

  test('gendocs and test-support packages do not count', () => {
    const { code, out } = floor([
      ...pkg('internal/a', 100, 100),
      ...pkg('cmd/gendocs', 50, 0),
      ...pkg('internal/docker/dockertest', 50, 0),
      ...pkg('internal/telemetry/telemetrytest', 50, 0),
    ])
    expect(code).toBe(0)
    expect(out).not.toContain('gendocs')
    expect(out).not.toContain('dockertest')
    expect(out).not.toContain('telemetrytest')
  })

  test('the floors are the defaults of COVER_TOTAL_MIN and COVER_PKG_MIN', () => {
    const blocks = [...pkg('internal/a', 100, 70)]
    expect(floor(blocks).code).toBe(1)
    expect(floor(blocks, { COVER_TOTAL_MIN: '70' }).code).toBe(0)
    expect(floor(blocks, { COVER_TOTAL_MIN: '70', COVER_PKG_MIN: '75' }).code).toBe(1)
  })

  test('a block that appears twice counts once, covered if any copy was hit', () => {
    const block = { file: 'internal/a/a.go', stmts: 10, hit: false, line: 7 }
    const { code, out } = floor([
      block,
      { ...block, hit: true },
      { ...block, hit: true },
      { file: 'internal/a/b.go', stmts: 0, hit: false },
    ])
    expect(code).toBe(0)
    expect(out).toContain('(10 of 10 statements)')
  })

  test('a profile with nothing under internal/ is no pass', () => {
    const { code, out } = floor(pkg('cmd/rollhook', 10, 10))
    expect(code).toBe(1)
    expect(out).toContain('no statements under internal/')
  })
})
