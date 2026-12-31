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
import {
  jobsOf,
  jobVerdict,
  liveSince,
  nameOf,
  runningCommit,
  servingVersion,
  slowDeploys,
  slowingDown,
  tagOf,
  versionLabel,
} from '../lib/deploys'
import { age, durationText, laneOf, secondsOf } from '../lib/rows'
import { byActivity, replicasText, serviceVerdict } from '../lib/services'
import { isDown } from '../queries/is-down'

const LANE_HEIGHT = 40
const PHONE_ROW = 56

type FooterPhase = NonNullable<Parameters<typeof CardFooter>[0]['phase']>
type LaneProps = {
  jobs: readonly Job[]
  slow: ReadonlySet<string>
  longest: number
  scope: FocusScope<Job>
  now: number
}

// A service's deploys among all listed ones. Every lane has a place for every deploy, so a column is one deploy.
function Lane({ service, jobs, slow, longest, scope, now }: LaneProps & { service: Service }) {
  const mine = new Set(jobsOf(service, jobs).map((job) => job.id))
  return (
    <MiniBars
      form="capsules"
      height={LANE_HEIGHT}
      points={laneOf(jobs, mine, slow, now)}
      max={longest}
      focus={scope}
      sentence={`${service.service}: ${mine.size} of the last ${jobs.length} deploys`}
    />
  )
}

// Eight services before they arrive. On a phone a row is taller: its message takes two lines.
function Loading() {
  return (
    <div className="@container">
      <DividedList label="Services" padding="default">
        {[1, 2, 3, 4, 5, 6, 7, 8].map((row) => (
          <DividedItem key={row}>
            <div className="@regular:hidden">
              <Skeleton height={PHONE_ROW} />
            </div>
            <div className="hidden @regular:block">
              <Skeleton height={LANE_HEIGHT} />
            </div>
          </DividedItem>
        ))}
      </DividedList>
    </div>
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
  const mine = jobsOf(service, lane.jobs)
  const live = liveSince(service, mine)
  const message = runningCommit(service, mine)?.message
  const version = versionLabel(servingVersion(service, mine)) || '\u2014'
  const slower = slowingDown(mine)
  const name = <span className="text-sm font-medium">{service.service}</span>

  return (
    <DividedItem className="grid grid-cols-12 items-center gap-x-3">
      <div className="col-span-8 flex min-w-0 flex-col items-start @regular:col-span-5 @wide:col-span-6">
        <span className="flex min-w-0 max-w-full flex-wrap items-baseline gap-x-2">
          {job ? <Pressable onClick={() => onOpen(job.id)}>{name}</Pressable> : name}
          <span className="hidden text-xs text-muted-foreground @wide:inline">
            {service.project}
          </span>
          <span className="text-xs text-muted-foreground">
            <span className="font-mono">{version}</span>
            {live && `, ${age(live, f, lane.now)}`}
          </span>
        </span>
        {message && (
          <span
            data-shot-cut="A commit message takes one line; the sheet shows it whole"
            className="line-clamp-2 max-w-full text-sm @regular:line-clamp-1"
          >
            {message}
          </span>
        )}
      </div>
      <div className="col-span-4 flex min-w-0 flex-col items-start @regular:col-span-3 @wide:col-span-2">
        <Status tone={verdict.tone}>{verdict.label}</Status>
        <span className="text-xs text-muted-foreground">
          <span className="hidden @wide:inline">
            {replicasText(service)}
            {slower && ', '}
          </span>
          {slower && 'getting slower'}
        </span>
      </div>
      <div className="col-span-4 hidden min-w-0 @regular:block">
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
  slow,
}: {
  slow: ReadonlySet<string>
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
          line: focus.readout('One bar per deploy, oldest first, amber slower than usual', (job) =>
            [
              `${nameOf(job)} ${versionLabel(tagOf(job.image_tag))}`,
              jobVerdict(job).label,
              f.dateTime(new Date(job.created_at)),
              durationText(secondsOf(job, now) * 1000, f),
              ...(slow.has(job.id) ? ['slower than usual'] : []),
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
}: Omit<LaneProps, 'longest' | 'slow'> & {
  services: QueryStateLike & { data?: readonly Service[] | undefined }
  onOpen: (id: string) => void
}) {
  const phase = services.data ? 'other' : isDown(services) ? 'error' : 'loading'
  const longest = Math.max(1, ...jobs.map((job) => secondsOf(job, now)))
  const slow = slowDeploys(jobs)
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
                    slow={slow}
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
          slow={slow}
        />
      )}
    </Card>
  )
}
