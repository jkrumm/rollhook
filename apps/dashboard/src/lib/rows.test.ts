import { expect, test } from 'bun:test'
import { createFormat } from 'basalt-ui'
import { job } from './fixtures'
import { durationDelta, durationText, jobRow, laneOf, secondsOf } from './rows'

const f = createFormat({ locale: 'en-GB' })
const NOW = Date.parse('2026-12-21T12:00:00Z')

test('a duration reads in seconds below a minute and in words from there', () => {
  expect(durationText(12_400, f)).toBe('12 s')
  expect(durationText(72_000, f)).toBe('1 min 12 secs')
})

test('a difference within a fifth of the usual time carries no color', () => {
  expect(durationDelta(12_000, 15_000, f)).toEqual({
    value: '\u22123 s',
    polarity: 'neutral',
    label: 'vs median 15 s',
  })
  expect(durationDelta(30_000, 15_000, f)).toMatchObject({ value: '+15 s', polarity: 'up-bad' })
  expect(durationDelta(15_000, 15_000, f)?.value).toBe('0 s')
  expect(durationDelta(15_000, undefined, f)).toBeUndefined()
})

test('a deploy that runs has no duration in its row yet', () => {
  const opened: string[] = []
  const row = jobRow(job({ id: 'a', status: 'running' }), f, NOW, (id) => opened.push(id))
  expect(row).toMatchObject({ key: 'a', label: 'web', meta: 'v1', valueDetail: '1 hr ago' })
  expect(row.value).toBeUndefined()
  row.onClick?.({} as never)
  expect(opened).toEqual(['a'])
  expect(jobRow(job({}), f, NOW, () => undefined).value).toBe('20 s')
})

test('a lane has a place for every deploy and a value only for its own', () => {
  const jobs = [job({ id: 'a' }), job({ id: 'b', status: 'failed' }), job({ id: 'c' })]
  expect(laneOf(jobs, new Set(['b']), new Set(), NOW)).toEqual([
    { tone: 'neutral' },
    { value: 20, tone: 'bad', label: 'v1', text: 'Failed' },
    { tone: 'neutral' },
  ])
})

test('a running deploy measures up to now', () => {
  expect(secondsOf(job({ status: 'running' }), NOW)).toBe(3600)
  expect(secondsOf(job({}), NOW)).toBe(20)
})
