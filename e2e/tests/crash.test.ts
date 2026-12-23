/**
 * E2E: the server is killed in the middle of a rollout
 *
 * A SIGKILL, an out-of-memory stop or a host reboot gives the rollout no chance to clean up: the old and
 * the new container stay side by side. The next start must go back to the containers that ran before the
 * rollout, or the next deploy counts all of them as old and doubles that number.
 *
 * The unhealthy image keeps the rollout between scale-up and drain for about 11 s, which is when the kill comes.
 *
 * A kill during the drain goes the other way: the new container had passed its healthcheck, so the next start
 * finishes the drain. The old one is started again before that, as its restart policy does after a host reboot.
 */
import type { JobResult } from '../setup/fixtures.ts'
import { execFileSync } from 'node:child_process'
import { describe, expect, it } from 'bun:test'
import {
  pushHeaders,
  BASE_URL,
  helloContainers,
  HELLO_IMAGE,
  REGISTRY_HOST,
  rollhookContainer,
  serverUp,
  waitFor,
} from '../setup/fixtures.ts'

const IMAGE_V2 = `${REGISTRY_HOST}/${HELLO_IMAGE}:v2`
const UNHEALTHY_IMAGE = `${REGISTRY_HOST}/${HELLO_IMAGE}:v-unhealthy`

describe('docker kill in the middle of a rollout', () => {
  it('goes back to the old containers on the next start', async () => {
    const before = helloContainers()
    expect(before).toHaveLength(1)
    const container = rollhookContainer()

    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: pushHeaders(),
      body: JSON.stringify({ image_tag: UNHEALTHY_IMAGE }),
    })
    expect(res.status).toBe(200)
    const { job_id } = (await res.json()) as { job_id: string }

    await waitFor('the rollout to scale up', () => helloContainers().length === 2, 60_000)
    execFileSync('docker', ['kill', container], { stdio: 'ignore' })
    // Nobody is left to roll back: both containers run on.
    expect(helloContainers()).toHaveLength(2)

    execFileSync('docker', ['start', container], { stdio: 'ignore' })
    await waitFor('RollHook to come back', serverUp, 60_000)
    await waitFor('the new container to go', () => helloContainers().length === 1, 60_000)
    expect(helloContainers()).toEqual(before)

    const job = (await (
      await fetch(`${BASE_URL}/jobs/${job_id}`, { headers: pushHeaders() })
    ).json()) as JobResult
    expect(job.status).toBe('failed')
    expect(job.failure?.kind).toBe('interrupted')
    const log = await (
      await fetch(`${BASE_URL}/jobs/${job_id}/logs`, { headers: pushHeaders() })
    ).text()
    expect(log).toContain('[reconcile] Rolling hello-world back')
  }, 240_000)

  it('finishes the drain on the next start when both containers come back', async () => {
    const [old, ...others] = helloContainers()
    expect(others).toEqual([])
    const container = rollhookContainer()

    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: pushHeaders(),
      body: JSON.stringify({ image_tag: IMAGE_V2 }),
    })
    expect(res.status).toBe(200)
    const { job_id } = (await res.json()) as { job_id: string }
    const jobLog = async () =>
      (await fetch(`${BASE_URL}/jobs/${job_id}/logs`, { headers: pushHeaders() })).text()

    // The log route streams until the job ends, so the line is read as it arrives. The old container takes 3 s to
    // shut down, so the kill lands in its stop.
    const stream = (await fetch(`${BASE_URL}/jobs/${job_id}/logs`, { headers: pushHeaders() }))
      .body!
    let seen = ''
    for await (const chunk of stream.pipeThrough(new TextDecoderStream())) {
      seen += chunk
      if (seen.includes('Draining old')) break
    }
    expect(seen).toContain('Draining old')
    execFileSync('docker', ['kill', container], { stdio: 'ignore' })
    await waitFor('the old container to stop', () => !helloContainers().includes(old!), 60_000)
    execFileSync('docker', ['start', old!])
    expect(helloContainers()).toHaveLength(2)
    const fresh = helloContainers().filter((id) => id !== old)

    execFileSync('docker', ['start', container], { stdio: 'ignore' })
    await waitFor('RollHook to come back', serverUp, 60_000)
    await waitFor('the old container to go', () => helloContainers().length === 1, 60_000)
    expect(helloContainers()).toEqual(fresh)
    const health = execFileSync('docker', ['inspect', '-f', '{{.State.Health.Status}}', fresh[0]!])
    expect(health.toString().trim()).toBe('healthy')

    const job = (await (
      await fetch(`${BASE_URL}/jobs/${job_id}`, { headers: pushHeaders() })
    ).json()) as JobResult
    expect(job.status).toBe('failed')
    expect(job.failure?.kind).toBe('interrupted')
    expect(await jobLog()).toContain('[reconcile] Finishing the drain of hello-world')
  }, 240_000)
})
