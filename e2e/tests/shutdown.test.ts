/**
 * E2E: docker stop in the middle of a rollout
 *
 * The reference stack gives RollHook `stop_grace_period: 3m` (compose.e2e.yml does too). A stop that
 * arrives while a rollout waits for a container that never gets healthy must leave one replica of the app,
 * not the old and the new container side by side: the server waits for the rollout inside its shutdown
 * budget, and the rollout cleans up after itself.
 *
 * The unhealthy image fails its rollout after about 11 s, well inside the drain, so this test covers the
 * stop that waits for the rollout and the cleanup. The drain running out (cancel, then wait for the cleanup)
 * needs a rollout longer than 140 s and is covered by the Go tests of internal/jobs and cmd/rollhook.
 */
import type { JobResult } from '../setup/fixtures.ts'
import { execFileSync } from 'node:child_process'
import { describe, expect, it } from 'vitest'
import {
  adminHeaders,
  BASE_URL,
  getContainerCount,
  HELLO_IMAGE,
  pollJobUntilDone,
  REGISTRY_HOST,
  rollhookContainer,
} from '../setup/fixtures.ts'

const UNHEALTHY_IMAGE = `${REGISTRY_HOST}/${HELLO_IMAGE}:v-unhealthy`
const GRACE_MS = 180_000

async function waitFor(what: string, ok: () => boolean | Promise<boolean>, timeoutMs: number) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (await ok()) return
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  throw new Error(`${what} did not happen within ${timeoutMs} ms`)
}

const up = async (): Promise<boolean> => {
  try {
    return (await fetch(`${BASE_URL}/health`)).ok
  } catch {
    return false
  }
}

describe('docker stop in the middle of a rollout', () => {
  it('finishes inside the grace period and leaves exactly one replica after the restart', async () => {
    expect(getContainerCount()).toBe(1)
    const container = rollhookContainer()

    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: adminHeaders(),
      body: JSON.stringify({ image_tag: UNHEALTHY_IMAGE }),
    })
    expect(res.status).toBe(200)
    const { job_id } = (await res.json()) as { job_id: string }

    // The rollout has scaled up: the old and the new container exist, and the new one is not healthy.
    await waitFor('the rollout to scale up', () => getContainerCount() === 2, 60_000)

    const stopped = Date.now()
    execFileSync('docker', ['stop', container], { stdio: 'ignore' })
    expect(Date.now() - stopped).toBeLessThan(GRACE_MS)
    const exitCode = execFileSync('docker', ['inspect', '-f', '{{.State.ExitCode}}', container], {
      encoding: 'utf-8',
    }).trim()
    expect(exitCode).toBe('0') // exited by itself, not SIGKILLed (137)

    execFileSync('docker', ['start', container], { stdio: 'ignore' })
    await waitFor('RollHook to come back', up, 60_000)

    const job: JobResult = await pollJobUntilDone(job_id)
    expect(job.status).toBe('failed')
    expect(getContainerCount()).toBe(1)
  }, 240_000)
})
