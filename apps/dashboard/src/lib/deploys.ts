import type { Tone } from 'basalt-ui/cards'
import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'

export type Verdict = { tone: Tone; label: string }

// The tag of an image reference: 'ghcr.io/acme/api:b7710fe' is 'b7710fe'; a reference without a tag has none.
export function tagOf(ref: string): string {
  const name = ref.split('@')[0] ?? ref
  return name.slice(name.lastIndexOf('/') + 1).split(':')[1] ?? ''
}

export const isBusy = (status: string): boolean => status === 'queued' || status === 'running'

export const nameOf = (job: Pick<Job, 'service' | 'app'>): string => job.service ?? job.app

export function jobVerdict(job: Pick<Job, 'status' | 'trigger'>): Verdict {
  switch (job.status) {
    case 'success':
      return { tone: 'good', label: job.trigger === 'rollback' ? 'Rolled back' : 'Live' }
    case 'failed':
      return { tone: 'bad', label: 'Failed' }
    case 'running':
      return { tone: 'accent', label: 'Deploying' }
    case 'queued':
      return { tone: 'neutral', label: 'Queued' }
    default:
      return { tone: 'neutral', label: job.status }
  }
}

export function durationOf(job: Pick<Job, 'created_at' | 'updated_at'>): number {
  return Math.max(0, Date.parse(job.updated_at) - Date.parse(job.created_at))
}

// The deploy a visitor came for: the one that runs, else the newest.
export function leadJob(jobs: readonly Job[]): Job | undefined {
  return jobs.find((job) => job.status === 'running') ?? jobs[0]
}

export function median(values: readonly number[]): number | undefined {
  const sorted = values.toSorted((a, b) => a - b)
  const upper = sorted[Math.floor(sorted.length / 2)]
  const lower = sorted[Math.floor((sorted.length - 1) / 2)]
  return upper === undefined || lower === undefined ? undefined : (lower + upper) / 2
}

export const medianDuration = (jobs: readonly Job[]): number | undefined =>
  median(jobs.filter((job) => job.status === 'success').map(durationOf))

// A job from before RollHook recorded the project has none and belongs to any, as on the server.
const sameProject = (a: string | undefined, b: string | undefined): boolean =>
  a === undefined || b === undefined || a === b

// The base a deploy is read against: the median of the same service's other successful deploys.
export function usualDuration(job: Job, jobs: readonly Job[]): number | undefined {
  return medianDuration(
    jobs.filter(
      (other) =>
        other.id !== job.id &&
        other.service === job.service &&
        other.compose_path === job.compose_path &&
        sameProject(other.project, job.project),
    ),
  )
}

// When the version a service runs went live: a failed newest deploy left the one before it in place.
export function liveSince(
  service: Pick<Service, 'last_job'>,
  mine: readonly Job[],
): string | undefined {
  if (service.last_job?.status === 'success') return service.last_job.finished_at
  return mine
    .filter((job) => job.status === 'success')
    .map((job) => job.updated_at)
    .toSorted()
    .at(-1)
}

// The project and the compose file of the service's newest job tell its jobs apart from those of a service of that name
// in another project; without that job the image repository stands in for the compose file.
export function jobsOf(
  service: Pick<Service, 'project' | 'service' | 'image' | 'last_job'>,
  jobs: readonly Job[],
): Job[] {
  const path = jobs.find((job) => job.id === service.last_job?.id)?.compose_path
  return jobs.filter(
    (job) =>
      job.service === service.service &&
      sameProject(job.project, service.project) &&
      (path === undefined
        ? job.image_tag.startsWith(`${service.image}:`)
        : job.compose_path === path),
  )
}
