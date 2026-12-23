/**
 * E2E: the first deploy of an app that has no container yet.
 *
 * RollHook finds such an app by its compose file under ROLLHOOK_APPS_DIR (the stack's directory, see compose.e2e.yml).
 * The test writes one, then runs the journey of a first CI deploy through the OIDC mock: token, push, deploy. It ends
 * with a healthy app. A second app whose image never turns healthy ends with nothing running. A third app names its image
 * plainly, with no IMAGE_TAG: its first deploy comes from the file, its second rolls a running container, and the .env
 * beside the file is still the one Compose reads.
 */
import { execFileSync } from 'node:child_process'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { afterAll, beforeAll, describe, expect, it } from 'bun:test'
import {
  pushHeaders,
  BASE_URL,
  getContainerCount,
  HELLO_IMAGE,
  MOCK_OIDC_URL,
  pollJobUntilDone,
  pushImage,
  REGISTRY_HOST,
  STACK_ID,
  stackDir,
} from '../setup/fixtures.ts'

const REPOSITORY = 'rollhook-e2e/first'
const apps = [
  { dir: `first-${STACK_ID}`, image: `rollhook-e2e-first-${STACK_ID}`, source: 'v1' },
  {
    dir: `firstbad-${STACK_ID}`,
    image: `rollhook-e2e-firstbad-${STACK_ID}`,
    source: 'v-unhealthy',
  },
] as const
const [good, bad] = apps
// An image line with no IMAGE_TAG; the .env beside the file supplies MARKER.
const plain = {
  dir: `plain-${STACK_ID}`,
  image: `rollhook-e2e-plain-${STACK_ID}`,
  marker: 'from-the-app-dotenv',
}

// What compose.e2e.yml sets ROLLHOOK_APPS_DIR to: the directory the hello-world app's own directory sits in.
const APPS_DIR = dirname(stackDir())

function composeFile(image: string, plainImage = false): string {
  return [
    'services:',
    '  app:',
    plainImage
      ? `    image: ${REGISTRY_HOST}/${image}:v1`
      : `    image: ${'${'}IMAGE_TAG:-${REGISTRY_HOST}/${image}:v1}`,
    '    environment:',
    "      PORT: '3000'",
    '    healthcheck:',
    '      test:',
    '        [',
    '          CMD,',
    '          bun,',
    '          -e,',
    '          "fetch(\'http://localhost:3000/health\').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))",',
    '        ]',
    '      interval: 2s',
    '      timeout: 2s',
    '      start_period: 5s',
    '      start_interval: 1s',
    '      retries: 3',
    '    labels:',
    `      - rollhook.e2e.stack=${STACK_ID}`,
    `      - rollhook.allowed_repos=${REPOSITORY}`,
    ...(plainImage ? ['      - rollhook.e2e.marker=${MARKER}'] : []),
    '',
  ].join('\n')
}

function docker(args: string[]): string {
  return execFileSync('docker', args, {
    encoding: 'utf-8',
    stdio: ['ignore', 'pipe', 'ignore'],
  }).trim()
}

function containersOf(dir: string): string[] {
  return docker(['ps', '-a', '-q', '--filter', `label=com.docker.compose.project=${dir}`])
    .split('\n')
    .filter(Boolean)
}

async function oidcToken(repository: string): Promise<string> {
  const res = await fetch(`${MOCK_OIDC_URL}/token`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ repository, ref: 'refs/heads/main', aud: BASE_URL }),
  })
  expect(res.status).toBe(200)
  return ((await res.json()) as { token: string }).token
}

async function exchange(image: string, repository = REPOSITORY): Promise<Response> {
  return fetch(`${BASE_URL}/auth/token`, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${await oidcToken(repository)}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ image_name: image }),
  })
}

interface ServiceEntry {
  project: string
  service: string
  state: string
  replicas: unknown[]
  last_job?: { status: string }
}

async function serviceOf(dir: string): Promise<ServiceEntry | undefined> {
  // A filtered read is fresh; the unfiltered listing may be up to 2 s old, and this file's own compose files were just written.
  const res = await fetch(`${BASE_URL}/services?project=${encodeURIComponent(dir)}`, {
    headers: pushHeaders(),
  })
  expect(res.status).toBe(200)
  return ((await res.json()) as ServiceEntry[]).find((s) => s.project === dir)
}

beforeAll(() => {
  for (const app of apps) {
    mkdirSync(join(APPS_DIR, app.dir), { recursive: true })
    writeFileSync(join(APPS_DIR, app.dir, 'compose.yml'), composeFile(app.image))
  }
  mkdirSync(join(APPS_DIR, plain.dir), { recursive: true })
  writeFileSync(join(APPS_DIR, plain.dir, 'compose.yml'), composeFile(plain.image, true))
  writeFileSync(join(APPS_DIR, plain.dir, '.env'), `MARKER=${plain.marker}\n`)
})

afterAll(() => {
  for (const app of [...apps, { dir: plain.dir, image: plain.image }]) {
    const ids = containersOf(app.dir)
    if (ids.length > 0) docker(['rm', '-f', '-v', ...ids])
    try {
      docker(['network', 'rm', `${app.dir}_default`])
    } catch {}
    try {
      docker([
        'rmi',
        '-f',
        ...docker(['images', '--format', '{{.Repository}}:{{.Tag}}'])
          .split('\n')
          .filter((ref) => ref.includes(`/${app.image}:`)),
      ])
    } catch {}
    rmSync(join(APPS_DIR, app.dir), { recursive: true, force: true })
  }
})

describe('first deploy from the compose file', () => {
  it('lists the service as not_deployed while no container exists', async () => {
    expect(containersOf(good.dir)).toHaveLength(0)
    const service = await serviceOf(good.dir)
    expect(service).toMatchObject({ service: 'app', state: 'not_deployed', replicas: [] })
  })

  it('refuses a repository the file does not allow', async () => {
    const res = await exchange(good.image, 'attacker/first')
    expect(res.status).toBe(403)
  })

  it('token, push and deploy through OIDC end with a healthy app', async () => {
    const authRes = await exchange(good.image)
    expect(authRes.status).toBe(200)
    const { secret } = (await authRes.json()) as { secret: string }
    const scoped = { Authorization: `Bearer ${secret}`, 'Content-Type': 'application/json' }

    // The pusher holds the hello-world tags setup pushed; the first app is the same image under another repository.
    const imageTag = `${REGISTRY_HOST}/${good.image}:v1`
    await pushImage(`${HELLO_IMAGE}:${good.source}`, imageTag)

    const deployRes = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: scoped,
      body: JSON.stringify({ image_tag: imageTag }),
    })
    expect(deployRes.status).toBe(200)
    const { job_id } = (await deployRes.json()) as { job_id: string }
    const job = await pollJobUntilDone(job_id, 120_000, scoped)
    expect(job.error ?? '').toBe('')
    expect(job.status).toBe('success')

    expect(getContainerCount(`${good.dir}-app`)).toBe(1)
    const service = await serviceOf(good.dir)
    expect(service?.state).toBe('running')
    expect(service?.replicas).toHaveLength(1)
  })

  it('finds the service by its running container from then on', async () => {
    // A running container wins over the file: its labels apply, and the service is no longer listed from the file.
    const res = await exchange(good.image)
    expect(res.status).toBe(200)
  })

  it('removes the container of a first rollout that does not turn healthy', async () => {
    const authRes = await exchange(bad.image)
    expect(authRes.status).toBe(200)
    const { secret } = (await authRes.json()) as { secret: string }
    const scoped = { Authorization: `Bearer ${secret}`, 'Content-Type': 'application/json' }

    const imageTag = `${REGISTRY_HOST}/${bad.image}:v1`
    await pushImage(`${HELLO_IMAGE}:${bad.source}`, imageTag)

    const deployRes = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: scoped,
      body: JSON.stringify({ image_tag: imageTag }),
    })
    expect(deployRes.status).toBe(200)
    const { job_id } = (await deployRes.json()) as { job_id: string }
    const job = await pollJobUntilDone(job_id, 120_000, scoped)
    expect(job.status).toBe('failed')

    expect(containersOf(bad.dir)).toHaveLength(0)
    const service = await serviceOf(bad.dir)
    expect(service).toMatchObject({ state: 'not_deployed', last_job: { status: 'failed' } })
  })

  it("deploys a plain image line, then rolls it to a new tag, with the app's own .env", async () => {
    const authRes = await exchange(plain.image)
    expect(authRes.status).toBe(200)
    const { secret } = (await authRes.json()) as { secret: string }
    const scoped = { Authorization: `Bearer ${secret}`, 'Content-Type': 'application/json' }

    const imagesOf = (): string[] =>
      docker([
        'ps',
        '--filter',
        `label=com.docker.compose.project=${plain.dir}`,
        '--format',
        '{{.Image}}',
      ])
        .split('\n')
        .filter(Boolean)

    for (const tag of ['v1', 'v2']) {
      const imageTag = `${REGISTRY_HOST}/${plain.image}:${tag}`
      await pushImage(`${HELLO_IMAGE}:${tag}`, imageTag)
      const deployRes = await fetch(`${BASE_URL}/deploy?async=true`, {
        method: 'POST',
        headers: scoped,
        body: JSON.stringify({ image_tag: imageTag }),
      })
      expect(deployRes.status).toBe(200)
      const { job_id } = (await deployRes.json()) as { job_id: string }
      const job = await pollJobUntilDone(job_id, 120_000, scoped)
      expect(job.error ?? '').toBe('')
      expect(job.status).toBe('success')
      expect(imagesOf()).toEqual([imageTag])
    }

    const label = docker([
      'ps',
      '--filter',
      `label=com.docker.compose.project=${plain.dir}`,
      '--format',
      '{{.Label "rollhook.e2e.marker"}}',
    ])
    expect(label).toBe(plain.marker)
  })
})
