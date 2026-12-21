/**
 * E2E: the server finds the group of the Docker socket itself and runs unprivileged
 *
 * The image starts as root; `rollhook serve` reads the gid of the socket, sets it as the only supplementary group,
 * switches to uid and gid 999 and only then opens anything (internal/server/privdrop.go). Each test starts the
 * server image next to the stack (its own container, the host's socket mounted) the way an operator may run it:
 * with no user and no group_add (the reference compose.yml), and with user 999 and group_add (production's file),
 * where the server changes nothing. Both must answer /ready with docker ok, pass the image's health verb and run
 * as uid 999 with the socket's group.
 */
import { execFileSync, spawnSync } from 'node:child_process'
import { afterEach, beforeAll, describe, expect, inject, it } from 'vitest'
import { ROLLHOOK_SECRET, STACK_ID } from '../setup/fixtures.ts'

const stack = inject('stack')
// A small image with coreutils: the server image has neither a shell nor cat, so /proc of the server is read from a
// container in its PID namespace, and the group of the socket from one that mounts it.
const PROBE_IMAGE = 'alpine:3.24'
const SOCKET = '/var/run/docker.sock'

const docker = (args: string[]): string =>
  execFileSync('docker', args, { encoding: 'utf-8', stdio: ['ignore', 'pipe', 'pipe'] }).trim()

// Group of the socket as a container sees it (right on Linux and on Docker Desktop alike, unlike stat on the host).
function socketGid(): string {
  return docker([
    'run',
    '--rm',
    '-v',
    `${SOCKET}:${SOCKET}`,
    PROBE_IMAGE,
    'stat',
    '-c',
    '%g',
    SOCKET,
  ])
}

// The server logs to stderr, and docker logs replays each stream on its own.
function logs(name: string): string {
  const out = spawnSync('docker', ['logs', name], { encoding: 'utf-8' })
  return out.stdout + out.stderr
}

let gid = ''
const started: string[] = []

beforeAll(() => {
  gid = socketGid()
  expect(gid).toMatch(/^\d+$/)
})

afterEach(() => {
  for (const name of started.splice(0)) {
    try {
      docker(['rm', '-f', '-v', name])
    } catch {
      // already gone
    }
  }
})

// Starts the server image with the host's socket and returns its name and the URL of its published port.
function startServer(variant: string, extra: string[]): { name: string; url: string } {
  const name = `rollhook-e2e-socket-${STACK_ID}-${variant}`
  started.push(name)
  docker([
    'run',
    '-d',
    '--name',
    name,
    '--label',
    `rollhook.e2e.stack=${STACK_ID}`,
    '-v',
    `${SOCKET}:${SOCKET}`,
    '-p',
    '127.0.0.1::7700',
    '-e',
    `ROLLHOOK_SECRET=${ROLLHOOK_SECRET}`,
    '-e',
    'ROLLHOOK_URL=http://localhost:7700',
    ...extra,
    stack.serverImage,
  ])
  const published = docker(['port', name, '7700/tcp']).split('\n')[0]!
  return { name, url: `http://${published}` }
}

async function waitForReady(
  name: string,
  url: string,
): Promise<{ status: string; docker: string }> {
  const deadline = Date.now() + 30_000
  let last = 'no answer'
  while (Date.now() < deadline) {
    try {
      const res = await fetch(`${url}/ready`)
      const body = (await res.json()) as { status: string; docker: string }
      if (res.status === 200) return body
      last = `${res.status} ${JSON.stringify(body)}`
    } catch (err) {
      last = String(err)
    }
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  throw new Error(`/ready of ${name} did not turn 200: ${last}\n${logs(name)}`)
}

function procStatus(name: string): Map<string, string> {
  const status = docker([
    'run',
    '--rm',
    `--pid=container:${name}`,
    PROBE_IMAGE,
    'cat',
    '/proc/1/status',
  ])
  return new Map(
    status.split('\n').map((line) => {
      const [key, ...rest] = line.split(':')
      return [key!, rest.join(':').trim()]
    }),
  )
}

function expectUnprivileged(name: string): void {
  const status = procStatus(name)
  // real, effective, saved and filesystem ids
  expect(status.get('Uid')).toBe('999\t999\t999\t999')
  expect(status.get('Gid')).toBe('999\t999\t999\t999')
  expect(status.get('Groups')?.split(/\s+/)).toContain(gid)
}

describe('the Docker socket group', () => {
  it('is found by the server that starts as root and drops to 999', async () => {
    const { name, url } = startServer('root', [])
    expect(await waitForReady(name, url)).toMatchObject({ status: 'ready', docker: 'ok' })
    expect(() => docker(['exec', name, 'rollhook', 'health'])).not.toThrow()
    expectUnprivileged(name)
    expect(logs(name)).toContain('dropped root privileges')
  })

  it('is left to compose when the container starts as 999 with group_add', async () => {
    const { name, url } = startServer('user', ['--user', '999:999', '--group-add', gid])
    expect(await waitForReady(name, url)).toMatchObject({ status: 'ready', docker: 'ok' })
    expect(() => docker(['exec', name, 'rollhook', 'health'])).not.toThrow()
    expectUnprivileged(name)
    expect(logs(name)).not.toContain('dropped root privileges')
  })
})
