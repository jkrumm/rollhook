/**
 * E2E: Rollout health-check failure + rollback
 *
 * Deploys an image that starts successfully (Bun server listening on port 3000)
 * but whose /health endpoint always returns 503, causing the Docker HEALTHCHECK
 * to report "unhealthy" after a few retries. RollHook should:
 *   1. Scale up the new (unhealthy) container
 *   2. Detect the "unhealthy" status in waitHealthy()
 *   3. Call rollbackContainers() to stop and remove the new container
 *   4. Mark the job as failed
 *   5. Leave the original container untouched (still running)
 */
import type { JobResult } from '../setup/fixtures.ts'
import { beforeAll, describe, expect, it } from 'vitest'
import {
  adminHeaders,
  BASE_URL,
  createAccessToken,
  getContainerCount,
  HELLO_PROJECT,
  REGISTRY_HOST,
  HELLO_IMAGE,
  rollhookCli,
} from '../setup/fixtures.ts'

// Unhealthy image built in global.ts setup: starts on port 3000 but /health → 503
const UNHEALTHY_IMAGE = `${REGISTRY_HOST}/${HELLO_IMAGE}:v-unhealthy`

// What `rollhook why` prints: one object about the last failed job of a service.
interface WhyResult {
  failed: boolean
  job?: { id: string; status: string }
  failure?: { kind: string; message: string; hint: string }
  job_log: string[]
  container_output?: { source: string; lines: string[] }
}

let failedJob: JobResult
let why: { code: number; stdout: string; stderr: string }

beforeAll(async () => {
  // Deploy synchronously — endpoint blocks until the job reaches a terminal state.
  // The compose healthcheck (2s interval, 3 retries, 5s start_period with 1s start_interval)
  // marks the unhealthy container after ~11s, so the total beforeAll time is roughly:
  // pull + scale-up + ~11s healthcheck + rollback.
  const res = await fetch(`${BASE_URL}/deploy`, {
    method: 'POST',
    headers: adminHeaders(),
    body: JSON.stringify({ image_tag: UNHEALTHY_IMAGE }),
  })
  expect(res.status).toBe(500)
  const { job_id } = (await res.json()) as { job_id: string }

  const jobRes = await fetch(`${BASE_URL}/jobs/${job_id}`, { headers: adminHeaders() })
  failedJob = (await jobRes.json()) as JobResult

  // Read at once: the newest failed job of the service is the one this file made.
  why = rollhookCli(createAccessToken('read', 'e2e-why-read'), [
    'why',
    `${HELLO_PROJECT}/hello-world`,
    '--format',
    'json',
  ])
}, 120_000)

describe('rollout health-check failure + rollback', () => {
  it('job reaches failed status', () => {
    expect(failedJob.status).toBe('failed')
  })

  it('error field mentions the unhealthy container', () => {
    expect(failedJob.error).toBeTruthy()
    expect(failedJob.error).toContain('unhealthy')
  })

  it('failure says why: kind unhealthy, a hint, and the container', () => {
    expect(failedJob.failure?.kind).toBe('unhealthy')
    expect(failedJob.failure?.message).toBe(failedJob.error)
    expect(failedJob.failure?.hint).toBeTruthy()
    expect(failedJob.failure?.container?.id).toBeTruthy()
  })

  it("container log holds the app's own output, saved before the rollback removed it", async () => {
    const res = await fetch(`${BASE_URL}/jobs/${failedJob.id}/container-logs`, {
      headers: adminHeaders(),
    })
    expect(res.status).toBe(200)
    const text = await res.text()
    expect(text).toContain('unhealthy-fixture: listening on :3000')
    expect(text).toContain('unhealthy-fixture: /health answers 503')
  })

  it("the app's output never reaches the job log stream", async () => {
    const res = await fetch(`${BASE_URL}/jobs/${failedJob.id}/logs`, { headers: adminHeaders() })
    expect(await res.text()).not.toContain('unhealthy-fixture')
  })

  it('job logs contain rollout step (scale-up happened)', async () => {
    const res = await fetch(`${BASE_URL}/jobs/${failedJob.id}/logs`, { headers: adminHeaders() })
    expect(res.status).toBe(200)
    const text = await res.text()
    expect(text).toContain('[rollout]')
  })

  it('job logs confirm rollback was triggered', async () => {
    const res = await fetch(`${BASE_URL}/jobs/${failedJob.id}/logs`, { headers: adminHeaders() })
    const text = await res.text()
    expect(text).toContain('Rollback triggered')
    expect(text).toContain('[executor] ERROR:')
  })

  it('original container is still running after rollback — exactly 1 container', () => {
    // The unhealthy container must be stopped and removed; the old container survives.
    expect(getContainerCount()).toBe(1)
  })

  it('one `rollhook why` names the cause: kind, hint, job log and the app output', () => {
    expect(why.code).toBe(0)
    const result = JSON.parse(why.stdout) as WhyResult
    expect(result.failed).toBe(true)
    expect(result.job?.id).toBe(failedJob.id)
    expect(result.failure?.kind).toBe('unhealthy')
    expect(result.failure?.hint).toBeTruthy()
    expect(result.job_log.join('\n')).toContain('Rollback triggered')
    expect(result.container_output?.source).toBe('failed_rollout')
    expect(result.container_output?.lines.join('\n')).toContain(
      'unhealthy-fixture: /health answers 503',
    )
  })

  it('failed job appears in ?status=failed list', async () => {
    const res = await fetch(`${BASE_URL}/jobs?status=failed`, { headers: adminHeaders() })
    expect(res.status).toBe(200)
    const jobs = (await res.json()) as Array<{ id: string; status: string }>
    expect(jobs.some((j) => j.id === failedJob.id)).toBe(true)
  })
})
