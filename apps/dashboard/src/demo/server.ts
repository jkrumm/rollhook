import type { Job } from '../api/generated/models/job'
import type { Replica } from '../api/generated/models/replica'
import type { Service } from '../api/generated/models/service'
import { isBusy } from '../lib/deploys'
import { parseLine } from '../lib/steps'
import { tokenStore } from '../lib/token'
import recorded from './data.json'

// What a RollHook server answered at the moment `generated`. The log of a job that still ran then holds the lines to
// come, with their future times.
export type DemoData = {
  generated: string
  services: Service[]
  jobs: Job[]
  logs: Record<string, string[]>
  container_logs: Record<string, string>
}

const STAMP = /\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ/g
const TICK_MS = 250

// The data as if it had been recorded at `start`: every timestamp moves by the same span.
export function shiftTo(data: DemoData, start: number): DemoData {
  const by = start - Date.parse(data.generated)
  const text = JSON.stringify(data).replace(STAMP, (stamp) =>
    new Date(Date.parse(stamp) + by).toISOString().replace(/\.\d{3}Z$/, 'Z'),
  )
  return JSON.parse(text) as DemoData
}

const endOf = (data: DemoData, job: Job): number =>
  Math.max(...(data.logs[job.id] ?? []).map((line) => parseLine(line).at ?? 0))

function jobAt(data: DemoData, job: Job, now: number): Job {
  const end = endOf(data, job)
  if (!isBusy(job.status) || now < end) return job
  return { ...job, status: 'success', updated_at: new Date(end).toISOString() }
}

function serviceAt(data: DemoData, service: Service, now: number): Service {
  const job = data.jobs.find((j) => j.id === service.last_job?.id)
  if (!job || !isBusy(job.status)) return service
  const replicas = service.replicas ?? []
  const fresh = (r: Replica) => (r.started_at ?? '') > job.created_at
  const settled = jobAt(data, job, now)
  if (!isBusy(settled.status))
    return {
      ...service,
      state: 'running',
      replicas: replicas.filter(fresh).map((r) => ({ ...r, health: 'healthy' })),
      last_job: {
        id: job.id,
        image_tag: job.image_tag,
        status: 'success',
        commit: job.commit,
        finished_at: settled.updated_at,
      },
    }
  const visible = replicas.filter((r) => Date.parse(r.started_at ?? '') <= now)
  return visible.some(fresh)
    ? { ...service, replicas: visible }
    : { ...service, state: 'running', replicas: visible, version: service.rollback_to?.[0] ?? '' }
}

function logStream(data: DemoData, job: Job, now: number): Response {
  const ahead = now - Date.now()
  const lines = data.logs[job.id] ?? []
  const encoder = new TextEncoder()
  let timer: ReturnType<typeof setTimeout>
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      let sent = 0
      const send = (line: string) => controller.enqueue(encoder.encode(`data: ${line}\n\n`))
      const pump = () => {
        for (; sent < lines.length; sent += 1) {
          const line = lines[sent] ?? ''
          if ((parseLine(line).at ?? 0) > Date.now() + ahead) break
          send(line)
        }
        if (sent < lines.length) {
          timer = setTimeout(pump, TICK_MS)
          return
        }
        send('[DONE]')
        controller.close()
      }
      pump()
    },
    cancel: () => clearTimeout(timer),
  })
  return new Response(body, { headers: { 'content-type': 'text/event-stream' } })
}

const json = (body: unknown, status = 200): Response => Response.json(body, { status })
const missing = (): Response => json({ status: 404, title: 'Not Found', detail: 'not found' }, 404)

// The read endpoints the page calls, answered from the data as it stands at `now`.
export function answer(data: DemoData, path: string, now: number): Response {
  if (path === '/services') return json(data.services.map((s) => serviceAt(data, s, now)))
  if (path === '/jobs') return json(data.jobs.map((j) => jobAt(data, j, now)))
  if (path === '/ready') return json({ status: 'ready', docker: 'ok' })
  const [, root, id, rest] = path.split('/')
  const job = root === 'jobs' ? data.jobs.find((j) => j.id === id) : undefined
  if (!job) return missing()
  if (rest === undefined) return json(jobAt(data, job, now))
  if (rest === 'logs') return logStream(data, job, now)
  const output = rest === 'container-logs' ? data.container_logs[job.id] : undefined
  return output === undefined
    ? missing()
    : new Response(output, { headers: { 'content-type': 'text/plain' } })
}

// Stands in for the server: every call of the page is answered from the recorded data, moved to now.
export function startDemo(): void {
  const data = shiftTo(recorded as DemoData, Math.floor(Date.now() / 1000) * 1000)
  tokenStore.set('demo')
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL) => {
      const url = new URL(input instanceof Request ? input.url : input, window.location.href)
      return answer(data, url.pathname, Date.now())
    },
    { preconnect: () => undefined },
  )
}
