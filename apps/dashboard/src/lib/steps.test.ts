import { expect, test } from 'bun:test'
import { parseLine, stepsOf } from './steps'

const at = (s: number) => new Date(Date.parse('2026-12-21T11:00:00Z') + s * 1000)
const line = (s: number, text: string) => `[${at(s).toISOString().replace('.000', '')}] ${text}`
const brief = (steps: ReturnType<typeof stepsOf>) =>
  steps.map(({ id, state, ms }) => [id, state, ms === undefined ? undefined : ms / 1000])

const START = [
  line(0, '[queue] Deployment queued: web @ example.com/web:v2'),
  line(2, '[discover] web in /apps/shop/compose.yml'),
  line(2, '[validate] OK'),
  line(2, '[pull] Pulling example.com/web:v2'),
  line(6, '[rollout] Scaling web: 1→2 (example.com/web:v2)'),
  line(8, '[rollout] Waiting for c2 (1/1)'),
]

test('a line splits into its time and its text', () => {
  expect(parseLine(line(3, '[validate] OK'))).toEqual({
    at: at(3).getTime(),
    text: '[validate] OK',
  })
  expect(parseLine('plain')).toEqual({ text: 'plain' })
})

test('each step runs to the first line of the next one', () => {
  const lines = [
    ...START,
    line(14, '[rollout] c2 healthy after 6.0s'),
    line(14, '[rollout] New containers healthy; waiting 3s before draining old containers'),
    line(17, '[rollout] Draining old container c1'),
    line(20, '[rollout] Service web rolled out successfully'),
    line(25, '[prune] Removed 1 image'),
    line(25, '[executor] Deployment successful: web'),
  ]
  expect(brief(stepsOf(lines, 'success', at(99).getTime()))).toEqual([
    ['queue', 'done', 2],
    ['check', 'done', 0],
    ['image', 'done', 4],
    ['start', 'done', 2],
    ['health', 'done', 6],
    ['drain', 'done', 6],
  ])
})

test('the last step of a running deploy counts up to now, the ones ahead have no time', () => {
  const steps = stepsOf(START, 'running', at(11).getTime())
  expect(brief(steps).slice(-2)).toEqual([
    ['health', 'active', 3],
    ['drain', 'pending', undefined],
  ])
})

test('a failed rollout marks the step that broke and shows the clean-up after it', () => {
  const lines = [
    ...START,
    line(30, '[rollout] Rollback triggered: container c2 became unhealthy'),
    line(33, '[executor] ERROR: rolling deploy failed'),
    line(33, '[executor] FAILED (unhealthy): Read its output.'),
  ]
  expect(brief(stepsOf(lines, 'failed', at(99).getTime())).slice(-2)).toEqual([
    ['health', 'failed', 22],
    ['undo', 'done', 3],
  ])
})

test('a deploy that found no service failed in the check', () => {
  const lines = [START[0] ?? '', line(1, '[executor] ERROR: service not found')]
  expect(brief(stepsOf(lines, 'failed', at(99).getTime()))).toEqual([
    ['queue', 'done', 1],
    ['check', 'failed', 0],
  ])
})

test('a log the retention removed has no steps', () => {
  expect(stepsOf(['[log removed by retention policy]'], 'success', 0)).toEqual([])
  expect(stepsOf([], 'running', 0)).toEqual([])
})
