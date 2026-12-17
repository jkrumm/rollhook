import { notify } from 'basalt-ui'
import { tokenStore } from '../lib/token'

export class ApiError extends Error {
  constructor(readonly status: number) {
    super(`HTTP ${status}`)
  }
}

// The fetch mutator orval's generated client calls. It answers with { data, status, headers }, the shape of
// the generated response types. A refused token (401, or 403 for a token the server rejects) is dropped,
// which returns the screen to the token field.
export async function customInstance<T>(url: string, options?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    ...options,
    headers: { ...options?.headers, Authorization: `Bearer ${tokenStore.get()}` },
  })
  if (res.status === 401 || res.status === 403) {
    tokenStore.reset()
    notify('error', { message: 'The server refused that token', key: 'token' })
  }
  if (!res.ok) throw new ApiError(res.status)

  const isJson = res.headers.get('content-type')?.includes('json')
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
