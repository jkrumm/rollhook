/**
 * E2E: a stack started from two compose files, with a project name unlike its directory and an --env-file.
 *
 * Two deploys in a row must both keep all three. The second is the one that matters: the containers it starts from
 * were created by RollHook, whose own image override Compose has recorded beside the app's files, and is gone.
 */
import { execFileSync } from 'node:child_process'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { afterAll, beforeAll, expect, it } from 'bun:test'
import {
  BASE_URL,
  HELLO_IMAGE,
  pollJobUntilDone,
  pushHeaders,
  pushImage,
  REGISTRY_HOST,
  STACK_ID,
  stackDir,
} from '../setup/fixtures.ts'

const project = `pair-project-${STACK_ID}`
const dir = join(dirname(stackDir()), `pair-${STACK_ID}`)
const image = `${REGISTRY_HOST}/rollhook-e2e-pair-${STACK_ID}`

const BASE = `services:
  app:
    image: ${image}:v1
    environment:
      PORT: '3000'
    labels:
      rollhook.e2e.stack: ${STACK_ID}
      rollhook.e2e.marker: \${MARKER:?the env file sets it}
`
// The healthcheck a deploy requires is only here, so a deploy that drops this file is refused.
const EXTRA = `services:
  app:
    healthcheck:
      test: [CMD, bun, -e, "fetch('http://localhost:3000/health').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"]
      interval: 2s
      timeout: 2s
      start_period: 5s
      start_interval: 1s
      retries: 3
    labels:
      rollhook.e2e.extra: 'yes'
`

function docker(args: string[]): string {
  return execFileSync('docker', args, {
    encoding: 'utf-8',
    stdio: ['ignore', 'pipe', 'pipe'],
  }).trim()
}

function running(): string[] {
  return docker([
    'ps',
    '--filter',
    `label=com.docker.compose.project=${project}`,
    '--format',
    '{{.Image}} {{.Label "rollhook.e2e.marker"}} {{.Label "rollhook.e2e.extra"}}',
  ])
    .split('\n')
    .filter(Boolean)
}

const files = ['compose.yml', 'extra.yml'].map((name) => join(dir, name))
const compose = [
  'compose',
  '-p',
  project,
  '--env-file',
  join(dir, 'prod.env'),
  ...files.flatMap((path) => ['-f', path]),
]

beforeAll(async () => {
  mkdirSync(dir, { recursive: true })
  writeFileSync(files[0]!, BASE)
  writeFileSync(files[1]!, EXTRA)
  writeFileSync(join(dir, 'prod.env'), 'MARKER=from-the-env-file\n')
  await pushImage(`${HELLO_IMAGE}:v1`, `${image}:v1`)
  await pushImage(`${HELLO_IMAGE}:v2`, `${image}:v2`)
  docker([...compose, 'up', '-d', '--pull', 'never'])
})

afterAll(() => {
  try {
    docker([...compose, 'down', '--volumes', '--rmi', 'all'])
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})

it('keeps the project, both files and the env file through two deploys in a row', async () => {
  for (const tag of ['v2', 'v1']) {
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: pushHeaders(),
      body: JSON.stringify({ image_tag: `${image}:${tag}`, project, service: 'app' }),
    })
    expect(res.status).toBe(200)
    const { job_id } = (await res.json()) as { job_id: string }
    const job = await pollJobUntilDone(job_id)
    expect(job.error ?? '').toBe('')
    expect(job.status).toBe('success')
    expect(job.project).toBe(project)
    expect(running()).toEqual([`${image}:${tag} from-the-env-file yes`])
  }
})
