// One E2E stack: everything it owns derives from its id, so stacks (two per run, and runs from other
// worktrees) share one Docker daemon without a name or a port in common. Nothing here imports a test framework: run.ts,
// global.ts and fixtures.ts all use this.
import { execFileSync, spawn } from 'node:child_process'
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
const STACK_LABEL = 'rollhook.e2e.stack'
// A stack older than this is a crashed run's leftover, whoever started it.
const STALE_MS = 2 * 60 * 60 * 1000
// The id of e2e/dev.env: never swept.
const DEV_STACK = 'dev'

export interface StackConfig {
  id: string
  serverImage: string
  rollhookPort: number
  traefikPort: number
  oidcPort: number
  // Host port of the OTLP sink (e2e/otlp-sink) RollHook sends its telemetry to.
  sinkPort: number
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
  // The stack's pusher container (see startPusher).
  pusher: string
  dir: string
}

export function stackNames(stack: StackConfig): StackNames {
  return {
    infraProject: `rollhook-e2e-${stack.id}`,
    helloProject: `hello-${stack.id}`,
    network: `e2e_traefik_${stack.id}`,
    helloImage: `rollhook-e2e-hello-${stack.id}`,
    registryHost: `localhost:${stack.rollhookPort}`,
    pusher: `rollhook-e2e-pusher-${stack.id}`,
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
    E2E_SINK_PORT: String(stack.sinkPort),
    E2E_DRAIN_DELAY_MS: stack.drainDelayMs === null ? '' : String(stack.drainDelayMs),
  }
}

// The stack's server container: the rollhook binary inside it is the CLI the tests run.
export function rollhookContainer(stack: StackConfig): string {
  const container = docker([
    'ps',
    '--quiet',
    '--filter',
    `label=com.docker.compose.project=${stackNames(stack).infraProject}`,
    '--filter',
    'label=com.docker.compose.service=rollhook',
  ]).trim()
  if (!container)
    throw new Error(`No rollhook container in project ${stackNames(stack).infraProject}`)
  return container
}

// An access token minted the way an operator does: by the rollhook binary inside the server container.
export function mintAccessToken(
  stack: StackConfig,
  scope: 'read' | 'operate' | 'push',
  name: string,
): string {
  return docker([
    'exec',
    rollhookContainer(stack),
    'rollhook',
    'token',
    'create',
    '--scope',
    scope,
    '--name',
    name,
  ]).trim()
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

// Every image goes into RollHook's registry from a second Docker daemon, never from the daemon that deploys it: the
// deploying daemon must hold no tag of it, so a deploy only passes when the tag arrived through the registry (the host
// built the layers and may keep them cached; the tag and manifest are what RollHook must deliver). The pusher
// is a dind container on the host network, so localhost and the stack's RollHook port mean the same address there as on
// the host (images are built on the host, the pusher has no build network, and streamed in). Its dockerd shares the
// host daemon's network namespace, so it gets a bridge of its own: `--bridge=none` makes dockerd delete `docker0`,
// which the host daemon needs for every default-network container. `--iptables=false` leaves the host's rules alone.
// The bridge stays on the daemon's VM after teardown: it is shared by every stack and run, idle and harmless.
const PUSHER_IMAGE = 'docker:29-dind'
const PUSHER_BRIDGE = 'rhpusher0'

// Runs a command without blocking the event loop (a push takes seconds and others run beside it); rejects with its
// output on a non-zero exit.
function spawnAsync(command: string, args: string[], input?: Buffer | string): Promise<Buffer> {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, { stdio: ['pipe', 'pipe', 'pipe'] })
    const out: Buffer[] = []
    const err: Buffer[] = []
    child.stdout.on('data', (chunk: Buffer) => out.push(chunk))
    child.stderr.on('data', (chunk: Buffer) => err.push(chunk))
    child.on('error', reject)
    child.on('close', (code) =>
      code === 0
        ? resolve(Buffer.concat(out))
        : reject(
            new Error(
              `${command} ${args.join(' ')} failed (${code}):\n${Buffer.concat(err).toString()}`,
            ),
          ),
    )
    child.stdin.on('error', () => {})
    child.stdin.end(input)
  })
}

function inPusher(stack: StackConfig, args: string[], input?: Buffer | string): Promise<Buffer> {
  return spawnAsync(
    'docker',
    ['exec', ...(input === undefined ? [] : ['-i']), stackNames(stack).pusher, ...args],
    input,
  )
}

export function removePusher(stack: StackConfig): void {
  docker(['rm', '-f', '-v', stackNames(stack).pusher], { ignoreErrors: true })
}

// Starts the stack's pusher, waits for its daemon and logs it in to RollHook's registry.
export async function startPusher(stack: StackConfig, password: string): Promise<void> {
  const names = stackNames(stack)
  removePusher(stack)
  docker([
    'run',
    '-d',
    '--name',
    names.pusher,
    '--privileged',
    '--network',
    'host',
    '--label',
    `${STACK_LABEL}=${stack.id}`,
    '-e',
    'DOCKER_TLS_CERTDIR=',
    '--entrypoint',
    'sh',
    PUSHER_IMAGE,
    '-c',
    // The bridge is made here, in the host's network namespace, because dockerd refuses a bridge of another name that
    // does not exist; a second pusher finds it there already.
    `ip link add ${PUSHER_BRIDGE} type bridge 2>/dev/null; ip addr replace 10.254.254.1/24 dev ${PUSHER_BRIDGE}; ip link set ${PUSHER_BRIDGE} up; exec dockerd-entrypoint.sh "$@"`,
    'sh',
    'dockerd',
    '-H',
    'unix:///var/run/docker.sock',
    `--bridge=${PUSHER_BRIDGE}`,
    '--iptables=false',
    '--ip6tables=false',
  ])
  const deadline = Date.now() + 60_000
  for (;;) {
    try {
      await inPusher(stack, ['docker', 'info'])
      break
    } catch (err) {
      if (Date.now() > deadline || String(err).includes('is not running')) {
        const log = await spawnAsync('sh', [
          '-c',
          'docker logs --tail 40 "$0" 2>&1',
          names.pusher,
        ]).then(
          (b) => b.toString(),
          (e: Error) => e.message,
        )
        throw new Error(`The pusher's daemon did not start:\n${log}`, { cause: err })
      }
      await new Promise((resolve) => setTimeout(resolve, 500))
    }
  }
  await inPusher(
    stack,
    ['docker', 'login', names.registryHost, '--username', 'rollhook', '--password-stdin'],
    password,
  )
}

// Pushes localTag as remoteTag from the pusher. A localTag the pusher does not hold yet is streamed in from the host
// daemon first; a tag the pusher already holds (an earlier push of it) is used as it is.
export async function pushImage(
  stack: StackConfig,
  localTag: string,
  remoteTag: string,
): Promise<void> {
  const held = await inPusher(stack, ['docker', 'image', 'inspect', localTag]).then(
    () => true,
    () => false,
  )
  if (!held)
    await inPusher(stack, ['docker', 'load'], await spawnAsync('docker', ['save', localTag]))
  await inPusher(stack, ['docker', 'tag', localTag, remoteTag])
  await inPusher(stack, ['docker', 'push', remoteTag])
}

// Pushes localTag as remoteTag with a docker config that holds a wrong password, so the push itself is what RollHook
// refuses. Rejects when the push fails, which is what the caller expects.
export async function pushImageWithWrongToken(
  stack: StackConfig,
  localTag: string,
  remoteTag: string,
): Promise<void> {
  const host = stackNames(stack).registryHost
  const auth = Buffer.from('rollhook:definitely-wrong-secret').toString('base64')
  await inPusher(stack, ['docker', 'tag', localTag, remoteTag])
  await inPusher(stack, [
    'sh',
    '-c',
    `set -e; mkdir -p /tmp/wrong-config; printf '%s' '{"auths":{"${host}":{"auth":"${auth}"}}}' > /tmp/wrong-config/config.json; DOCKER_CONFIG=/tmp/wrong-config docker push ${remoteTag}`,
  ])
}

// Builds a one-file image for linux/amd64 and linux/arm64 in the pusher and pushes it as remoteTag: an index of two
// platforms. FROM scratch needs no base image and no emulation, since a COPY runs nothing.
export async function pushMultiPlatformImage(stack: StackConfig, remoteTag: string): Promise<void> {
  await inPusher(stack, [
    'sh',
    '-c',
    `set -e; d=$(mktemp -d); cd "$d"; echo multi > marker; printf 'FROM scratch\\nCOPY marker /marker\\n' > Dockerfile; docker build --platform linux/amd64,linux/arm64 -t ${remoteTag} .; docker push ${remoteTag}`,
  ])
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
