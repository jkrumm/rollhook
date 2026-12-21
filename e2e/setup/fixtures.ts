import type { StackConfig } from './stack.ts'
import { execFileSync, spawnSync } from 'node:child_process'
import { inject } from 'vitest'
import {
  E2E_DIR,
  pushImage as pushFromPusher,
  pushImageWithWrongToken as pushWithWrongTokenFromPusher,
  pushMultiPlatformImage as pushMultiPlatformFromPusher,
  ROLLHOOK_SECRET,
  stackNames,
} from './stack.ts'

// The stack of this vitest process: global.ts started it and provides its config. Every host, port and name below
// derives from it, so the tests do not know which of the run's stacks they run in.
declare module 'vitest' {
  export interface ProvidedContext {
    stack: StackConfig
  }
}
const stack = inject('stack')
const names = stackNames(stack)

export { E2E_DIR, ROLLHOOK_SECRET }
export const STACK_ID = stack.id

export type JobStatus = 'queued' | 'running' | 'success' | 'failed'

interface JobResult {
  id: string
  app: string
  image_tag: string
  trigger?: string
  status: JobStatus
  created_at: string
  updated_at: string
  error?: string
  failure?: {
    kind: string
    message: string
    hint: string
    container?: { id: string; exit_code?: number; health_output?: string }
  }
  compose_path?: string
  service?: string
}

// Compose project of the hello-world app (what GET /services reports) and of the stack's infrastructure (RollHook, Traefik).
export const HELLO_PROJECT = names.helloProject
const INFRA_PROJECT = names.infraProject

export const BASE_URL = `http://localhost:${stack.rollhookPort}`
export const TRAEFIK_URL = `http://localhost:${stack.traefikPort}`
export const MOCK_OIDC_URL = `http://localhost:${stack.oidcPort}`
export const OTLP_SINK_URL = `http://localhost:${stack.sinkPort}`
export const REGISTRY_HOST = names.registryHost
// Image repository of the hello-world app, one per stack.
export const HELLO_IMAGE = names.helloImage
// App name as derived by the server from image tag: image.split('/').pop().split(':')[0]
export const APP_NAME = names.helloImage
// Docker Compose names containers as <project>-<service>-<index>, e.g. hello-<id>-hello-world-1.
const CONTAINER_NAME_FILTER = `${names.helloProject}-hello-world`

// IDs of the running hello-world containers, sorted.
export function helloContainers(): string[] {
  return execFileSync(
    'docker',
    ['ps', '--filter', `name=${CONTAINER_NAME_FILTER}`, '--format', '{{.ID}}'],
    { encoding: 'utf-8' },
  )
    .split('\n')
    .filter(Boolean)
    .sort()
}

export async function waitFor(
  what: string,
  ok: () => boolean | Promise<boolean>,
  timeoutMs: number,
): Promise<void> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (await ok()) return
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  throw new Error(`${what} did not happen within ${timeoutMs} ms`)
}

// Whether the stack's RollHook answers /health.
export async function serverUp(): Promise<boolean> {
  try {
    return (await fetch(`${BASE_URL}/health`)).ok
  } catch {
    return false
  }
}

// Count running containers whose name starts with the given prefix.
export function getContainerCount(nameFilter: string = CONTAINER_NAME_FILTER): number {
  try {
    const output = execFileSync(
      'docker',
      ['ps', '--filter', `name=${nameFilter}`, '--format', '{{.Names}}'],
      { encoding: 'utf-8' },
    ).trim()
    return output ? output.split('\n').filter(Boolean).length : 0
  } catch {
    return 0
  }
}

// Pushes a tag to RollHook from the stack's pusher daemon (setup/stack.ts), never from the daemon that deploys
// it. A localTag the pusher holds (the hello-world tags setup pushed) needs no host copy.
export function pushImage(localTag: string, remoteTag: string): Promise<void> {
  return pushFromPusher(stack, localTag, remoteTag)
}

// The stack's server container: the rollhook binary inside it is the CLI the tests run.
export function rollhookContainer(): string {
  const container = execFileSync(
    'docker',
    [
      'ps',
      '--quiet',
      '--filter',
      `label=com.docker.compose.project=${INFRA_PROJECT}`,
      '--filter',
      'label=com.docker.compose.service=rollhook',
    ],
    { encoding: 'utf-8' },
  ).trim()
  if (!container) throw new Error(`No rollhook container in project ${INFRA_PROJECT}`)
  return container
}

// An access token minted the way an operator does: by the rollhook binary inside the server container.
export function createAccessToken(scope: 'read' | 'operate', name: string): string {
  return execFileSync(
    'docker',
    ['exec', rollhookContainer(), 'rollhook', 'token', 'create', '--scope', scope, '--name', name],
    { encoding: 'utf-8' },
  ).trim()
}

export interface CliResult {
  code: number
  stdout: string
  stderr: string
}

// Runs a rollhook client verb the way an agent does: the binary in the server container, which reaches the server on
// its own port, with the token in the environment.
export function rollhookCli(token: string, args: string[]): CliResult {
  const run = spawnSync(
    'docker',
    [
      'exec',
      '--env',
      'ROLLHOOK_URL=http://localhost:7700',
      '--env',
      `ROLLHOOK_TOKEN=${token}`,
      rollhookContainer(),
      'rollhook',
      ...args,
    ],
    { encoding: 'utf-8' },
  )
  return { code: run.status ?? -1, stdout: run.stdout, stderr: run.stderr }
}

export function bearer(token: string): HeadersInit {
  return { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }
}

// Rejects: the receiver refuses the credentials.
export function pushImageWithWrongToken(localTag: string, remoteTag: string): Promise<void> {
  return pushWithWrongTokenFromPusher(stack, localTag, remoteTag)
}

export function pushMultiPlatformImage(remoteTag: string): Promise<void> {
  return pushMultiPlatformFromPusher(stack, remoteTag)
}

// The directory of the stack's hello-world compose file.
export function stackDir(): string {
  return names.dir
}

export function adminHeaders(): HeadersInit {
  return { Authorization: `Bearer ${ROLLHOOK_SECRET}`, 'Content-Type': 'application/json' }
}

export function webhookHeaders(): HeadersInit {
  return { Authorization: `Bearer ${ROLLHOOK_SECRET}`, 'Content-Type': 'application/json' }
}

export type { JobResult }

// Start a detached container with the given image and Docker labels.
// Returns the container ID. The container runs `sleep 3600` and is started with
// --rm so it auto-removes when stopped. Callers must remove it in afterAll.
export function startContainerWithLabels(image: string, labels: Record<string, string>): string {
  const args = ['run', '-d', '--rm']
  for (const [k, v] of Object.entries(labels)) args.push('--label', `${k}=${v}`)
  args.push(image, 'sleep', '3600')
  return execFileSync('docker', args, { encoding: 'utf-8' }).trim()
}

// Remove a container by ID. `sleep` as PID 1 ignores SIGTERM, so `docker stop` would wait its
// full 10 s grace period; `rm -f` kills it at once. Silently ignores errors (already removed).
export function stopContainer(id: string): void {
  try {
    execFileSync('docker', ['rm', '-f', id], { stdio: 'ignore' })
  } catch {
    // ignore
  }
}

// Poll /jobs/:id every 200 ms until status is success or failed. Pass webhookHeaders() to mirror
// the real CI journey where rollhook-action only has a webhook token, not an admin token.
export async function pollJobUntilDone(
  jobId: string,
  timeoutMs = 90_000,
  headers: HeadersInit = adminHeaders(),
): Promise<JobResult> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const res = await fetch(`${BASE_URL}/jobs/${jobId}`, { headers })
    const job = (await res.json()) as JobResult
    if (job.status === 'success' || job.status === 'failed') return job
    await new Promise((resolve) => setTimeout(resolve, 200))
  }
  throw new Error(`Job ${jobId} did not complete within ${timeoutMs}ms`)
}
