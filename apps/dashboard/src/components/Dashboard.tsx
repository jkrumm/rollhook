import { useQuery } from '@tanstack/react-query'
import { inAppHref, useFormat, useNow } from 'basalt-ui'
import { RowList } from 'basalt-ui/cards'
import { useFocusScope } from 'basalt-ui/charts'
import { cn } from 'basalt-ui/core/cn'
import { shotState } from 'basalt-ui/data'
import { CardGrid, Page, PageBar } from 'basalt-ui/page'
import { lazy, Suspense, useMemo, useState } from 'react'
import type { Job } from '../api/generated/models/job'
import { durationOf, failureCount, jobVerdict, nameOf } from '../lib/deploys'
import { HOST } from '../lib/host'
import { durationText, jobRow } from '../lib/rows'
import { faultsOf } from '../lib/services'
import { dockerQuery, jobsQuery, servicesQuery } from '../queries/deploys'
import { isDown } from '../queries/is-down'
import { Faults } from './Faults'
import { FirstDeploy } from './FirstDeploy'
import { LatestDeploy } from './LatestDeploy'
import { Services } from './Services'
import { Summary } from './Summary'
import { TimeSpent } from './TimeSpent'

const JobSheet = lazy(() => import('./JobSheet'))

// Rows of the feed that end it about level with the two cards beside it: a deploy is shorter than a service.
const feedRows = (services: number) => Math.min(15, Math.max(4, Math.round(services * 1.6)))
const jobId = (job: Job) => job.id
const initialJob = () => new URLSearchParams(window.location.search).get('job')

export function Dashboard() {
  const f = useFormat()
  const now = useNow(30_000)
  const services = shotState(useQuery(servicesQuery()))
  const jobs = shotState(useQuery(jobsQuery()))
  const docker = useQuery({ ...dockerQuery(), enabled: isDown(services) })
  const [openId, setOpenId] = useState(initialJob)

  // The lanes and the arrow keys run from the oldest deploy to the newest; the list below shows them newest first.
  const inOrder = useMemo(() => jobs.data?.toReversed(), [jobs.data])
  const scope = useFocusScope(inOrder, {
    announce: (job) =>
      `${nameOf(job)}: ${jobVerdict(job).label}, ${durationText(durationOf(job), f)}`,
  })

  function open(id: string | null) {
    setOpenId(id)
    window.history.replaceState(
      null,
      '',
      id ? `?job=${encodeURIComponent(id)}` : window.location.pathname,
    )
  }

  const ready = services.data !== undefined && jobs.data !== undefined
  const answered = services.data !== undefined && (ready || isDown(jobs))
  const faults = answered ? faultsOf(services.data, jobs.data ?? []) : []
  const nothing = ready && jobs.data.length === 0 && !services.data.some((s) => s.replicas?.length)

  return (
    <Page landmark>
      <PageBar
        title="RollHook"
        identity={{ subtitle: HOST }}
        actions={
          import.meta.env.MODE === 'demo'
            ? []
            : [{ id: 'api', label: 'API', href: inAppHref('/openapi') }]
        }
      />
      <Summary services={services} jobs={jobs} faults={faults} docker={docker.data} />
      <Faults faults={faults} onOpen={open} />
      {nothing ? (
        <FirstDeploy service={services.data[0]} />
      ) : (
        <CardGrid split="2:1">
          {/* Failed, the card ends under its message instead of standing as tall as the column beside it. */}
          <div
            className={cn(
              'contents @wide:flex @wide:min-w-0 @wide:flex-col @wide:gap-4',
              isDown(services) && !services.data && '@wide:self-start',
            )}
          >
            <div className="order-2 min-w-0 @wide:order-none">
              <Services
                services={services}
                jobs={inOrder ?? []}
                scope={scope}
                now={now}
                onOpen={open}
              />
            </div>
            <div
              className="order-3 min-w-0 @wide:order-none"
              data-shot="time-spent"
              data-shot-absent="empty"
            >
              <TimeSpent services={services} jobs={jobs} />
            </div>
          </div>
          {/* On a phone: Latest deploy, Services, Where the time goes, Deploys. */}
          <div className="contents @wide:flex @wide:flex-col @wide:gap-4">
            <div className="order-1 min-w-0 @wide:order-none">
              <LatestDeploy jobs={jobs} onOpen={open} />
            </div>
            <div
              className="order-4 min-w-0 @wide:order-none"
              data-shot="deploys"
              data-shot-absent="empty"
              data-shot-cut="A commit message takes two lines; the sheet shows it whole"
            >
              <RowList
                title="Deploys"
                subtitle={jobs.data ? failureCount(jobs.data) : 'Failures'}
                phase={jobs}
                items={(jobs.data ?? []).map((job) => jobRow(job, f, now, open))}
                active={openId}
                empty={{ cause: 'No deploy yet.' }}
                lines={2}
                // Failed, the list stands short under its message; loading, it holds the height of eight services.
                bodyRows={feedRows(services.data?.length ?? (isDown(services) ? 0 : 8))}
                focus={{ focus: scope, id: jobId }}
              />
            </div>
          </div>
        </CardGrid>
      )}
      {scope.live}
      {openId !== null && (
        <Suspense>
          <JobSheet
            id={openId}
            services={services.data ?? []}
            jobs={jobs.data ?? []}
            onClose={() => open(null)}
          />
        </Suspense>
      )}
    </Page>
  )
}
