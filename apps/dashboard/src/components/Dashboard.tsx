import { useQuery } from '@tanstack/react-query'
import { inAppHref, useFormat, useNow } from 'basalt-ui'
import { RowList } from 'basalt-ui/cards'
import { useFocusScope } from 'basalt-ui/charts'
import { cn } from 'basalt-ui/core/cn'
import { shotState } from 'basalt-ui/data'
import { Page, PageBar } from 'basalt-ui/page'
import { lazy, Suspense, useMemo, useState } from 'react'
import type { Job } from '../api/generated/models/job'
import { durationOf, jobVerdict, nameOf } from '../lib/deploys'
import { HOST } from '../lib/host'
import { durationText, jobRow } from '../lib/rows'
import { faultsOf } from '../lib/services'
import { dockerQuery, jobsQuery, servicesQuery } from '../queries/deploys'
import { useHeldError } from '../queries/held-error'
import { Faults } from './Faults'
import { FirstDeploy } from './FirstDeploy'
import { LatestDeploy } from './LatestDeploy'
import { Services } from './Services'
import { Summary } from './Summary'

const JobSheet = lazy(() => import('./JobSheet'))

// Rows of the feed that end it level with the services beside it: a service is 75 px tall, a deploy 48 px.
const feedRows = (services: number) => Math.min(15, Math.max(4, Math.round(services * 1.56 - 7.5)))
const jobId = (job: Job) => job.id
const initialJob = () => new URLSearchParams(window.location.search).get('job')

export function Dashboard() {
  const f = useFormat()
  const now = useNow(30_000)
  const services = shotState(useHeldError(useQuery(servicesQuery())))
  const jobs = shotState(useHeldError(useQuery(jobsQuery())))
  const docker = useQuery({ ...dockerQuery(), enabled: services.isError })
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
  const answered = services.data !== undefined && (ready || jobs.isError)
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
        <div className="grid gap-4 @wide:grid-cols-3">
          <div className="min-w-0 @wide:col-start-3">
            <LatestDeploy jobs={jobs} onOpen={open} />
          </div>
          {/* Failed, the card ends under its message instead of standing as tall as the column beside it. */}
          <div
            className={cn(
              'min-w-0 @wide:col-span-2 @wide:col-start-1 @wide:row-span-2 @wide:row-start-1',
              services.isError && !services.data && '@wide:self-start',
            )}
          >
            <Services
              services={services}
              jobs={inOrder ?? []}
              scope={scope}
              now={now}
              onOpen={open}
            />
          </div>
          <div className="min-w-0 @wide:col-start-3" data-shot="deploys" data-shot-absent="empty">
            <RowList
              title="Deploys"
              phase={jobs}
              items={(jobs.data ?? []).map((job) => jobRow(job, f, now, open))}
              active={openId}
              empty={{ cause: 'No deploy yet.' }}
              lines={2}
              bodyRows={feedRows(services.data?.length ?? 0)}
              focus={{ focus: scope, id: jobId }}
            />
          </div>
        </div>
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
