import type { Job } from '../api/generated/models/job'
import { isBusy } from './deploys'

type StepId = 'queue' | 'check' | 'image' | 'start' | 'health' | 'drain' | 'undo'
type StepState = 'done' | 'active' | 'failed' | 'pending'

export type Step = { id: StepId; label: string; state: StepState; startedAt?: number; ms?: number }

const LABELS: Record<StepId, string> = {
  queue: 'Queue',
  check: 'Compose check',
  image: 'Image',
  start: 'New containers',
  health: 'Healthcheck',
  drain: 'Old containers drain',
  undo: 'New containers removed',
}

// The line a step starts with. The server logs no step by name; these are the lines of internal/jobs.
const STARTS: readonly (readonly [StepId, RegExp])[] = [
  ['queue', /^\[queue\]/],
  ['check', /^\[(discover|validate)\]/],
  ['image', /^\[(pull|image)\]/],
  ['start', /^\[rollout\] Scaling /],
  ['health', /^\[rollout\] Waiting for /],
  ['drain', /^\[rollout\] (New containers healthy|Draining old container)/],
  ['undo', /^\[rollout\] Rollback triggered/],
]
const END = /^\[(rollout\] Service .* rolled out successfully|executor\] )/

export type LogLine = { at?: number; text: string }

export function parseLine(line: string): LogLine {
  const match = /^\[(\d{4}-\d\d-\d\dT[\d:.]+Z)\] (.*)$/.exec(line)
  return match ? { at: Date.parse(match[1] ?? ''), text: match[2] ?? '' } : { text: line }
}

// The steps of a deploy on the clock of its log: each runs from its first line to the first line of the next one.
// A log the retention removed holds no step, and the answer is empty.
export function stepsOf(lines: readonly string[], status: Job['status'], now: number): Step[] {
  const starts = new Map<StepId, number>()
  let end: number | undefined
  let latest = 0
  for (const { at, text } of lines.map(parseLine)) {
    if (at === undefined) continue
    latest = at
    if (end === undefined && END.test(text)) end = at
    const step = STARTS.find(([, pattern]) => pattern.test(text))?.[0]
    if (step && !starts.has(step)) starts.set(step, at)
  }
  if (starts.size === 0) return []

  const failed = status === 'failed'
  // Discovery logs its line when it is done, so a deploy that ends before it failed in the check.
  if (failed && end !== undefined && starts.size === 1) starts.set('check', end)

  const reached = STARTS.map(([id]) => id).filter((id) => starts.has(id))
  const broken = failed ? reached.findLast((id) => id !== 'undo') : undefined
  const stop = isBusy(status) ? now : (end ?? latest)
  const steps = reached.map((id, i): Step => {
    const startedAt = starts.get(id) ?? stop
    const next = reached[i + 1]
    const last = next === undefined
    const until = next === undefined ? stop : (starts.get(next) ?? stop)
    const state = id === broken ? 'failed' : last && isBusy(status) ? 'active' : 'done'
    return { id, label: LABELS[id], state, startedAt, ms: Math.max(0, until - startedAt) }
  })
  if (!isBusy(status)) return steps
  const ahead = STARTS.map(([id]) => id).filter((id) => id !== 'undo' && !starts.has(id))
  return [...steps, ...ahead.map((id): Step => ({ id, label: LABELS[id], state: 'pending' }))]
}
