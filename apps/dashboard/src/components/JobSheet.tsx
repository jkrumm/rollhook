import { useQuery } from '@tanstack/react-query'
import { useFormat, useNow } from 'basalt-ui'
import { Facts, type FactRow, Heading, QueryState } from 'basalt-ui/page'
import { Card } from 'basalt-ui/ui/card'
import { Sheet, SheetContent } from 'basalt-ui/ui/sheet'
import { Status } from 'basalt-ui/ui/status'
import type { ReactNode } from 'react'
import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'
import {
  durationOf,
  isBusy,
  jobVerdict,
  nameOf,
  tagOf,
  versionLabel,
  titleOf,
  usualDuration,
} from '../lib/deploys'
import { useJobLog } from '../lib/job-log'
import { age, durationText } from '../lib/rows'
import {
  cliName,
  faultOf,
  logsCommand,
  nextCommand,
  rollbackCommand,
  sentence,
  stillServes,
} from '../lib/services'
import { parseLine, recordedSteps, stepsOf, usualSteps } from '../lib/steps'
import { containerLogQuery, jobQuery, serviceLogQuery } from '../queries/deploys'
import { Command } from './Command'
import { CommitLine } from './CommitLine'
import { DeploySteps } from './DeploySteps'
import { Output } from './Output'

type Context = { services: readonly Service[]; jobs: readonly Job[] }

function Part({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="flex min-w-0 flex-col gap-2">
      <Heading level={3}>{title}</Heading>
      {children}
    </section>
  )
}

// What the container prints: the saved output of a failed rollout, else what an unhealthy service prints now.
function ContainerOutput({ job, service }: { job: Job; service: Service | undefined }) {
  const failed = job.failure?.container !== undefined
  const saved = useQuery({ ...containerLogQuery(job.id), enabled: failed })
  const live = useQuery({
    ...serviceLogQuery(service ?? { project: '', service: '' }),
    enabled: !failed && service !== undefined && faultOf(service) === 'unhealthy',
  })
  const lines = failed
    ? saved.data?.trimEnd().split('\n')
    : live.data?.flatMap((replica) => replica.lines ?? [])
  return lines?.length ? <Output title="Container output" lines={lines} /> : null
}

function NextStep({
  job,
  service,
  services,
}: {
  job: Job
  service: Service
  services: Context['services']
}) {
  const kind = faultOf(service)
  const rollback = rollbackCommand(service, services)
  const failed = job.status === 'failed'
  if (kind === undefined && !rollback) return null
  if (isBusy(job.status)) return null
  // A failed deploy left the old version in place, so there is nothing to roll back.
  const commands = [
    kind && nextCommand(kind, cliName(service, services)),
    failed ? undefined : rollback,
  ].filter((command) => command !== undefined)
  return (
    <Part
      title={kind ? 'Next step' : `Roll back to ${versionLabel(service.rollback_to?.[0] ?? '')}`}
    >
      <Card>
        {commands.map((command) => (
          <Command key={command}>{command}</Command>
        ))}
      </Card>
    </Part>
  )
}

function JobDetail({ job, services, jobs }: Context & { job: Job }) {
  const f = useFormat()
  const busy = isBusy(job.status)
  const now = useNow(busy ? 1_000 : 60_000)
  const log = useJobLog(job.id)
  const verdict = jobVerdict(job)
  const usual = usualDuration(job, jobs)
  const steps = job.steps?.length ? recordedSteps(job) : stepsOf(log.lines, job.status, now)
  // Only the newest deploy of a service speaks for what runs now.
  const service = services.find((s) => s.last_job?.id === job.id)
  const took = durationText(busy ? now - Date.parse(job.created_at) : durationOf(job), f)

  // The way out of a fault comes first; the way back from a healthy deploy comes after its steps.
  const faulty = service ? faultOf(service) !== undefined : job.status === 'failed'
  const nextStep = service ? (
    <NextStep job={job} service={service} services={services} />
  ) : (
    job.status === 'failed' && (
      <Part title="Next step">
        <Card>
          <Command>{logsCommand(job)}</Command>
        </Card>
      </Part>
    )
  )

  const serving = service && job.status === 'failed' ? stillServes(service) : undefined
  const failure = [job.failure && sentence(job.failure.message), serving].filter(Boolean).join(' ')

  const facts: FactRow[] = [
    {
      label: 'Started',
      value: `${f.dateTime(new Date(job.created_at))}, ${age(job.created_at, f, now)}`,
    },
    {
      label: busy ? 'Running for' : 'Took',
      value: usual === undefined ? took : `${took}, usually ${durationText(usual, f)}`,
    },
    { label: 'Image', value: <span className="font-mono wrap-anywhere">{job.image_tag}</span> },
    { label: 'Job', value: <span className="font-mono wrap-anywhere">{job.id}</span> },
  ]

  return (
    <div className="flex min-w-0 flex-col gap-6">
      <div className="flex min-w-0 flex-col gap-2">
        {job.commit?.message && <Heading level={3}>{titleOf(job)}</Heading>}
        {job.commit && <CommitLine job={job} now={now} />}
        <Status tone={verdict.tone}>{verdict.label}</Status>
        {job.failure ? (
          <>
            <p className="text-md wrap-anywhere">{failure}</p>
            <p className="text-sm wrap-anywhere text-muted-foreground">{job.failure.hint}</p>
          </>
        ) : (
          job.error && <p className="text-md wrap-anywhere">{job.error}</p>
        )}
      </div>
      {faulty && nextStep}
      <ContainerOutput job={job} service={service} />
      {steps.length > 0 && (
        <Part title="Steps">
          <DeploySteps steps={steps} usual={usualSteps(job, jobs)} />
        </Part>
      )}
      {!faulty && nextStep}
      <Part title="Details">
        <Facts rows={facts} layout="stacked" columns={2} />
      </Part>
      <Output
        title="Log"
        lines={log.lines
          .map(parseLine)
          .map(({ at, text }) =>
            at === undefined ? text : `${f.time(new Date(at), { second: '2-digit' })} ${text}`,
          )}
      />
    </div>
  )
}

export default function JobSheet({
  id,
  services,
  jobs,
  onClose,
}: Context & { id: string; onClose: () => void }) {
  const query = useQuery(jobQuery(id))
  const job = query.data

  return (
    <Sheet open onOpenChange={(open) => !open && onClose()}>
      <SheetContent
        className="w-160 max-w-full"
        title={job ? nameOf(job) : 'Deploy'}
        tag={(job && versionLabel(tagOf(job.image_tag))) || undefined}
      >
        <QueryState phase={query} tier="section" label="this deploy">
          {job && <JobDetail key={job.id} job={job} services={services} jobs={jobs} />}
        </QueryState>
      </SheetContent>
    </Sheet>
  )
}
