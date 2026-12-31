import type { Format } from 'basalt-ui'
import type { Delta, RowListProps } from 'basalt-ui/cards'
import type { MiniBarPoint } from 'basalt-ui/charts'
import type { Job } from '../api/generated/models/job'
import {
  durationOf,
  failureName,
  isBusy,
  jobVerdict,
  nameOf,
  shortSha,
  tagOf,
  versionLabel,
} from './deploys'

type RowListItem = RowListProps['items'][number]

const MINUS = '\u2212'
// A deploy within a fifth of the usual time is a usual deploy: its difference carries no color.
const NOISE = 0.2

export const age = (at: string, f: Format, now: number): string =>
  f.relative(new Date(at), now, { style: 'compact' })

// The seconds of a figure below a minute, the worded duration from there on.
export function durationFigure(ms: number, f: Format): { value: number | string; unit?: string } {
  const seconds = Math.round(ms / 1000)
  return seconds < 60 ? { value: seconds, unit: 's' } : { value: f.duration(ms, 'words') }
}

export function durationText(ms: number, f: Format): string {
  const { value, unit } = durationFigure(ms, f)
  return unit ? `${value} ${unit}` : String(value)
}

export function durationDelta(ms: number, usual: number | undefined, f: Format): Delta | undefined {
  if (usual === undefined) return undefined
  const diff = Math.round(ms / 1000) - Math.round(usual / 1000)
  const sign = diff === 0 ? '' : diff > 0 ? '+' : MINUS
  return {
    value: `${sign}${durationText(Math.abs(diff) * 1000, f)}`,
    polarity: Math.abs(diff) * 1000 > usual * NOISE ? 'up-bad' : 'neutral',
    label: `vs median ${durationText(usual, f)}`,
  }
}

export const usualPill = (usual: number | undefined, f: Format): Delta | undefined =>
  usual === undefined
    ? undefined
    : { value: `usually ${durationText(usual, f)}`, polarity: 'neutral' }

export function jobRow(job: Job, f: Format, now: number, open: (id: string) => void): RowListItem {
  const created = new Date(job.created_at)
  const message = job.commit?.message
  const sha = job.commit?.sha
  const version = sha ? shortSha(sha) : versionLabel(tagOf(job.image_tag))
  const failure = failureName(job)?.toLowerCase()
  // With a message, version and service move under it; without one the row reads service and tag.
  const detail = [message && version, message && nameOf(job), failure].filter(Boolean).join(', ')
  return {
    key: job.id,
    label: message || nameOf(job),
    labelLines: 2,
    meta: message ? undefined : version || undefined,
    detail: detail || undefined,
    status: jobVerdict(job),
    value: isBusy(job.status) ? undefined : durationText(durationOf(job), f),
    valueTooltip: f.dateTime(created),
    valueDetail: age(job.created_at, f, now),
    onClick: () => open(job.id),
  }
}

export const secondsOf = (job: Job, now: number): number =>
  (isBusy(job.status) ? Math.max(0, now - Date.parse(job.created_at)) : durationOf(job)) / 1000

// One service's lane over all listed deploys, so the lanes share one order and a column is one deploy.
export function laneOf(
  jobs: readonly Job[],
  mine: ReadonlySet<string>,
  slow: ReadonlySet<string>,
  now: number,
): MiniBarPoint[] {
  return jobs.map((job) => {
    // Another service's deploy keeps its place as a quiet dot.
    if (!mine.has(job.id)) return { tone: 'neutral' }
    const { tone, label } = jobVerdict(job)
    return {
      value: secondsOf(job, now),
      tone: slow.has(job.id) ? 'warn' : tone,
      label: versionLabel(tagOf(job.image_tag)),
      text: slow.has(job.id) ? `${label}, slower than usual` : label,
    }
  })
}

// The seconds of a step; the log's clock counts whole seconds, so under one is not 0.
export const stepText = (ms: number, f: Format): string =>
  ms < 1_000 ? '<1 s' : durationText(ms, f)
