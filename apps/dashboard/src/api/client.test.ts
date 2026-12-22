import { afterEach, beforeEach, expect, test } from 'bun:test'
import { tokenStore } from '../lib/token'
import { ApiError, customInstance } from './client'

const realFetch = globalThis.fetch

function respond(status: number, body: string, type: string) {
  globalThis.fetch = (() =>
    Promise.resolve(
      new Response(body, { status, headers: { 'content-type': type } }),
    )) as unknown as typeof fetch
}

beforeEach(() => tokenStore.set('rha_token'))
afterEach(() => {
  globalThis.fetch = realFetch
  tokenStore.reset()
})

test.each([401, 403])(
  'a %d drops the stored token, which returns to the token field',
  async (status) => {
    respond(status, '{}', 'application/json')
    await expect(customInstance('/services')).rejects.toBeInstanceOf(ApiError)
    expect(tokenStore.get()).toBe('')
  },
)

test('a token a request brings itself is refused without dropping the stored one', async () => {
  respond(401, '{"detail":"access token expired"}', 'application/problem+json')
  const own = { headers: { Authorization: 'Bearer rha_other' } }
  await expect(customInstance('/whoami', own)).rejects.toMatchObject({
    status: 401,
    message: 'access token expired',
  })
  expect(tokenStore.get()).toBe('rha_token')
})

test('another error keeps the token', async () => {
  respond(500, '{}', 'application/json')
  await expect(customInstance('/services')).rejects.toMatchObject({ status: 500 })
  expect(tokenStore.get()).toBe('rha_token')
})

test('answers json and plain text in the generated response shape', async () => {
  respond(200, '[{"id":"a"}]', 'application/json')
  expect(await customInstance('/jobs')).toMatchObject({ status: 200, data: [{ id: 'a' }] })
  respond(200, 'exit code 1', 'text/plain; charset=utf-8')
  expect(await customInstance('/jobs/a/container-logs')).toMatchObject({ data: 'exit code 1' })
})
