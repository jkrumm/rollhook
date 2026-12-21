/**
 * E2E: the rollhook command line against the stack: one deploy --wait and one verify, with the tokens an agent holds.
 * Exit codes, formats, refusals and the other verbs are tests of internal/cli/cli_test.go.
 *
 * The CLI is the binary inside the server container. The hello-world tags are not commit-like, so the test tags the
 * image the host already has as a sha and deploys that with an operate token, which never pulls. It puts v1 back at
 * the end, as the other files expect.
 */
import { execFileSync } from 'node:child_process'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import {
  pushHeaders,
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

let readToken: string
let operateToken: string

beforeAll(async () => {
  readToken = createAccessToken('read', 'e2e-cli-read')
  operateToken = createAccessToken('operate', 'e2e-cli-operate')
  // Deploy v1 so that it is what runs, then name the image the host holds as a sha.
  const res = await fetch(`${BASE_URL}/deploy`, {
    method: 'POST',
    headers: pushHeaders(),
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

describe('rollhook deploy --wait and verify', () => {
  it('deploys the sha with an operate token, follows the log, and verify confirms what runs', () => {
    const deployed = rollhookCli(operateToken, ['deploy', IMAGE_SHA, '--wait', '--format', 'json'])
    expect(deployed.code).toBe(0)
    expect(deployed.stderr).toContain('[rollout]')
    expect(deployed.stderr).toContain('not pulling')
    const job = JSON.parse(deployed.stdout) as { status: string; image_tag: string }
    expect(job.status).toBe('success')
    expect(job.image_tag).toBe(IMAGE_SHA)

    const verified = rollhookCli(readToken, ['verify', SERVICE, '--sha', SHA])
    expect(verified.code).toBe(0)
    expect(JSON.parse(verified.stdout)).toMatchObject({ verified: true, version: SHA })

    const status = rollhookCli(readToken, ['status'])
    expect(status.code).toBe(0)
    const listed = JSON.parse(status.stdout) as { name: string; last_job?: { status: string } }[]
    expect(listed.find((s) => s.name === SERVICE || s.name === 'hello-world')).toMatchObject({
      version: SHA,
      replicas_healthy: 1,
      last_job: { status: 'success' },
    })

    const jobId = (JSON.parse(deployed.stdout) as { id: string }).id
    const logs = rollhookCli(readToken, ['logs', jobId])
    expect(logs.code).toBe(0)
    const logLines = logs.stdout
      .trim()
      .split('\n')
      .map((l) => JSON.parse(l) as { ts?: string; step?: string; msg: string })
    expect(logLines.find((l) => l.step === 'rollout')?.ts).toMatch(/^\d{4}-/)

    const unknown = rollhookCli(readToken, ['status', 'nope'])
    expect(unknown.code).toBe(4)
    expect(JSON.parse(unknown.stderr)).toMatchObject({ code: 4, next: 'rollhook status' })
  }, 120_000)
})
