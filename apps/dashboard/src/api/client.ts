import { notify } from 'basalt-ui'
import { tokenStore } from '../lib/token'

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly body?: unknown,
  ) {
    super(detailOf(body) ?? `HTTP ${status}`)
  }
}

// The server words a refusal in the `detail` of its problem document.
function detailOf(body: unknown): string | undefined {
  if (typeof body !== 'object' || body === null || !('detail' in body)) return undefined
  return typeof body.detail === 'string' && body.detail !== '' ? body.detail : undefined
}

// The fetch mutator orval's generated client calls. It answers with { data, status, headers }, the shape of
// the generated response types. A refused stored token (401, or 403 for a token the server rejects) is dropped,
// which returns the screen to the token field; a request that brings its own token leaves the stored one alone.
export async function customInstance<T>(url: string, options?: RequestInit): Promise<T> {
  const headers = new Headers(options?.headers)
  const ownToken = headers.has('Authorization')
  if (!ownToken) headers.set('Authorization', `Bearer ${tokenStore.get()}`)
  const res = await fetch(url, { ...options, headers })
  if (!ownToken && (res.status === 401 || res.status === 403)) {
    tokenStore.reset()
    notify('error', { message: 'The server refused that token', key: 'token' })
  }

  const isJson = res.headers.get('content-type')?.includes('json')
  if (!res.ok) throw new ApiError(res.status, isJson ? await res.json() : undefined)
  const data = isJson ? await res.json() : await res.text()
  return { data, status: res.status, headers: res.headers } as unknown as T
}

// The data of a 200 response; customInstance already threw for every other status.
export function ok<R extends { status: number; data: unknown }>(
  r: R,
): Extract<R, { status: 200 }>['data'] {
  if (r.status !== 200) throw new ApiError(r.status)
  return r.data as Extract<R, { status: 200 }>['data']
}
