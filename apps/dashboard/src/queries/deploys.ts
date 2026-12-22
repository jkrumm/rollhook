import { queryOptions } from '@tanstack/react-query'
import { liveQuery } from 'basalt-ui/data'
import { ApiError, ok } from '../api/client'
import { getReady } from '../api/generated/health/health'
import { getJob, getJobContainerLogs, getJobs } from '../api/generated/jobs/jobs'
import type { Job } from '../api/generated/models/job'
import { getServiceLogs, getServices } from '../api/generated/services/services'
import { isBusy } from '../lib/deploys'

// The deploys the page lists, draws in the lanes and takes its medians from.
const JOB_COUNT = 30
const LOG_TAIL = 60

const cadence = (jobs: readonly Pick<Job, 'status'>[] | undefined) =>
  jobs?.some((job) => isBusy(job.status)) ? 2_000 : 5_000

export const servicesQuery = () =>
  liveQuery(
    queryOptions({ queryKey: ['services'], queryFn: async () => ok(await getServices()) ?? [] }),
    {
      class: 'ticker',
      every: (q) => cadence(q.state.data?.flatMap((service) => service.last_job ?? [])),
    },
  )

export const jobsQuery = () =>
  liveQuery(
    queryOptions({
      queryKey: ['jobs'],
      queryFn: async () => ok(await getJobs({ limit: JOB_COUNT })) ?? [],
    }),
    { class: 'ticker', every: (q) => cadence(q.state.data) },
  )

// Asked only once the services fail to load: whether Docker is the reason. A 503 is an answer, not an error.
export const dockerQuery = () =>
  liveQuery(
    queryOptions({
      queryKey: ['ready'],
      queryFn: async () => {
        try {
          return ok(await getReady()).docker
        } catch (error) {
          const body = error instanceof ApiError ? error.body : undefined
          if (typeof body === 'object' && body !== null && 'docker' in body) return body.docker
          throw error
        }
      },
      retry: false,
    }),
    { class: 'ticker', every: 5_000 },
  )

// A job that is still queued or running is read every 2 s; a finished one never changes.
export const jobQuery = (id: string) =>
  liveQuery(queryOptions({ queryKey: ['job', id], queryFn: async () => ok(await getJob(id)) }), {
    class: 'ticker',
    every: (q) => (q.state.data && isBusy(q.state.data.status) ? 2_000 : false),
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

// What the running containers of a service print now, newest replica first.
export const serviceLogQuery = ({ project, service }: { project: string; service: string }) =>
  liveQuery(
    queryOptions({
      queryKey: ['service', project, service, 'logs'],
      queryFn: async () =>
        ok(await getServiceLogs(project, service, { tail: LOG_TAIL })).replicas ?? [],
      retry: false,
    }),
    { class: 'ticker', every: 5_000 },
  )
