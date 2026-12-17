/**
 * E2E: the rollhook command line against the stack: status, deploy --wait and verify, with the tokens an agent holds.
 *
 * The CLI is the binary inside the server container. The hello-world tags are not commit-like, so the test tags the
 * image the host already has as a sha and deploys that with an operate token, which never pulls. It puts v1 back at
 * the end, as the other files expect.
 */
import type { CliResult } from '../setup/fixtures.ts'
import { execFileSync } from 'node:child_process'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import {
  adminHeaders,
  BASE_URL,
  createAccessToken,
  HELLO_IMAGE,
  HELLO_PROJECT,
  pollJobUntilDone,
  REGISTRY_HOST,
  rollhookCli,
} from '../setup/fixtures.ts'

const REPO = `${REGISTRY_HOST}/${HELLO_IMAGE}`
const IMAGE_V1 = `${REPO}:v1`
const SHA = 'b7710fe'
const IMAGE_SHA = `${REPO}:${SHA}`
const SERVICE = `${HELLO_PROJECT}/hello-world`

interface ServiceJson {
  service: string
  version: string
  state: string
  replicas: { health: string }[]
  last_job?: { status: string; image_tag: string }
}

let readToken: string
let operateToken: string

function json<T>(res: CliResult): T {
  expect(res.stderr).toBe('')
  return JSON.parse(res.stdout) as T
}

beforeAll(async () => {
  readToken = createAccessToken('read', 'e2e-cli-read')
  operateToken = createAccessToken('operate', 'e2e-cli-operate')
  // The host holds an image only after a deploy pulled it: deploy v1 as the owner of the secret does, then name it as a sha.
  const res = await fetch(`${BASE_URL}/deploy`, {
    method: 'POST',
    headers: adminHeaders(),
    body: JSON.stringify({ image_tag: IMAGE_V1 }),
  })
  expect(res.status).toBe(200)
  const { job_id } = (await res.json()) as { job_id: string }
  expect((await pollJobUntilDone(job_id)).status).toBe('success')
  execFileSync('docker', ['tag', IMAGE_V1, IMAGE_SHA])
}, 240_000)

afterAll(() => {
  rollhookCli(operateToken, ['deploy', IMAGE_V1, '--wait', '--format', 'json'])
  execFileSync('docker', ['rmi', IMAGE_SHA], { stdio: 'ignore' })
})

describe('rollhook deploy --wait with an operate token', () => {
  it('follows the log and ends with the job, exit 0', () => {
    const res = rollhookCli(operateToken, ['deploy', IMAGE_SHA, '--wait', '--format', 'json'])
    expect(res.code).toBe(0)
    expect(res.stderr).toContain('[rollout]')
    expect(res.stderr).toContain('not pulling')
    const job = JSON.parse(res.stdout) as { status: string; image_tag: string }
    expect(job.status).toBe('success')
    expect(job.image_tag).toBe(IMAGE_SHA)
  }, 120_000)

  it('without --wait prints the job id of a queued job', () => {
    const res = rollhookCli(operateToken, ['deploy', IMAGE_SHA, '--format', 'json'])
    expect(res.code).toBe(0)
    const body = JSON.parse(res.stdout) as { job_id: string; status: string }
    expect(body.job_id).toMatch(/^[0-9a-f-]{36}$/)
    expect(body.status).toBe('queued')
  }, 120_000)

  it('refuses an image that is not on the host with exit 5 and one line', () => {
    const res = rollhookCli(operateToken, ['deploy', `${REPO}:no-such-tag`, '--wait'])
    expect(res.code).toBe(5)
    expect(res.stdout).toBe('')
    expect(res.stderr.trim().split('\n')).toHaveLength(1)
    expect(res.stderr).toContain('not on the host')
  })

  it('is refused for a read token with exit 3', () => {
    const res = rollhookCli(readToken, ['deploy', IMAGE_SHA, '--wait'])
    expect(res.code).toBe(3)
    expect(res.stdout).toBe('')
  })
})

describe('rollhook status and verify with a read token', () => {
  it('status reports the sha running healthy, with the last job', async () => {
    // The queued deploy of the previous describe may still run: wait for the service to settle.
    await expect
      .poll(
        () =>
          json<ServiceJson[]>(rollhookCli(readToken, ['status', SERVICE, '--format', 'json']))[0]
            ?.last_job?.status,
        {
          timeout: 90_000,
        },
      )
      .toBe('success')
    const [service] = json<ServiceJson[]>(
      rollhookCli(readToken, ['status', SERVICE, '--format', 'json']),
    )
    expect(service?.version).toBe(SHA)
    expect(service?.state).toBe('running')
    expect(service?.replicas.every((r) => r.health === 'healthy')).toBe(true)
    expect(service?.last_job?.image_tag).toBe(IMAGE_SHA)
  }, 120_000)

  it('status in plain text is a table', () => {
    const res = rollhookCli(readToken, ['status', SERVICE, '--format', 'plain'])
    expect(res.code).toBe(0)
    expect(res.stdout).toMatch(/^SERVICE\s+STATE\s+VERSION\s+REPLICAS\s+LAST DEPLOY\n/)
    expect(res.stdout).toMatch(new RegExp(`hello-world\\s+running\\s+${SHA}`))
  })

  it('verify exits 0 for the running sha, in either direction of the prefix', () => {
    expect(rollhookCli(readToken, ['verify', SERVICE, '--sha', SHA]).code).toBe(0)
    const longer = rollhookCli(readToken, ['verify', SERVICE, '--sha', `${SHA}0123456789`])
    expect(longer.code).toBe(0)
    expect(JSON.parse(longer.stdout)).toMatchObject({ verified: true, version: SHA })
  })

  it('verify exits 1 for another sha and names what runs', () => {
    const res = rollhookCli(readToken, ['verify', SERVICE, '--sha', '1234567'])
    expect(res.code).toBe(1)
    expect(res.stderr).toContain(`runs ${SHA}, not 1234567`)
    expect(res.stderr.trim().split('\n')).toHaveLength(1)
  })

  it('an unknown service is exit 4, jobs and logs read the job', () => {
    expect(rollhookCli(readToken, ['status', 'no-such-service']).code).toBe(4)
    const jobs = json<{ id: string; status: string }[]>(
      rollhookCli(readToken, ['jobs', '--app', HELLO_IMAGE, '--limit', '3', '--format', 'json']),
    )
    expect(jobs.length).toBeGreaterThan(0)
    const logs = rollhookCli(readToken, ['logs', jobs[0]!.id.slice(0, 8), '--format', 'plain'])
    expect(logs.code).toBe(0)
    expect(logs.stdout).toContain('[rollout]')
  })
})
