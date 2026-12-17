import { describe, expect, it } from 'vitest'
import {
  adminHeaders,
  BASE_URL,
  REGISTRY_HOST,
  ROLLHOOK_SECRET,
  webhookHeaders,
  HELLO_IMAGE,
} from '../setup/fixtures.ts'

// Use a non-existent tag so the deploy job fails at the pull step — no rollout runs,
// no new container is created, and the queue clears in seconds instead of ~16s per rollout.
const NONEXISTENT_IMAGE = `${REGISTRY_HOST}/${HELLO_IMAGE}:nonexistent`

describe('authentication', () => {
  it('no Authorization header → 401', async () => {
    const res = await fetch(`${BASE_URL}/jobs`)
    expect(res.status).toBe(401)
  })

  it('secret on GET /jobs → 200', async () => {
    const res = await fetch(`${BASE_URL}/jobs`, {
      headers: { Authorization: `Bearer ${ROLLHOOK_SECRET}` },
    })
    expect(res.status).toBe(200)
  })

  it('admin token on GET /jobs → 200', async () => {
    const res = await fetch(`${BASE_URL}/jobs`, { headers: adminHeaders() })
    expect(res.status).toBe(200)
  })

  it('webhook token on POST /deploy → not 401/403', async () => {
    const res = await fetch(`${BASE_URL}/deploy`, {
      method: 'POST',
      headers: webhookHeaders(),
      body: JSON.stringify({ image_tag: NONEXISTENT_IMAGE }),
    })
    expect(res.status).not.toBe(401)
    expect(res.status).not.toBe(403)
  })

  it('admin token on POST /deploy → not 401/403', async () => {
    const res = await fetch(`${BASE_URL}/deploy`, {
      method: 'POST',
      headers: adminHeaders(),
      body: JSON.stringify({ image_tag: NONEXISTENT_IMAGE }),
    })
    expect(res.status).not.toBe(401)
    expect(res.status).not.toBe(403)
  })

  it('wrong token → 403', async () => {
    const res = await fetch(`${BASE_URL}/jobs`, {
      headers: { Authorization: 'Bearer wrong-token' },
    })
    expect(res.status).toBe(403)
  })

  it('invalid Authorization format → 401', async () => {
    const res = await fetch(`${BASE_URL}/jobs`, {
      headers: { Authorization: `Basic ${ROLLHOOK_SECRET}` },
    })
    expect(res.status).toBe(401)
  })

  it('/health is accessible without authentication', async () => {
    const res = await fetch(`${BASE_URL}/health`)
    expect(res.status).toBe(200)
  })

  it('webhook token on GET /jobs/:id → not 401/403', async () => {
    // Trigger a fast-failing deploy to get a job ID
    const deployRes = await fetch(`${BASE_URL}/deploy?async=true`, {
      method: 'POST',
      headers: webhookHeaders(),
      body: JSON.stringify({ image_tag: NONEXISTENT_IMAGE }),
    })
    expect(deployRes.status).toBe(200)
    const body = (await deployRes.json()) as { job_id: string }
    expect(typeof body.job_id).toBe('string')
    expect(body.job_id.length).toBeGreaterThan(0)
    const { job_id } = body

    const res = await fetch(`${BASE_URL}/jobs/${job_id}`, {
      headers: { Authorization: `Bearer ${ROLLHOOK_SECRET}` },
    })
    expect(res.status).not.toBe(401)
    expect(res.status).not.toBe(403)
  })
})
