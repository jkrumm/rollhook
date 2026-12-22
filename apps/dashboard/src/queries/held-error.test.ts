import { expect, test } from 'bun:test'
import { holdError } from './held-error'

const pending = {
  data: undefined,
  error: null as Error | null,
  isError: false,
  isPending: true,
}
const down = new Error('down')

test('the last error stands while a query that never loaded tries again', () => {
  expect(holdError(pending, down)).toEqual({
    ...pending,
    error: down,
    isError: true,
    isPending: false,
  })
})

test('a first load and a query with data are left as they are', () => {
  expect(holdError(pending, null)).toBe(pending)
  const loaded = { data: [], error: null, isError: false, isPending: false }
  expect(holdError(loaded, down)).toBe(loaded)
})
