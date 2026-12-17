import type { Format } from 'basalt-ui'
import type { RowListProps } from 'basalt-ui/cards'
import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'
import type { ServiceState } from '../api/generated/models/serviceState'

type RowListItem = RowListProps['items'][number]
type Verdict = NonNullable<RowListItem['status']>

const SERVICE_VERDICTS: Record<ServiceState, Verdict> = {
  running: { tone: 'good', label: 'Running' },
  starting: { tone: 'info', label: 'Starting' },
  unhealthy: { tone: 'bad', label: 'Unhealthy' },
  stopped: { tone: 'neutral', label: 'Stopped' },
  not_deployed: { tone: 'neutral', label: 'Not deployed' },
}

// The tag of an image reference: 'ghcr.io/acme/api:b7710fe' is 'b7710fe'; a reference without a tag has none.
export function tagOf(ref: string): string {
  const name = ref.split('@')[0] ?? ref
  return name.slice(name.lastIndexOf('/') + 1).split(':')[1] ?? ''
}

export function jobVerdict(job: Pick<Job, 'status' | 'trigger'>): Verdict {
  switch (job.status) {
    case 'success':
      return { tone: 'good', label: job.trigger === 'rollback' ? 'Rolled back' : 'Live' }
    case 'failed':
      return { tone: 'bad', label: 'Failed' }
    case 'running':
      return { tone: 'info', label: 'Deploying' }
    case 'queued':
      return { tone: 'neutral', label: 'Queued' }
    default:
      return { tone: 'neutral', label: job.status }
  }
}

export function serviceVerdict(service: Pick<Service, 'state' | 'replicas' | 'last_job'>): Verdict {
  const base = SERVICE_VERDICTS[service.state]
  const replicas = service.replicas?.length ?? 0
  const label = replicas > 1 ? `${base.label}, ${replicas} replicas` : base.label
  // A service that runs on while its newest deploy failed is the one thing to look at.
  const failedDeploy = service.last_job?.status === 'failed' && base.tone === 'good'
  return { tone: failedDeploy ? 'warn' : base.tone, label }
}

export function serviceRow(service: Service, f: Format, now: number): RowListItem {
  const job = service.last_job
  const at = job?.finished_at ? f.relative(new Date(job.finished_at), now) : undefined
  const lastDeploy = {
    failed: `last deploy failed ${at}`,
    success: `deployed ${at}`,
    running: 'deploying',
    queued: 'deploy queued',
  }[job?.status ?? 'queued']
  return {
    key: `${service.project}/${service.service}`,
    label: service.service,
    status: serviceVerdict(service),
    value: service.version || undefined,
    valueDetail: job ? lastDeploy : undefined,
  }
}

export function jobRow(job: Job, f: Format, now: number, open: (id: string) => void): RowListItem {
  const created = new Date(job.created_at)
  const duration = new Date(job.updated_at).getTime() - created.getTime()
  return {
    key: job.id,
    label: job.service ?? job.app,
    meta: tagOf(job.image_tag),
    status: jobVerdict(job),
    detail: job.failure ? `${job.failure.message} ${job.failure.hint}` : undefined,
    value: ['queued', 'running'].includes(job.status) ? undefined : f.duration(duration, 'words'),
    valueTooltip: f.dateTime(created),
    valueDetail: f.relative(created, now),
    onClick: () => open(job.id),
  }
}
