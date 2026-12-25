import type { JobResult } from '../setup/fixtures.ts'
import { execFileSync } from 'node:child_process'
import { afterAll, beforeAll, describe, expect, it } from 'bun:test'
import {
  pushHeaders,
  APP_NAME,
  BASE_URL,
  getContainerCount,
  pollJobUntilDone,
  REGISTRY_HOST,
  TRAEFIK_URL,
  HELLO_IMAGE,
} from '../setup/fixtures.ts'

const IMAGE_V1 = `${REGISTRY_HOST}/${HELLO_IMAGE}:v1`
const NONEXISTENT_IMAGE = `${REGISTRY_HOST}/${HELLO_IMAGE}:no-such-tag`
// An image on the host that no container runs: a token deploys only what is on the host, and discovery fails on it at once.
const UNUSED_IMAGE = `${REGISTRY_HOST}/nonexistent-image:v1`

// Single deploy shared across tests that validate the success lifecycle.
// Additional per-test deploys use UNUSED_IMAGE to fail fast at discovery.
let jobId: string
let completedJob: JobResult

afterAll(() => {
  execFileSync('docker', ['rmi', UNUSED_IMAGE], { stdio: 'ignore' })
})

beforeAll(async () => {
  execFileSync('docker', ['tag', IMAGE_V1, UNUSED_IMAGE])
  const res = await fetch(`${BASE_URL}/deploy`, {
    method: 'POST',
    headers: pushHeaders(),
    body: JSON.stringify({ image_tag: IMAGE_V1 }),
  })
  expect(res.status).toBe(200)
  const body = (await res.json()) as { job_id: string; app: string; status: string }
  jobId = body.job_id
  completedJob = await pollJobUntilDone(jobId)
})

describe('deploy API', () => {
  it('rollout leaves the other services of the project alone', () => {
    const sibling = execFileSync(
      'docker',
      ['ps', '--all', '--quiet', '--filter', 'label=com.docker.compose.service=sibling'],
      { encoding: 'utf-8' },
    )
    expect(completedJob.status).toBe('success')
    expect(sibling.trim()).toBe('')
  })

  it('synchronous deploy blocks until complete and returns success status', () => {
    expect(jobId).toBeTruthy()
    expect(completedJob.status).toBe('success')
    expect(completedJob.app).toBe(APP_NAME)
    expect(completedJob.image_tag).toBe(IMAGE_V1)
    expect(completedJob.created_at).toBeTruthy()
    expect(completedJob.updated_at).toBeTruthy()
  })

  it('successful deploy job has compose_path and service populated', async () => {
    const res = await fetch(`${BASE_URL}/jobs/${jobId}`, { headers: pushHeaders() })
    const job = (await res.json()) as Record<string, unknown>
    expect(typeof job.compose_path).toBe('string')
    expect((job.compose_path as string).endsWith('compose.yml')).toBe(true)
    expect(job.service).toBe('hello-world')
  })

  it('successful deploy response does not include error field', async () => {
    const res = await fetch(`${BASE_URL}/jobs/${jobId}`, { headers: pushHeaders() })
    const detail = (await res.json()) as Record<string, unknown>
    // error should be null or absent, not a string
    expect(detail.error == null || detail.error === '').toBe(true)
  })

  it('the log stream of a successful deploy carries every pipeline step', async () => {
    const res = await fetch(`${BASE_URL}/jobs/${jobId}/logs`, { headers: pushHeaders() })
    expect(res.status).toBe(200)
    const text = await res.text()
    for (const step of ['executor', 'discover', 'validate', 'pull', 'rollout'])
      expect(text, step).toContain(`[${step}]`)
  })

  it('deploy with image matching no running container returns 500', async () => {
    // Use an image name with no running containers — discover step fails fast
    const res = await fetch(`${BASE_URL}/deploy`, {
      method: 'POST',
      headers: pushHeaders(),
      body: JSON.stringify({ image_tag: UNUSED_IMAGE }),
    })
    expect(res.status).toBe(500)
    const body = (await res.json()) as { job_id: string; status: string; error: string }
    expect(body.status).toBe('failed')
    expect(body.error).toContain('no Compose container found matching image')

    // compose_path and service must be null — discovery never completed
    const jobRes = await fetch(`${BASE_URL}/jobs/${body.job_id}`, { headers: pushHeaders() })
    const job = (await jobRes.json()) as Record<string, unknown>
    expect(job.compose_path == null).toBe(true)
    expect(job.service == null).toBe(true)
  })

  it('an image the host lacks is refused with 409: a token never pulls', async () => {
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: pushHeaders(),
      body: JSON.stringify({ image_tag: NONEXISTENT_IMAGE }),
    })
    expect(res.status).toBe(409)
  })

  it('deployed version is actually served by the app after success', async () => {
    const res = await fetch(`${TRAEFIK_URL}/version`)
    expect(res.status).toBe(200)
    const body = (await res.json()) as { version: string }
    expect(body.version).toBe('v1')
  })

  it('exactly one container is running after successful deploy', () => {
    // Rolling update must not leave extra containers behind; never too few either
    expect(getContainerCount()).toBe(1)
  })
})
