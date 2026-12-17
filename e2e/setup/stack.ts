// One E2E stack: everything it owns derives from its id, so stacks (two per run, and runs from other
// worktrees) share one Docker daemon without a name or a port in common. No vitest import: run.ts,
// global.ts and fixtures.ts all use this.
import { execFileSync } from 'node:child_process'
import { existsSync, readdirSync, rmSync, statSync } from 'node:fs'
import { createServer } from 'node:net'
import { join } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

export const E2E_DIR = join(fileURLToPath(new URL('.', import.meta.url)), '..')
export const ROOT = join(E2E_DIR, '..')
export const ROLLHOOK_SECRET = 'e2e-secret-token'

// Every container of a stack (infrastructure and hello-world) carries this label: Traefik's provider
// constraint, the sweep and the teardown all key on it.
export const STACK_LABEL = 'rollhook.e2e.stack'
// A stack older than this is a crashed run's leftover, whoever started it.
export const STALE_MS = 2 * 60 * 60 * 1000
// The id of e2e/dev.env: never swept.
const DEV_STACK = 'dev'

export interface StackConfig {
  id: string
  serverImage: string
  rollhookPort: number
  traefikPort: number
  oidcPort: number
  // RollHook's wait before it stops the old containers; the stack that runs zero-downtime.test.ts keeps the default.
  drainDelayMs: number | null
}

export interface StackNames {
  infraProject: string
  helloProject: string
  network: string
  // Image repository of the hello-world app: RollHook discovers and prunes by this name on the shared daemon.
  helloImage: string
  registryHost: string
  dir: string
}

export function stackNames(stack: StackConfig): StackNames {
  return {
    infraProject: `rollhook-e2e-${stack.id}`,
    helloProject: `hello-${stack.id}`,
    network: `e2e_traefik_${stack.id}`,
    helloImage: `rollhook-e2e-hello-${stack.id}`,
    registryHost: `localhost:${stack.rollhookPort}`,
    // RollHook runs the rollout from the compose file's directory and compose names the project after it, so the
    // directory is named like the project the stack starts.
    dir: join(E2E_DIR, '.stacks', stack.id, `hello-${stack.id}`),
  }
}

// Variables the compose files interpolate.
export function composeEnv(stack: StackConfig): Record<string, string> {
  const names = stackNames(stack)
  return {
    PROJECT_ROOT: ROOT,
    ROLLHOOK_SECRET,
    E2E_STACK: stack.id,
    E2E_NETWORK: names.network,
    E2E_SERVER_IMAGE: stack.serverImage,
    E2E_ROLLHOOK_PORT: String(stack.rollhookPort),
    E2E_TRAEFIK_PORT: String(stack.traefikPort),
    E2E_OIDC_PORT: String(stack.oidcPort),
    E2E_DRAIN_DELAY_MS: stack.drainDelayMs === null ? '' : String(stack.drainDelayMs),
  }
}

export function readStackEnv(): StackConfig {
  const raw = process.env.E2E_STACK_CONFIG
  if (!raw)
    throw new Error(
      'E2E_STACK_CONFIG is not set: run the suite through `bun run test` (e2e/run.ts).',
    )
  return JSON.parse(raw) as StackConfig
}

export function docker(args: string[], opts: { ignoreErrors?: boolean } = {}): string {
  try {
    return execFileSync('docker', args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] })
  } catch (err) {
    if (opts.ignoreErrors) return ''
    throw err
  }
}

function lines(output: string): string[] {
  return output.split('\n').filter(Boolean)
}

// Free host ports below the ephemeral range, none shared between the ports asked for. The probes stay open
// until every port is chosen. Another run may take one before Docker binds it; that is a failed start, not a mix-up.
export async function freePorts(count: number): Promise<number[]> {
  const probes: ReturnType<typeof createServer>[] = []
  const ports: number[] = []
  try {
    while (ports.length < count) {
      const port = 20_000 + Math.floor(Math.random() * 12_000)
      if (ports.includes(port)) continue
      const probe = createServer()
      const bound = await new Promise<boolean>((resolve) => {
        probe.once('error', () => resolve(false))
        probe.listen(port, () => resolve(true))
      })
      if (!bound) continue
      probes.push(probe)
      ports.push(port)
    }
  } finally {
    await Promise.all(probes.map((p) => new Promise((resolve) => p.close(resolve))))
  }
  return ports
}

// docker login and logout rewrite ~/.docker/config.json as a whole, so two stacks (or two runs) doing it at once
// lose an entry. A directory is the lock; one older than a minute belongs to a dead process.
export async function withDockerConfigLock<T>(fn: () => T | Promise<T>): Promise<T> {
  const lock = join(process.env.TMPDIR ?? '/tmp', 'rollhook-e2e-docker-config.lock')
  const deadline = Date.now() + 120_000
  for (;;) {
    try {
      execFileSync('mkdir', [lock], { stdio: 'ignore' })
      break
    } catch {
      try {
        if (Date.now() - statSync(lock).mtimeMs > 60_000)
          rmSync(lock, { recursive: true, force: true })
      } catch {}
      if (Date.now() > deadline) throw new Error(`Could not take ${lock}`)
      await new Promise((resolve) => setTimeout(resolve, 100))
    }
  }
  try {
    return await fn()
  } finally {
    rmSync(lock, { recursive: true, force: true })
  }
}

// Removes what one stack owns: its containers (by label, hello-world rollouts included), its network, every image
// of its hello-world repository (local and registry tags) and the files it wrote. Safe to repeat.
export function removeStack(id: string): void {
  const containers = lines(
    docker(['ps', '-a', '-q', '--filter', `label=${STACK_LABEL}=${id}`], { ignoreErrors: true }),
  )
  if (containers.length > 0) docker(['rm', '-f', '-v', ...containers], { ignoreErrors: true })
  docker(['network', 'rm', `e2e_traefik_${id}`], { ignoreErrors: true })
  const images = lines(
    docker(['images', '--format', '{{.Repository}}:{{.Tag}}'], { ignoreErrors: true }),
  ).filter(
    (ref) =>
      ref.includes(`rollhook-e2e-hello-${id}:`) || ref.startsWith(`rollhook-validate-nohc-${id}:`),
  )
  if (images.length > 0) docker(['rmi', ...images], { ignoreErrors: true })
  rmSync(join(E2E_DIR, '.stacks', id), { recursive: true, force: true })
}

// Stacks of this machine's Docker daemon, with the time their newest container or network was created.
function listStacks(): Map<string, number> {
  const newest = new Map<string, number>()
  const note = (id: string, created: string): void => {
    const at = Date.parse(created)
    if (Number.isNaN(at)) return
    newest.set(id, Math.max(newest.get(id) ?? 0, at))
  }
  const containers = lines(
    docker(['ps', '-a', '-q', '--filter', `label=${STACK_LABEL}`], { ignoreErrors: true }),
  )
  if (containers.length > 0) {
    const rows = docker(
      [
        'inspect',
        '--format',
        `{{index .Config.Labels "${STACK_LABEL}"}} {{.Created}}`,
        ...containers,
      ],
      { ignoreErrors: true },
    )
    for (const row of lines(rows)) {
      const [id, created] = row.split(' ')
      if (id && created) note(id, created)
    }
  }
  const networks = lines(
    docker(['network', 'ls', '--filter', 'name=e2e_traefik_', '--format', '{{.Name}}'], {
      ignoreErrors: true,
    }),
  )
  if (networks.length > 0) {
    // json: the plain Go time prints with spaces, and Date.parse needs the RFC 3339 form.
    const rows = docker(
      ['network', 'inspect', '--format', '{{.Name}} {{json .Created}}', ...networks],
      {
        ignoreErrors: true,
      },
    )
    for (const row of lines(rows)) {
      const [name, created] = row.split(' ')
      if (name?.startsWith('e2e_traefik_') && created)
        note(name.slice('e2e_traefik_'.length), created.replaceAll('"', ''))
    }
  }
  return newest
}

// The start-up sweep: removes every stack older than STALE_MS (any run, any worktree) and the server image tag of its
// run. A stack of a live run is never older than the run. The directory listing covers a crash before a container
// existed.
export function sweepStale(now = Date.now()): string[] {
  const stale = new Set<string>()
  for (const [id, at] of listStacks()) if (now - at > STALE_MS) stale.add(id)
  // `bun run dev:server` keeps the stack of e2e/dev.env up for as long as the developer works.
  stale.delete(DEV_STACK)
  const dir = join(E2E_DIR, '.stacks')
  if (existsSync(dir)) {
    for (const id of readdirSync(dir)) {
      if (id !== DEV_STACK && now - statSync(join(dir, id)).mtimeMs > STALE_MS) stale.add(id)
    }
  }
  for (const id of stale) {
    removeStack(id)
    docker(['rmi', `rollhook-e2e-server:${id.slice(0, -1)}`], { ignoreErrors: true })
  }
  return [...stale]
}
