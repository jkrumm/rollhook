import { execFileSync } from 'node:child_process'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const _DIR = fileURLToPath(new URL('.', import.meta.url))
export const E2E_DIR = join(_DIR, '..')

export type JobStatus = 'queued' | 'running' | 'success' | 'failed'

export interface JobResult {
  id: string
  app: string
  image_tag: string
  status: JobStatus
  created_at: string
  updated_at: string
  error?: string
  compose_path?: string
  service?: string
}

export const BASE_URL = 'http://localhost:7700'
export const TRAEFIK_URL = 'http://localhost:9080'
export const REGISTRY_HOST = 'localhost:7700'
// App name as derived by the server from image tag: image.split('/').pop().split(':')[0]
export const APP_NAME = 'rollhook-e2e-hello'
// Docker Compose names containers as <project>-<service>-<index>, e.g. hello-world-hello-world-1.
const CONTAINER_NAME_FILTER = 'hello-world-hello-world'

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

export const ROLLHOOK_SECRET = 'e2e-secret-token'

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
