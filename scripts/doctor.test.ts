import { describe, expect, test } from 'bun:test'
import { mkdirSync, mkdtempSync, symlinkSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

// scripts/doctor.sh against a PATH built from symlinks, so a tool is off PATH without touching the machine.
const root = new URL('..', import.meta.url).pathname
const systemTools = ['bash', 'sed', 'cat', 'dirname', 'env', 'uname']

function resolve(tool: string): string | null {
  const out = Bun.spawnSync(['bash', '-c', `command -v ${tool}`], { stdout: 'pipe' })
  return out.exitCode === 0 ? out.stdout.toString().trim() : null
}

function doctor(withTools: string[]): { code: number; out: string } {
  const bin = mkdtempSync(join(tmpdir(), 'doctor-bin-'))
  mkdirSync(bin, { recursive: true })
  for (const tool of [...systemTools, ...withTools]) {
    const path = resolve(tool)
    if (path) symlinkSync(path, join(bin, tool))
  }
  const run = Bun.spawnSync(['bash', join(root, 'scripts/doctor.sh')], {
    env: { PATH: bin, HOME: process.env.HOME ?? '/' },
    stdout: 'pipe',
    stderr: 'pipe',
  })
  return { code: run.exitCode, out: run.stdout.toString() + run.stderr.toString() }
}

describe('make doctor', () => {
  test('golangci-lint off PATH: exit 1, the install command is printed', () => {
    const { code, out } = doctor(['go', 'bun', 'git'])
    expect(code).toBe(1)
    expect(out).toMatch(/MISSING golangci-lint v\d+\.\d+\.\d+/)
    expect(out).toMatch(
      /fix: go install github\.com\/golangci\/golangci-lint\/v2\/cmd\/golangci-lint@v\d+\.\d+\.\d+/,
    )
  })

  test('nothing on PATH: every tool is named with a fix, gotestsum and docker are notes', () => {
    const { code, out } = doctor([])
    expect(code).toBe(1)
    for (const tool of ['go ', 'bun ', 'golangci-lint ', 'node', 'jq', 'git'])
      expect(out).toContain(`MISSING ${tool}`)
    expect(out).toContain('note    gotestsum missing')
    expect(out).toContain('note    docker missing')
    expect(out).toContain('doctor: make check cannot run')
  })
})
