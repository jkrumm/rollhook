import type { Tone } from 'basalt-ui/cards'
import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'

export type Verdict = { tone: Tone; label: string }

// The tag of an image reference: 'ghcr.io/acme/api:b7710fe' is 'b7710fe'; a reference without a tag has none.
export function tagOf(ref: string): string {
  const name = ref.split('@')[0] ?? ref
  return name.slice(name.lastIndexOf('/') + 1).split(':')[1] ?? ''
}

export const shortSha = (sha: string): string => sha.slice(0, 7)

// A tag as the page writes it: a commit hash is cut to 7 characters and any other long tag is cut short, as a row
// gives a version no room to shrink. The sheet's "Image" fact holds the whole reference.
export function versionLabel(tag: string): string {
  if (/^(?=.*[a-f])[0-9a-f]{12,}$/.test(tag)) return shortSha(tag)
  return tag.length > 20 ? `${tag.slice(0, 19)}\u2026` : tag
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

export const sameService = (a: Job, b: Job): boolean =>
  a.service === b.service && a.compose_path === b.compose_path && sameProject(a.project, b.project)

// The base a deploy is read against: the median of the same service's other successful deploys.
export function usualDuration(job: Job, jobs: readonly Job[]): number | undefined {
  return medianDuration(jobs.filter((other) => other.id !== job.id && sameService(job, other)))
}

// Slower than usual by enough to be worth a look: over 1.2 times the base and 2 s or more.
const isSlower = (ms: number, base: number): boolean => ms > base * 1.2 && ms - base >= 2_000

// The deploys that took longer than the service's earlier successful ones usually did.
export function slowDeploys(jobs: readonly Job[]): Set<string> {
  const slow = jobs.filter((job) => {
    const before = medianDuration(
      jobs.filter((other) => other.created_at < job.created_at && sameService(job, other)),
    )
    return job.status === 'success' && before !== undefined && isSlower(durationOf(job), before)
  })
  return new Set(slow.map((job) => job.id))
}

// A service gets slower when the newer half of its successful deploys is slower than the older half.
export function slowingDown(mine: readonly Job[]): boolean {
  const done = mine
    .filter((job) => job.status === 'success')
    .toSorted((a, b) => (a.created_at < b.created_at ? -1 : 1))
  if (done.length < 4) return false
  const half = Math.floor(done.length / 2)
  const older = medianDuration(done.slice(0, half))
  const newer = medianDuration(done.slice(-half))
  return older !== undefined && newer !== undefined && isSlower(newer, older)
}

// What a deploy is called: its commit message, else its service.
export const titleOf = (job: Pick<Job, 'commit' | 'service' | 'app'>): string =>
  job.commit?.message || nameOf(job)

// The deploy under way whose containers already are the newest of the service.
const arriving = (service: Pick<Service, 'version' | 'last_job'>) => {
  const job = service.last_job
  return job && isBusy(job.status) && tagOf(job.image_tag) === service.version ? job : undefined
}

// Callers hand in deploys in either order, so the newest is picked by its start.
const newestSuccess = (mine: readonly Job[], version?: string): Job | undefined =>
  mine
    .filter((job) => job.status === 'success')
    .filter((job) => version === undefined || tagOf(job.image_tag) === version)
    .toSorted((a, b) => (a.created_at < b.created_at ? 1 : -1))[0]

// The version that serves: while a deploy rolls out, the containers it replaces still answer.
export function servingVersion(
  service: Pick<Service, 'version' | 'last_job'>,
  mine: readonly Job[],
): string {
  const last = arriving(service) && newestSuccess(mine)
  return last ? tagOf(last.image_tag) : service.version
}

// The commit of the serving version: the newest successful deploy of that tag, else the first one under way.
export function runningCommit(
  service: Pick<Service, 'version' | 'last_job'>,
  mine: readonly Job[],
): Job['commit'] {
  const version = servingVersion(service, mine)
  const live = newestSuccess(mine, version)
  if (live) return live.commit
  // The listed deploys are capped; the service's own last one is not.
  const last = service.last_job
  const own = last && (last.status === 'success' || isBusy(last.status))
  return own && tagOf(last.image_tag) === version ? last.commit : undefined
}

const words = (kind: string): string => {
  const text = kind.replaceAll('_', ' ')
  return text.charAt(0).toUpperCase() + text.slice(1)
}

export const failureName = (job: Pick<Job, 'status' | 'failure'>): string | undefined =>
  job.status === 'failed' && job.failure ? words(job.failure.kind) : undefined

// How many of the listed deploys failed, and why most often; a tie goes to the newest.
export function failureCount(jobs: readonly Job[]): string {
  const failed = jobs.filter((job) => job.status === 'failed')
  if (failed.length === 0) return 'None failed'
  const kinds = failed.flatMap((job) => failureName(job) ?? [])
  const times = (kind: string): number => kinds.filter((other) => other === kind).length
  const [most] = kinds.toSorted((a, b) => times(b) - times(a))
  // "Mostly" only for a kind that outnumbers every other one.
  const leads = most && kinds.every((kind) => kind === most || times(kind) < times(most))
  return leads ? `${failed.length} failed, mostly ${most.toLowerCase()}` : `${failed.length} failed`
}

// When the version a service runs went live: a failed newest deploy left the one before it in place.
export function liveSince(
  service: Pick<Service, 'version' | 'last_job'>,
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
