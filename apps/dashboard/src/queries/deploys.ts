import { queryOptions } from '@tanstack/react-query'
import { liveQuery } from 'basalt-ui/data'
import { ok } from '../api/client'
import { getJob, getJobContainerLogs, getJobs } from '../api/generated/jobs/jobs'
import { getServices } from '../api/generated/services/services'

const EVERY_5_S = { class: 'ticker', every: 5_000 } as const

export const servicesQuery = () =>
  liveQuery(
    queryOptions({ queryKey: ['services'], queryFn: async () => ok(await getServices()) ?? [] }),
    EVERY_5_S,
  )

export const jobsQuery = () =>
  liveQuery(
    queryOptions({
      queryKey: ['jobs'],
      queryFn: async () => ok(await getJobs({ limit: 20 })) ?? [],
    }),
    EVERY_5_S,
  )

// A job that is still queued or running is read every 2 s; a finished one never changes.
export const jobQuery = (id: string) =>
  liveQuery(queryOptions({ queryKey: ['job', id], queryFn: async () => ok(await getJob(id)) }), {
    class: 'ticker',
    every: (q) =>
      q.state.data && ['queued', 'running'].includes(q.state.data.status) ? 2_000 : false,
  })

// The container output of a failed rollout is saved once and never changes. A 404 (retention) is no failure to retry.
export const containerLogQuery = (id: string) =>
  liveQuery(
    queryOptions({
      queryKey: ['job', id, 'container-logs'],
      queryFn: async () => ok(await getJobContainerLogs(id)),
      retry: false,
    }),
    'static',
  )
