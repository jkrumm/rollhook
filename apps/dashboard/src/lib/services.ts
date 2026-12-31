import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'
import type { ServiceState } from '../api/generated/models/serviceState'
import { isBusy, nameOf, tagOf, type Verdict, versionLabel } from './deploys'

const STATE_VERDICTS: Record<ServiceState, Verdict> = {
  running: { tone: 'good', label: 'Healthy' },
  starting: { tone: 'info', label: 'Starting' },
  unhealthy: { tone: 'bad', label: 'Unhealthy' },
  stopped: { tone: 'bad', label: 'Stopped' },
  not_deployed: { tone: 'neutral', label: 'Not deployed' },
}

export type FaultKind = 'deploy_failed' | 'unhealthy' | 'stopped'

// What `rollhook doctor` calls not fine, but for a service that waits for its first deploy: doctor counts it as stopped,
// here the headline names it. Why a deploy failed comes before what a service prints.
export function faultOf(service: Pick<Service, 'state' | 'last_job'>): FaultKind | undefined {
  if (service.last_job?.status === 'failed') return 'deploy_failed'
  if (service.state === 'unhealthy' || service.state === 'stopped') return service.state
  return undefined
}

export function serviceVerdict(service: Pick<Service, 'state' | 'last_job'>): Verdict {
  if (service.last_job && isBusy(service.last_job.status))
    return { tone: 'accent', label: service.last_job.status === 'queued' ? 'Queued' : 'Deploying' }
  const state = STATE_VERDICTS[service.state]
  if (state.tone !== 'bad' && faultOf(service) === 'deploy_failed')
    return { tone: 'bad', label: 'Deploy failed' }
  return state
}

function healthyReplicas(service: Pick<Service, 'replicas'>): number {
  return (service.replicas ?? []).filter((r) => r.health === 'healthy' || r.health === 'none')
    .length
}

export function replicasText(service: Pick<Service, 'replicas'>): string {
  const total = service.replicas?.length ?? 0
  const healthy = healthyReplicas(service)
  if (total === 0) return 'no replica'
  return healthy === total
    ? `${total} ${total === 1 ? 'replica' : 'replicas'}`
    : `${healthy} of ${total} ready`
}

const serves = (service: Service): boolean => healthyReplicas(service) > 0

// Healthy as `rollhook doctor` counts it, but a rollout that starts beside a healthy replica stays healthy.
const isHealthy = (service: Service): boolean =>
  service.state !== 'unhealthy' && service.state !== 'stopped' && serves(service)

// The service with the newest deploy first, a running one before all, one never deployed last.
export function byActivity(services: readonly Service[]): Service[] {
  const at = ({ last_job: job }: Service): string =>
    job === undefined ? '' : isBusy(job.status) ? '~' : (job.finished_at ?? '')
  return services.toSorted((a, b) => (at(a) === at(b) ? 0 : at(a) < at(b) ? 1 : -1))
}

// The name the CLI takes: qualified by the project once two projects share it.
export function cliName(service: Service, all: readonly Service[]): string {
  const shared = all.some((s) => s.service === service.service && s.project !== service.project)
  return shared ? `${service.project}/${service.service}` : service.service
}

export function nextCommand(kind: FaultKind, name: string): string {
  switch (kind) {
    case 'deploy_failed':
      return `rollhook why ${name}`
    case 'unhealthy':
      return `rollhook logs --service ${name}`
    case 'stopped':
      return `rollhook jobs --service ${name.slice(name.lastIndexOf('/') + 1)}`
  }
}

// For a deploy that no listed service has as its newest.
export const logsCommand = (job: Pick<Job, 'id'>): string => `rollhook logs ${job.id.slice(0, 8)}`

export function rollbackCommand(service: Service, all: readonly Service[]): string | undefined {
  if (!service.rollback_to?.length) return undefined
  const shared = cliName(service, all) !== service.service
  return `rollhook rollback ${service.service}${shared ? ` --project ${service.project}` : ''} --to ${service.rollback_to[0]} --wait`
}

// One thing that needs a look, with the words that explain it and the command that says more.
export type Fault = { key: string; name: string; why: string; command: string; jobId?: string }

// A failure of the server as a sentence a person reads: its step prefix goes, the status already says it.
export const sentence = (words: string): string => {
  const text = words.replace(/^rolling deploy failed: /, '')
  const capital = text.charAt(0).toUpperCase() + text.slice(1)
  return /[.!?]$/.test(capital) ? capital : `${capital}.`
}

// After a failed deploy: the version before it, while it still answers.
export function stillServes(service: Service): string | undefined {
  const old = service.version !== tagOf(service.last_job?.image_tag ?? '')
  return old && service.version && serves(service)
    ? `Version ${versionLabel(service.version)} still serves.`
    : undefined
}

function whyOf(kind: FaultKind, service: Service, job: Job | undefined): string {
  const total = service.replicas?.length ?? 0
  switch (kind) {
    case 'deploy_failed': {
      const reason = sentence(
        job?.failure?.message ?? service.last_job?.failure?.hint ?? 'The deploy failed',
      )
      const serving = stillServes(service)
      return serving ? `${reason} ${serving}` : reason
    }
    case 'unhealthy':
      return `${total - healthyReplicas(service)} of ${total} containers fail the healthcheck.`
    case 'stopped':
      return 'No container of it runs.'
  }
}

export function faultsOf(services: readonly Service[], jobs: readonly Job[]): Fault[] {
  const faults = services.flatMap((service): Fault[] => {
    const kind = faultOf(service)
    if (!kind) return []
    const name = cliName(service, services)
    const job = jobs.find((j) => j.id === service.last_job?.id)
    return [
      {
        key: `${service.project}/${service.service}`,
        name,
        why: whyOf(kind, service, job),
        command: nextCommand(kind, name),
        jobId: service.last_job?.id,
      },
    ]
  })
  // A deploy that found no service belongs to none of them, so it speaks for itself while it is the newest.
  const newest = jobs[0]
  if (newest?.status === 'failed' && !services.some((s) => s.last_job?.id === newest.id))
    faults.push({
      key: newest.id,
      name: nameOf(newest),
      why: sentence(newest.failure?.message ?? newest.error ?? 'The deploy failed'),
      command: logsCommand(newest),
      jobId: newest.id,
    })
  return faults
}

const plural = (n: number, one: string): string => `${n} ${one}${n === 1 ? '' : 's'}`

// The answer of the page in one line: is production fine, and which service is not.
export function headline(services: readonly Service[], faults: readonly Fault[]): string {
  const deployed = services.filter((s) => s.state !== 'not_deployed')
  const up = deployed.filter(isHealthy).length
  const allUp = up === deployed.length
  const serving = allUp
    ? `${up > 1 ? 'All ' : ''}${plural(up, 'service')} healthy`
    : `${up} of ${plural(deployed.length, 'service')} healthy`
  if (deployed.length === 0) return 'Nothing runs yet'
  const names = faults.map((f) => f.name).join(', ')
  const count = services.length - deployed.length
  const waiting = count > 0 ? `, ${count} not deployed yet` : ''
  if (faults.length === 0) return `${serving}${waiting}`
  if (allUp) return `${serving}, the last deploy of ${names} failed${waiting}`
  return `${serving}, look at ${names}${waiting}`
}
