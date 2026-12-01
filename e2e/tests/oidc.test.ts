import { afterAll, describe, expect, it } from 'vitest'
import {
  adminHeaders,
  BASE_URL,
  pollJobUntilDone,
  REGISTRY_HOST,
  ROLLHOOK_SECRET,
} from '../setup/fixtures.ts'

const MOCK_OIDC_URL = 'http://localhost:18080'
const IMAGE_V2 = `${REGISTRY_HOST}/rollhook-e2e-hello:v2`
// Accepted async deploys use a tag that does not exist, so they fail fast instead of
// rolling out v2 while later suites assert on container counts.
const IMAGE_NONEXISTENT = `${REGISTRY_HOST}/rollhook-e2e-hello:nonexistent`

// Async deploys accepted by tests below; drained in afterAll so they cannot overlap other suites.
const acceptedJobIds: string[] = []

async function trackAccepted(res: Response): Promise<void> {
  if (res.status !== 200) return
  const { job_id } = (await res.json()) as { job_id: string }
  acceptedJobIds.push(job_id)
}

afterAll(async () => {
  await Promise.all(acceptedJobIds.map((id) => pollJobUntilDone(id, 120_000)))
}, 130_000)

/**
 * Request a signed JWT from the mock OIDC server.
 */
async function getOIDCToken(opts: {
  repository: string
  ref: string
  aud?: string
  exp_offset?: number
}): Promise<string> {
  const res = await fetch(`${MOCK_OIDC_URL}/token`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(opts),
  })
  if (!res.ok) throw new Error(`Mock OIDC server returned ${res.status}`)
  const { token } = (await res.json()) as { token: string }
  return token
}

function oidcHeaders(token: string): HeadersInit {
  return { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }
}

describe('oidc authentication', () => {
  it('valid OIDC token → 403 (OIDC not accepted on /deploy)', async () => {
    const token = await getOIDCToken({
      repository: 'rollhook-e2e/hello',
      ref: 'refs/heads/main',
      aud: BASE_URL,
    })
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: oidcHeaders(token),
      body: JSON.stringify({ image_tag: IMAGE_V2 }),
    })
    expect(res.status).toBe(403)
  })

  it('valid OIDC token but repo not in allowed_repos → 403', async () => {
    const token = await getOIDCToken({
      repository: 'attacker/evil-repo',
      ref: 'refs/heads/main',
      aud: BASE_URL,
    })
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: oidcHeaders(token),
      body: JSON.stringify({ image_tag: IMAGE_V2 }),
    })
    expect(res.status).toBe(403)
  })

  it('oidc token with PR ref → 403 (hard deny)', async () => {
    const token = await getOIDCToken({
      repository: 'rollhook-e2e/hello',
      ref: 'refs/pull/42/merge',
      aud: BASE_URL,
    })
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: oidcHeaders(token),
      body: JSON.stringify({ image_tag: IMAGE_V2 }),
    })
    expect(res.status).toBe(403)
  })

  it('oidc token with feature branch ref → 403 (default fail-secure)', async () => {
    const token = await getOIDCToken({
      repository: 'rollhook-e2e/hello',
      ref: 'refs/heads/feature/my-feature',
      aud: BASE_URL,
    })
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: oidcHeaders(token),
      body: JSON.stringify({ image_tag: IMAGE_V2 }),
    })
    expect(res.status).toBe(403)
  })

  it('oidc token with refs/heads/master → 403 (OIDC not accepted on /deploy)', async () => {
    const token = await getOIDCToken({
      repository: 'rollhook-e2e/hello',
      ref: 'refs/heads/master',
      aud: BASE_URL,
    })
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: oidcHeaders(token),
      body: JSON.stringify({ image_tag: IMAGE_V2 }),
    })
    expect(res.status).toBe(403)
  })

  it('expired OIDC token → 403', async () => {
    const token = await getOIDCToken({
      repository: 'rollhook-e2e/hello',
      ref: 'refs/heads/main',
      aud: BASE_URL,
      exp_offset: -1, // already expired
    })
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: oidcHeaders(token),
      body: JSON.stringify({ image_tag: IMAGE_V2 }),
    })
    expect(res.status).toBe(403)
  })

  it('static ROLLHOOK_SECRET still works on /deploy → deploy accepted', async () => {
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: adminHeaders(),
      body: JSON.stringify({ image_tag: IMAGE_NONEXISTENT }),
    })
    await trackAccepted(res)
    // 200 = deploy accepted (queued). 503 = queue full (also acceptable under load).
    expect([200, 503]).toContain(res.status)
  })

  it('oidc → /auth/token → scoped deploy token for /deploy, never the master secret', async () => {
    const oidcToken = await getOIDCToken({
      repository: 'rollhook-e2e/hello',
      ref: 'refs/heads/main',
      aud: BASE_URL,
    })
    // Step 1: Exchange OIDC token for registry token + scoped deploy token
    const authRes = await fetch(`${BASE_URL}/auth/token`, {
      method: 'POST',
      headers: oidcHeaders(oidcToken),
      body: JSON.stringify({ image_name: 'rollhook-e2e-hello' }),
    })
    expect(authRes.status).toBe(200)
    const { token, secret } = (await authRes.json()) as { token: string; secret: string }
    expect(token).toBeTruthy()
    expect(secret).toBeTruthy()
    expect(secret).not.toBe(ROLLHOOK_SECRET)
    const scoped = { Authorization: `Bearer ${secret}`, 'Content-Type': 'application/json' }

    // Step 2: The deploy token deploys the service it was issued for
    const deployRes = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: scoped,
      body: JSON.stringify({ image_tag: IMAGE_NONEXISTENT }),
    })
    await trackAccepted(deployRes)
    // 200 = deploy accepted (queued). 503 = queue full (also acceptable under load).
    expect([200, 503]).toContain(deployRes.status)

    // ...but not another app, and not the admin surface
    const otherRes = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: scoped,
      body: JSON.stringify({ image_tag: `${REGISTRY_HOST}/some-other-app:v1` }),
    })
    expect(otherRes.status).toBe(403)
    const listRes = await fetch(`${BASE_URL}/jobs`, { headers: scoped })
    expect(listRes.status).toBe(403)

    // ...nor an image from another registry that only shares the base name.
    // The token binds the full repository (registry host + path).
    for (const image_tag of [
      'attacker.io/evil/rollhook-e2e-hello:v1',
      'attacker.io/rollhook-e2e-hello:v1',
      'rollhook-e2e-hello:v1',
    ]) {
      const foreignRes = await fetch(`${BASE_URL}/deploy?async=true`, {
        method: 'POST',
        headers: scoped,
        body: JSON.stringify({ image_tag }),
      })
      expect(foreignRes.status, image_tag).toBe(403)
    }
  })

  it('oidc → /auth/token with a foreign-registry image_name of the same base name → 403', async () => {
    const oidcToken = await getOIDCToken({
      repository: 'rollhook-e2e/hello',
      ref: 'refs/heads/main',
      aud: BASE_URL,
    })
    const authRes = await fetch(`${BASE_URL}/auth/token`, {
      method: 'POST',
      headers: oidcHeaders(oidcToken),
      body: JSON.stringify({ image_name: 'attacker.io/evil/rollhook-e2e-hello' }),
    })
    expect(authRes.status).toBe(403)
  })

  it('invalid bearer token on /deploy → 403', async () => {
    const res = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: { Authorization: 'Bearer invalid-secret', 'Content-Type': 'application/json' },
      body: JSON.stringify({ image_tag: IMAGE_V2 }),
    })
    expect(res.status).toBe(403)
  })

  it('oidc token cannot access admin /jobs endpoint → 403', async () => {
    const token = await getOIDCToken({
      repository: 'rollhook-e2e/hello',
      ref: 'refs/heads/main',
    })
    const res = await fetch(`${BASE_URL}/jobs`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    // OIDC JWTs are rejected at operationID check before reaching static-secret comparison.
    expect(res.status).toBe(403)
  })
})
