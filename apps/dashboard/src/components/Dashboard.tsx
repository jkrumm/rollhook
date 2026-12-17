import { useQuery } from '@tanstack/react-query'
import { inAppHref, useFormat, useNow } from 'basalt-ui'
import { RowList } from 'basalt-ui/cards'
import { Page, PageBar } from 'basalt-ui/page'
import { useState } from 'react'
import { jobRow, serviceRow } from '../lib/rows'
import { jobsQuery, servicesQuery } from '../queries/deploys'
import { JobSheet } from './JobSheet'

function initialJob() {
  return new URLSearchParams(window.location.search).get('job')
}

export function Dashboard() {
  const f = useFormat()
  const now = useNow(30_000)
  const services = useQuery(servicesQuery())
  const jobs = useQuery(jobsQuery())
  const [jobId, setJobId] = useState(initialJob)

  function openJob(id: string | null) {
    setJobId(id)
    window.history.replaceState(
      null,
      '',
      id ? `?job=${encodeURIComponent(id)}` : window.location.pathname,
    )
  }

  return (
    <Page>
      <PageBar
        title="RollHook"
        identity={{ subtitle: window.location.host }}
        actions={[{ id: 'api', label: 'API', href: inAppHref('/openapi') }]}
      />
      <RowList
        title="Services"
        phase={services}
        bodyRows={Math.max(services.data?.length ?? 1, 1)}
        items={(services.data ?? []).map((s) => serviceRow(s, f, now))}
        empty={{ cause: 'No services yet: a Compose service shows here once it can be deployed.' }}
        lines={2}
        mono
      />
      <RowList
        title="Recent deploys"
        phase={jobs}
        items={(jobs.data ?? []).map((j) => jobRow(j, f, now, openJob))}
        active={jobId}
        empty={{ cause: 'No deploys yet: run one with rollhook deploy.' }}
        lines={2}
        bodyRows={20}
        mono
      />
      <JobSheet id={jobId} onClose={() => openJob(null)} />
    </Page>
  )
}
