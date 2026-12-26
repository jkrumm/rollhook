import { afterAll, beforeAll, describe, expect, test } from 'bun:test'
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

// apps/marketing/public/install.sh against a fake release: the four archives and their checksums.txt, served locally.
const root = new URL('..', import.meta.url).pathname
const script = join(root, 'apps/marketing/public/install.sh')
const work = mkdtempSync(join(tmpdir(), 'install-'))
const requested: string[] = []
let checksums = ''
let server: ReturnType<typeof Bun.serve>

function archive(name: string, version: string, run = `echo "rollhook ${version}"`): Uint8Array {
  const dir = join(work, 'release', name)
  mkdirSync(dir, { recursive: true })
  writeFileSync(join(dir, 'rollhook'), `#!/bin/sh\n${run}\n`)
  chmodSync(join(dir, 'rollhook'), 0o755)
  const out = join(work, 'release', `${name}-${version}.tar.gz`)
  Bun.spawnSync(['tar', '-C', dir, '-czf', out, 'rollhook'])
  return readFileSync(out)
}

const names = ['darwin_arm64', 'darwin_amd64', 'linux_arm64', 'linux_amd64'].map(
  (target) => `rollhook_${target}.tar.gz`,
)
const releases = new Map<string, Uint8Array>()

beforeAll(() => {
  for (const name of names) {
    releases.set(`/latest/download/${name}`, archive(name, '2.0.0'))
    releases.set(`/download/v1.32.0/${name}`, archive(name, '1.32.0'))
    releases.set(`/download/v0.0.1/${name}`, archive(name, '0.0.1', 'exit 126'))
  }
  checksums = 'ok'
  server = Bun.serve({
    port: 0,
    fetch(req) {
      const { pathname } = new URL(req.url)
      requested.push(pathname)
      if (pathname.endsWith('/checksums.txt')) {
        const prefix = pathname.slice(0, -'checksums.txt'.length)
        const lines = names.map((name) => {
          const body = releases.get(prefix + name)!
          const sum = new Bun.CryptoHasher('sha256').update(body).digest('hex')
          return `${checksums === 'wrong' ? '0'.repeat(64) : sum}  ${name}`
        })
        return new Response(checksums === 'missing' ? '' : `${lines.join('\n')}\n`)
      }
      const body = releases.get(pathname)
      return body ? new Response(body) : new Response('not found', { status: 404 })
    },
  })
})

afterAll(() => {
  void server.stop(true)
  rmSync(work, { recursive: true, force: true })
})

async function install(env: Record<string, string> = {}, fakes: Record<string, string> = {}) {
  const home = mkdtempSync(join(work, 'home-'))
  const bin = join(home, 'fakes')
  mkdirSync(bin)
  for (const [name, body] of Object.entries(fakes)) {
    writeFileSync(join(bin, name), `#!/bin/sh\n${body}\n`)
    chmodSync(join(bin, name), 0o755)
  }
  const temp = join(home, 'tmp')
  mkdirSync(temp)
  const child = Bun.spawn(['sh', script], {
    env: {
      HOME: home,
      TMPDIR: temp,
      PATH: `${bin}:${process.env.PATH ?? ''}`,
      ROLLHOOK_DOWNLOAD_BASE: `http://localhost:${server.port}`,
      ...env,
    },
    stdout: 'pipe',
    stderr: 'pipe',
  })
  const [stdout, stderr, code] = await Promise.all([
    new Response(child.stdout).text(),
    new Response(child.stderr).text(),
    child.exited,
  ])
  const dir = env.ROLLHOOK_INSTALL_DIR ?? join(home, '.local/bin')
  return { code, stdout, stderr, dir, binary: join(dir, 'rollhook'), temp }
}

describe('install.sh', () => {
  test('installs the latest release and says what comes next', async () => {
    const run = await install()
    expect(run.stderr).toBe('')
    expect(run.code).toBe(0)
    expect(run.stdout).toContain(`installed rollhook 2.0.0 to ${run.binary}`)
    expect(run.stdout).toContain(`${run.dir} is not on PATH`)
    expect(run.stdout).toContain('rollhook doctor')
    expect(readdirSync(run.dir)).toEqual(['rollhook'])
    // bash leaves nothing behind; macOS's mktemp ignores TMPDIR, so this proves the Linux run.
    expect(readdirSync(run.temp)).toEqual([])
  })

  test('installs a pinned version, with or without the v', async () => {
    for (const version of ['1.32.0', 'v1.32.0']) {
      const run = await install({ ROLLHOOK_VERSION: version })
      expect(run.stdout).toContain('installed rollhook 1.32.0')
    }
  })

  test('replaces an installed binary, with no PATH hint for a directory on PATH', async () => {
    const dir = mkdtempSync(join(work, 'bin-'))
    writeFileSync(join(dir, 'rollhook'), 'old')
    const run = await install({
      ROLLHOOK_INSTALL_DIR: dir,
      PATH: `${dir}:${process.env.PATH ?? ''}`,
    })
    expect(run.code).toBe(0)
    expect(readFileSync(run.binary, 'utf8')).toContain('2.0.0')
    expect(run.stdout).not.toContain('not on PATH')
    expect(readdirSync(dir)).toEqual(['rollhook'])
  })

  test('keeps the installed binary when the downloaded one does not run', async () => {
    const dir = mkdtempSync(join(work, 'bin-'))
    writeFileSync(join(dir, 'rollhook'), 'old')
    const run = await install({ ROLLHOOK_INSTALL_DIR: dir, ROLLHOOK_VERSION: '0.0.1' })
    expect(run.code).toBe(1)
    expect(run.stderr).toContain('does not run')
    expect(readFileSync(run.binary, 'utf8')).toBe('old')
    expect(readdirSync(dir)).toEqual(['rollhook'])
  })

  test.each([
    ['wrong', 'does not match'],
    ['missing', 'no line for'],
  ])('refuses a %s checksum', async (mode, says) => {
    checksums = mode
    try {
      const run = await install()
      expect(run.code).toBe(1)
      expect(run.stderr).toContain(says)
      expect(existsSync(run.binary)).toBe(false)
    } finally {
      checksums = 'ok'
    }
  })

  test.each([
    ['MINGW64_NT', 'x86_64', 'use WSL'],
    ['Linux', 'riscv64', 'amd64 and arm64 only'],
  ])('refuses %s on %s before any download', async (kernel, machine, says) => {
    requested.length = 0
    const run = await install({}, { uname: `[ "$1" = -s ] && echo ${kernel} || echo ${machine}` })
    expect(run.code).toBe(1)
    expect(run.stderr).toContain(says)
    expect(requested).toEqual([])
  })

  test.each([
    ['Darwin', 'x86_64', '1', 'darwin_arm64'],
    ['Darwin', 'x86_64', '0', 'darwin_amd64'],
    ['Linux', 'aarch64', '', 'linux_arm64'],
  ])('on %s %s (arm64 hardware: %s) takes %s', async (kernel, machine, arm, target) => {
    requested.length = 0
    const run = await install(
      {},
      {
        uname: `[ "$1" = -s ] && echo ${kernel} || echo ${machine}`,
        sysctl: `echo ${arm}`,
      },
    )
    expect(run.code).toBe(0)
    expect(requested).toContain(`/latest/download/rollhook_${target}.tar.gz`)
  })
})
