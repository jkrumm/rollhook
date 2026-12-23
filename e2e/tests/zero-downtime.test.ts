import { afterEach, beforeAll, describe, expect, it } from 'bun:test'
import {
  pushHeaders,
  BASE_URL,
  getContainerCount,
  pollJobUntilDone,
  waitFor,
  REGISTRY_HOST,
  TRAEFIK_URL,
  HELLO_IMAGE,
  HELLO_PROJECT,
} from '../setup/fixtures.ts'

const IMAGE_V1 = `${REGISTRY_HOST}/${HELLO_IMAGE}:v1`
const IMAGE_V2 = `${REGISTRY_HOST}/${HELLO_IMAGE}:v2`

// Ten answers in a row from `version` (500 ms of polling) among those after `from`: one answer
// can still be a lucky pick while Traefik keeps the removed container in its pool.
function settledOn(versions: string[], from: number, version: string) {
  const last = versions.slice(from).slice(-10)
  return last.length === 10 && last.every((v) => v === version)
}

const pollers: { stop(): Promise<void> }[] = []
// A test that throws before its own stop() must not leave its poller running.
afterEach(async () => {
  await Promise.all(pollers.splice(0).map((poller) => poller.stop()))
})

// Polls /version through Traefik every 50 ms, recording each answer and each failure, until
// stop(). stop() waits for the probes still in flight, so nothing lands after the assertions.
function startVersionPoller(errors: string[], versions: string[]) {
  const inFlight = new Set<Promise<void>>()
  const probe = async () => {
    try {
      const res = await fetch(`${TRAEFIK_URL}/version`)
      if (!res.ok) {
        errors.push(`HTTP ${res.status}`)
        return
      }
      versions.push(((await res.json()) as { version: string }).version)
    } catch (err) {
      errors.push(err instanceof Error ? err.message : String(err))
    }
  }
  const timer = setInterval(() => {
    const p = probe()
    inFlight.add(p)
    void p.then(() => inFlight.delete(p))
  }, 50)
  const poller = {
    async stop() {
      clearInterval(timer)
      await Promise.allSettled(inFlight)
    },
  }
  pollers.push(poller)
  return poller
}

beforeAll(async () => {
  // Ensure we're starting from a clean v1 state before the zero-downtime tests run.
  // The synchronous deploy blocks until complete, so we know v1 is fully up when tests begin.
  const res = await fetch(`${BASE_URL}/deploy`, {
    method: 'POST',
    headers: pushHeaders(),
    body: JSON.stringify({ image_tag: IMAGE_V1 }),
  })
  expect(res.status).toBe(200)
  const body = (await res.json()) as { status: string }
  expect(body.status).toBe('success')
}, 120_000)

describe('zero-downtime rolling deployment', () => {
  it('v1 is running and accessible before deployment', async () => {
    const res = await fetch(`${TRAEFIK_URL}/version`)
    expect(res.status).toBe(200)
    const body = (await res.json()) as { version: string }
    expect(body.version).toBe('v1')
  })

  it('exactly one container is running before deployment', () => {
    expect(getContainerCount()).toBe(1)
  })

  it('deploys v2 without dropping requests', async () => {
    // Trigger v2 deployment asynchronously so the traffic poller runs concurrently with rollout
    const deployRes = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: pushHeaders(),
      body: JSON.stringify({ image_tag: IMAGE_V2 }),
    })
    expect(deployRes.status).toBe(200)
    const { job_id } = (await deployRes.json()) as { job_id: string }

    const errors: string[] = []
    const versions: string[] = []
    const initialContainerCount = getContainerCount()
    let maxContainerCount = initialContainerCount
    let minContainerCount = initialContainerCount

    // Version poller: any non-2xx response during rollout means downtime.
    const versionPoller = startVersionPoller(errors, versions)

    // Container count poller: verifies at most 2 instances and never 0 during rollout.
    const containerPoller = setInterval(() => {
      const count = getContainerCount()
      maxContainerCount = Math.max(maxContainerCount, count)
      minContainerCount = Math.min(minContainerCount, count)
    }, 250)
    pollers.push({ stop: async () => clearInterval(containerPoller) })

    const job = await pollJobUntilDone(job_id, 90_000)
    clearInterval(containerPoller)
    expect(job.status).toBe('success')

    // Docker finishes the rollout once v2 is healthy, but Traefik routes to it only after its
    // own healthcheck sees it: wait until the poller has seen v2, or an error for the assertions.
    const deployed = versions.length
    await waitFor(
      'Traefik routing to v2',
      () => errors.length > 0 || settledOn(versions, deployed, 'v2'),
      20_000,
    )
    await versionPoller.stop()

    // Zero-downtime: no HTTP errors during the entire rollout
    expect(errors).toHaveLength(0)

    // Both versions must have been observed: v1 at start, v2 after switchover
    expect(versions.includes('v1')).toBe(true)
    expect(versions.includes('v2')).toBe(true)

    // Rolling deployment invariant: always ≥1 container serving, never >2 simultaneously
    expect(minContainerCount).toBeGreaterThanOrEqual(1)
    expect(maxContainerCount).toBeLessThanOrEqual(2)

    // Pipeline logs: all four steps must appear, no executor error
    const logsRes = await fetch(`${BASE_URL}/jobs/${job_id}/logs`, { headers: pushHeaders() })
    expect(logsRes.status).toBe(200)
    const logText = await logsRes.text()
    expect(logText).toContain('[discover] ')
    expect(logText).toContain('[validate]')
    expect(logText).toContain('[pull] ')
    expect(logText).toContain('[rollout]')
    expect(logText).not.toContain('[executor] ERROR:')
  })

  it('v2 is serving after deployment', async () => {
    const res = await fetch(`${TRAEFIK_URL}/version`)
    expect(res.status).toBe(200)
    const body = (await res.json()) as { version: string }
    expect(body.version).toBe('v2')
  })

  it('exactly one container is running after deployment', () => {
    // Rolling update must not leave extra containers behind
    expect(getContainerCount()).toBe(1)
  })
})

// A rollback is a normal deploy of the older image that sits on the host: the same rollout, so the same promise.
describe('rollback', () => {
  it('returns to v1 with no failed request, and records the job as a rollback', async () => {
    const services = (await (
      await fetch(`${BASE_URL}/services`, { headers: pushHeaders() })
    ).json()) as {
      project: string
      service: string
      version: string
      rollback_to: string[]
    }[]
    const hello = services.find((s) => s.project === HELLO_PROJECT && s.service === 'hello-world')
    expect(hello?.version).toBe('v2')
    expect(hello?.rollback_to[0]).toBe('v1')

    const errors: string[] = []
    const versions: string[] = []
    const poller = startVersionPoller(errors, versions)

    const res = await fetch(`${BASE_URL}/rollback?async=true`, {
      method: 'POST',
      headers: pushHeaders(),
      body: JSON.stringify({ service: 'hello-world', project: HELLO_PROJECT }),
    })
    expect(res.status).toBe(200)
    const { job_id, image_tag } = (await res.json()) as { job_id: string; image_tag: string }
    expect(image_tag).toBe(IMAGE_V1)

    const job = await pollJobUntilDone(job_id, 90_000)
    expect(job.status).toBe('success')
    // Traefik routes back to v1 only after its healthcheck sees the rolled-back container.
    const rolledBack = versions.length
    await waitFor(
      'Traefik routing back to v1',
      () => errors.length > 0 || settledOn(versions, rolledBack, 'v1'),
      20_000,
    )
    await poller.stop()
    expect(job.trigger).toBe('rollback')
    expect(errors).toHaveLength(0)
    expect(versions).toContain('v2')
    expect(versions).toContain('v1')

    const after = await fetch(`${TRAEFIK_URL}/version`)
    expect(((await after.json()) as { version: string }).version).toBe('v1')
    expect(getContainerCount()).toBe(1)

    const logText = await (
      await fetch(`${BASE_URL}/jobs/${job_id}/logs`, { headers: pushHeaders() })
    ).text()
    expect(logText).toContain('[pull] ')
    expect(logText).toContain('not pulling')
    expect(logText).not.toContain('[executor] ERROR:')
  }, 120_000)

  it('refuses an image that is not on the host with the tags that are', async () => {
    const res = await fetch(`${BASE_URL}/rollback?async=true`, {
      method: 'POST',
      headers: pushHeaders(),
      body: JSON.stringify({ service: 'hello-world', project: HELLO_PROJECT, to: 'v-gone' }),
    })
    expect(res.status).toBe(409)
    expect(await res.text()).toContain('available to roll back to')
  })
})
