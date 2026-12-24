import { expect, test } from 'bun:test'
import { phaseTag, type QueryStateLike } from 'basalt-ui/cards'
import { isDown } from './is-down'

// The states TanStack reports for one observer while the server is down: the same refetch for its whole life.
const refetch = () => Promise.resolve()
const down = new Error('down')

const first: QueryStateLike & { data?: unknown; fetchStatus: string; errorUpdatedAt: number } = {
  data: undefined,
  error: null,
  isError: false,
  isPending: true,
  fetchStatus: 'fetching',
  errorUpdatedAt: 0,
  refetch,
}
const failed = {
  ...first,
  error: down,
  isError: true,
  isPending: false,
  fetchStatus: 'idle',
  errorUpdatedAt: 100,
}
const retrying = {
  ...failed,
  error: null,
  isError: false,
  isPending: true,
  fetchStatus: 'fetching',
}

test('the page is down from the failed load through a second refetch, not loading', () => {
  expect(isDown(failed)).toBe(true)
  expect(isDown(retrying)).toBe(true)
  expect(isDown(retrying)).toBe(true)
  expect(phaseTag(retrying)).toBe('error')
})

test('a first load is not down, and a load that succeeds is not down', () => {
  expect(isDown(first)).toBe(false)
  const loaded = {
    ...failed,
    data: [],
    error: null,
    isError: false,
    isPending: false,
    fetchStatus: 'idle',
  }
  expect(isDown(loaded)).toBe(false)
})
