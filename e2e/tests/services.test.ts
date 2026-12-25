/**
 * E2E: GET /services and the read and operate access tokens.
 *
 * Deploys v1, then v2, and reads the service back with a read token minted by the
 * rollhook binary in the server container. Then an operate token deploys v1 again.
 * What the tokens are refused is covered by the Go tests of internal/api.
 * Runs in any order with the other files: it deploys both versions itself, and only
 * successful deploys of this service count toward rollback_to.
 */
import type { JobResult } from '../setup/fixtures.ts'
import { beforeAll, describe, expect, it } from 'bun:test'
import {
  pushHeaders,
  BASE_URL,
  bearer,
  createAccessToken,
  HELLO_IMAGE,
  HELLO_PROJECT,
  pollJobUntilDone,
  REGISTRY_HOST,
} from '../setup/fixtures.ts'

const IMAGE_V1 = `${REGISTRY_HOST}/${HELLO_IMAGE}:v1`
const IMAGE_V2 = `${REGISTRY_HOST}/${HELLO_IMAGE}:v2`

interface Replica {
  id: string
  health: string
  started_at?: string
}
interface ServiceEntry {
  project: string
  service: string
  image: string
  version: string
  digest: string
  state: string
  replicas: Replica[]
  last_job?: { id: string; status: string; image_tag: string; finished_at?: string }
  rollback_to: string[]
}

let readToken: string
let operateToken: string

async function deploy(imageTag: string): Promise<JobResult> {
  const res = await fetch(`${BASE_URL}/deploy`, {
    method: 'POST',
    headers: pushHeaders(),
    body: JSON.stringify({ image_tag: imageTag }),
  })
  expect(res.status).toBe(200)
  const { job_id } = (await res.json()) as { job_id: string }
  return pollJobUntilDone(job_id)
}

async function helloService(token: string): Promise<ServiceEntry | undefined> {
  const res = await fetch(`${BASE_URL}/services`, { headers: bearer(token) })
  expect(res.status).toBe(200)
  const services = (await res.json()) as ServiceEntry[]
  // The Docker daemon is shared with other stacks: only this stack's project is ours.
  return services.find((s) => s.project === HELLO_PROJECT)
}

beforeAll(async () => {
  readToken = createAccessToken('read', 'e2e-read')
  operateToken = createAccessToken('operate', 'e2e-operate')
  expect((await deploy(IMAGE_V1)).status).toBe('success')
  expect((await deploy(IMAGE_V2)).status).toBe('success')
}, 240_000)

describe('GET /services with a read token', () => {
  it('reports v2 running and healthy, with v1 to roll back to', async () => {
    const service = await helloService(readToken)
    expect(service).toBeDefined()
    expect(service?.service).toBe('hello-world')
    expect(service?.image).toBe(`${REGISTRY_HOST}/${HELLO_IMAGE}`)
    expect(service?.version).toBe('v2')
    expect(service?.digest).toMatch(/^sha256:[0-9a-f]{64}$/)
    expect(service?.state).toBe('running')
    expect(service?.replicas.length).toBeGreaterThan(0)
    for (const replica of service?.replicas ?? []) {
      expect(replica.health).toBe('healthy')
      expect(replica.id).toHaveLength(12)
      expect(Date.parse(replica.started_at ?? '')).not.toBeNaN()
    }
    expect(service?.last_job?.status).toBe('success')
    expect(service?.last_job?.image_tag).toBe(IMAGE_V2)
    // Other files deploy this service too (push.test.ts ships v4 into the same stack): assert on v1, which this file deployed.
    expect(service?.rollback_to).toContain('v1')
  })

  it('never returns environment variables or container labels', async () => {
    const res = await fetch(`${BASE_URL}/services`, { headers: bearer(readToken) })
    const text = await res.text()
    expect(text).not.toContain('com.docker.compose')
    expect(text).not.toContain('rollhook.allowed_repos')
    expect(text).not.toContain('PORT')
  })
})

describe('POST /deploy with an operate token', () => {
  it('deploys an image already on the host without pulling it', async () => {
    const res = await fetch(`${BASE_URL}/deploy`, {
      method: 'POST',
      headers: bearer(operateToken),
      body: JSON.stringify({ image_tag: IMAGE_V1 }),
    })
    expect(res.status).toBe(200)
    const { job_id } = (await res.json()) as { job_id: string }
    const job = await pollJobUntilDone(job_id, 90_000, bearer(operateToken))
    expect(job.status).toBe('success')

    const logs = await fetch(`${BASE_URL}/jobs/${job_id}/logs`, { headers: bearer(operateToken) })
    const text = await logs.text()
    expect(text).toContain('not pulling')
    expect(text).not.toContain('[pull] Pulling')

    const service = await helloService(operateToken)
    expect(service?.version).toBe('v1')
    expect(service?.rollback_to).toContain('v2')
  })
})
