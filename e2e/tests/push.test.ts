import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'bun:test'
import {
  pushHeaders,
  BASE_URL,
  pollJobUntilDone,
  pushImage,
  pushImageWithWrongToken,
  pushMultiPlatformImage,
  REGISTRY_HOST,
  PUSH_TOKEN,
  ROLLHOOK_SECRET,
  secretHeaders,
  HELLO_IMAGE,
  STACK_ID,
  stackDir,
} from '../setup/fixtures.ts'

const MANIFEST_ACCEPT =
  'application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.manifest.v1+json'

function registryHeaders(): HeadersInit {
  return { Authorization: `Bearer ${PUSH_TOKEN}` }
}

function onHost(ref: string): boolean {
  try {
    execFileSync('docker', ['image', 'inspect', ref], { stdio: 'ignore' })
    return true
  } catch {
    return false
  }
}

async function deploy(tag: string): Promise<string> {
  const res = await fetch(`${BASE_URL}/deploy`, {
    method: 'POST',
    headers: pushHeaders(),
    body: JSON.stringify({ image_tag: tag }),
  })
  expect(res.status).toBe(200)
  const { job_id } = (await res.json()) as { job_id: string }
  return (await pollJobUntilDone(job_id, 90_000)).status
}

describe('push receiver — auth', () => {
  it('/v2/ without auth returns 401 with WWW-Authenticate header', async () => {
    const res = await fetch(`${BASE_URL}/v2/`)
    expect(res.status).toBe(401)
    const wwwAuth = res.headers.get('WWW-Authenticate')
    expect(wwwAuth).toBeTruthy()
    expect(wwwAuth).toContain('Basic')
  })

  it('/v2/ with a push token as Bearer returns 200', async () => {
    const res = await fetch(`${BASE_URL}/v2/`, { headers: registryHeaders() })
    expect(res.status).toBe(200)
  })

  it('ROLLHOOK_SECRET is no login, as Bearer or as Docker password', async () => {
    const basic = Buffer.from(`rollhook:${ROLLHOOK_SECRET}`).toString('base64')
    for (const headers of [secretHeaders(), { Authorization: `Basic ${basic}` }]) {
      const res = await fetch(`${BASE_URL}/v2/`, { headers })
      expect(res.status).toBe(401)
    }
  })

  it('/v2/ with wrong secret returns 401', async () => {
    const res = await fetch(`${BASE_URL}/v2/`, {
      headers: { Authorization: 'Bearer definitely-wrong-secret' },
    })
    expect(res.status).toBe(401)
  })

  it('/v2/_catalog without auth returns 401', async () => {
    const res = await fetch(`${BASE_URL}/v2/_catalog`)
    expect(res.status).toBe(401)
  })
})

describe('push receiver — nothing is served back', () => {
  it('GET of a manifest answers 404, even for a tag that was pushed', async () => {
    const res = await fetch(`${BASE_URL}/v2/${HELLO_IMAGE}/manifests/v1`, {
      headers: { ...registryHeaders(), Accept: MANIFEST_ACCEPT },
    })
    expect(res.status).toBe(404)
  })

  it('the catalog and the tag list answer 404', async () => {
    for (const path of ['_catalog', `${HELLO_IMAGE}/tags/list`]) {
      const res = await fetch(`${BASE_URL}/v2/${path}`, { headers: registryHeaders() })
      expect(res.status).toBe(404)
    }
  })
})

describe('push receiver — a push with a wrong token', () => {
  it('fails, and the image is not on the host', async () => {
    const tag = `${REGISTRY_HOST}/${HELLO_IMAGE}:v-wrong-token`
    await expect(pushImageWithWrongToken(`${HELLO_IMAGE}:v1`, tag)).rejects.toThrow()
    expect(onHost(tag)).toBe(false)
  }, 60_000)
})

describe('push receiver — push and deploy round-trip', () => {
  it('push new tag then deploy succeeds', async () => {
    const TAG = `${REGISTRY_HOST}/${HELLO_IMAGE}:v3`
    await pushImage(`${HELLO_IMAGE}:v1`, TAG)
    expect(await deploy(TAG)).toBe('success')
  }, 120_000)

  it('the push puts the image into the host daemon, before any deploy', async () => {
    const TAG = `${REGISTRY_HOST}/${HELLO_IMAGE}:v4`
    expect(onHost(TAG)).toBe(false)
    await pushImage(`${HELLO_IMAGE}:v1`, TAG)
    expect(onHost(TAG)).toBe(true)
    expect(await deploy(TAG)).toBe('success')
  }, 120_000)

  it('a compose file with pull_policy: always deploys', async () => {
    // The stack's hello-world compose says pull_policy: always (e2e/hello-world/compose.yml); the rollout passes
    // --pull never, because this host serves no images to pull.
    expect(readFileSync(join(stackDir(), 'compose.yml'), 'utf8')).toContain('pull_policy: always')
    expect(await deploy(`${REGISTRY_HOST}/${HELLO_IMAGE}:v2`)).toBe('success')
  }, 120_000)
})

describe('push receiver — multi-platform push', () => {
  it('loads the image of the host platform from an index of two platforms', async () => {
    const tag = `${REGISTRY_HOST}/rollhook-e2e-multi-${STACK_ID}:v1`
    await pushMultiPlatformImage(tag)
    expect(onHost(tag)).toBe(true)
    const arch = execFileSync(
      'docker',
      ['image', 'inspect', '--format', '{{.Architecture}}', tag],
      {
        encoding: 'utf8',
      },
    ).trim()
    expect(['amd64', 'arm64']).toContain(arch)
    execFileSync('docker', ['rmi', tag], { stdio: 'ignore' })
  }, 180_000)
})
