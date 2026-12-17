import { describe, expect, test } from 'bun:test'
import { takeFragmentToken } from './token'

function fakeHistory() {
  const calls: unknown[][] = []
  return { calls, replaceState: (...args: unknown[]) => void calls.push(args) }
}

describe('takeFragmentToken', () => {
  test('takes the token and removes the fragment from the address', () => {
    const history = fakeHistory()
    const token = takeFragmentToken(
      { hash: '#token=rha_abc', pathname: '/', search: '?job=7' },
      history,
    )
    expect(token).toBe('rha_abc')
    expect(history.calls).toEqual([[null, '', '/?job=7']])
  })

  test('leaves the address alone without a token', () => {
    const history = fakeHistory()
    expect(takeFragmentToken({ hash: '#other', pathname: '/', search: '' }, history)).toBe('')
    expect(takeFragmentToken({ hash: '', pathname: '/', search: '' }, history)).toBe('')
    expect(history.calls).toEqual([])
  })
})
