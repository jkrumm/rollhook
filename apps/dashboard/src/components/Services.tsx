import { useFormat } from 'basalt-ui'
import { CardFooter, type QueryStateLike } from 'basalt-ui/cards'
import { type FocusScope, MiniBars, useChartFocus } from 'basalt-ui/charts'
import { DividedItem, DividedList } from 'basalt-ui/page'
import { Pressable } from 'basalt-ui/ui/button'
import { Card, CardBand, CardPhase, Inset } from 'basalt-ui/ui/card'
import { Skeleton } from 'basalt-ui/ui/skeleton'
import { Status } from 'basalt-ui/ui/status'
import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'
import { isBusy, jobsOf, jobVerdict, liveSince, nameOf, tagOf } from '../lib/deploys'
import { age, durationText, laneOf, secondsOf } from '../lib/rows'
import { byActivity, replicasText, serviceVerdict } from '../lib/services'
import { isDown } from '../queries/is-down'

const LANE_HEIGHT = 50

type FooterPhase = NonNullable<Parameters<typeof CardFooter>[0]['phase']>
type LaneProps = { jobs: readonly Job[]; longest: number; scope: FocusScope<Job>; now: number }

// A service's deploys among all listed ones. Every lane has a place for every deploy, so a column is one deploy.
function Lane({ service, jobs, longest, scope, now }: LaneProps & { service: Service }) {
  const mine = new Set(jobsOf(service, jobs).map((job) => job.id))
  return (
    <MiniBars
      form="capsules"
      height={LANE_HEIGHT}
      points={laneOf(jobs, mine, now)}
      max={longest}
      focus={scope}
      sentence={`${service.service}: ${mine.size} of the last ${jobs.length} deploys`}
    />
  )
}

// Six services before they arrive: the row of a service at its height.
function Loading() {
  return (
    <DividedList label="Services">
      {[1, 2, 3, 4, 5, 6].map((row) => (
        <DividedItem key={row} className="flex flex-col justify-center gap-1">
          <Skeleton height={LANE_HEIGHT} />
        </DividedItem>
      ))}
    </DividedList>
  )
}

function ServiceRow({
  service,
  onOpen,
  ...lane
}: LaneProps & { service: Service; onOpen: (id: string) => void }) {
  const f = useFormat()
  const job = service.last_job
  const verdict = serviceVerdict(service)
  const replaced = service.rollback_to?.[0]
  const live = liveSince(service, jobsOf(service, lane.jobs))
  const running = job && isBusy(job.status)
  const version = service.version || '\u2014'
  const name = <span className="text-sm font-medium">{service.service}</span>

  return (
    <DividedItem className="grid grid-cols-12 items-center gap-x-3">
      <div className="col-span-8 flex min-w-0 flex-col items-start @regular:col-span-4 @wide:col-span-3">
        {job ? <Pressable onClick={() => onOpen(job.id)}>{name}</Pressable> : name}
        <span className="hidden text-xs text-muted-foreground @wide:inline">{service.project}</span>
        <span className="text-xs text-muted-foreground @wide:hidden">
          <span className="font-mono">{version}</span>
          {!running && live && `, ${age(live, f, lane.now)}`}
        </span>
      </div>
      <div className="col-span-4 flex min-w-0 flex-col items-start @regular:col-span-3 @wide:col-span-2">
        <Status tone={verdict.tone}>{verdict.label}</Status>
        <span className="hidden text-xs text-muted-foreground @wide:inline">
          {replicasText(service)}
        </span>
      </div>
      <div className="col-span-3 hidden min-w-0 flex-col @wide:flex">
        <span className="font-mono text-sm">{version}</span>
        <span className="text-xs text-muted-foreground">
          {running ? replaced && `replaces ${replaced}` : live && age(live, f, lane.now)}
        </span>
      </div>
      <div className="col-span-5 hidden min-w-0 @regular:block @wide:col-span-4">
        {lane.jobs.length > 0 && <Lane service={service} {...lane} />}
      </div>
    </DividedItem>
  )
}

// What the lanes show; while a deploy is pointed at or stepped to, that deploy in words.
function LaneFooter({
  scope,
  longest,
  counted,
  now,
  phase,
}: {
  scope: FocusScope<Job>
  longest: number
  counted: boolean
  now: number
  phase: FooterPhase
}) {
  const f = useFormat()
  const focus = useChartFocus(scope)
  return (
    <div className="hidden @regular:block">
      <CardFooter
        phase={phase}
        footer={{
          line: focus.readout('One bar per deploy, oldest first', (job) =>
            [
              `${nameOf(job)} ${tagOf(job.image_tag)}`,
              jobVerdict(job).label,
              f.dateTime(new Date(job.created_at)),
              durationText(secondsOf(job, now) * 1000, f),
            ].join(', '),
          ),
          end:
            phase === 'other' && !counted
              ? undefined
              : {
                  label: 'Tallest',
                  value: phase === 'other' ? durationText(longest * 1000, f) : '',
                },
        }}
      />
    </div>
  )
}

export function Services({
  services,
  jobs,
  now,
  onOpen,
  scope,
}: Omit<LaneProps, 'longest'> & {
  services: QueryStateLike & { data?: readonly Service[] | undefined }
  onOpen: (id: string) => void
}) {
  const phase = services.data ? 'other' : isDown(services) ? 'error' : 'loading'
  const longest = Math.max(1, ...jobs.map((job) => secondsOf(job, now)))
  return (
    <Card flush data-shot="services" data-shot-absent="empty">
      <CardBand title="Services" />
      <Inset>
        <CardPhase
          phase={services}
          label="the services"
          skeleton={<Loading />}
          empty={{ cause: 'No service yet.' }}
        >
          <div className="@container">
            <DividedList label="Services" padding="default">
              {services.data &&
                byActivity(services.data).map((service) => (
                  <ServiceRow
                    key={`${service.project}/${service.service}`}
                    service={service}
                    jobs={jobs}
                    longest={longest}
                    now={now}
                    scope={scope}
                    onOpen={onOpen}
                  />
                ))}
            </DividedList>
          </div>
        </CardPhase>
      </Inset>
      {phase !== 'error' && (
        <LaneFooter
          scope={scope}
          longest={longest}
          counted={jobs.length > 0}
          now={now}
          phase={phase}
        />
      )}
    </Card>
  )
}
