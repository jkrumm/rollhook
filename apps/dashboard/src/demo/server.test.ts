import { expect, test } from 'bun:test'
import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'
import { faultsOf } from '../lib/services'
import recorded from './data.json'
import { answer, type DemoData, shiftTo } from './server'

const START = Date.parse('2027-03-01T10:00:00Z')
const data = shiftTo(recorded as DemoData, START)
const read = async <T>(path: string, now = START): Promise<T> =>
  (await answer(data, path, now).json()) as T

test('the recorded times move to the start of the page', () => {
  expect(data.generated).toBe('2027-03-01T10:00:00Z')
  expect(data.jobs.every((job) => Date.parse(job.created_at) <= START)).toBe(true)
})

test('one deploy runs and ends live, on the containers it started', async () => {
  const runs = (await read<Job[]>('/jobs')).filter((job) => job.status === 'running')
  expect(runs).toHaveLength(1)
  const id = runs[0]?.id
  const later = START + 60_000
  expect(await read<Job>(`/jobs/${id}`, later)).toMatchObject({ status: 'success' })
  const service = (await read<Service[]>('/services', later)).find((s) => s.last_job?.id === id)
  expect(service).toMatchObject({ state: 'running', last_job: { status: 'success' } })
  expect(service?.replicas).toHaveLength(2)
})

test('the set holds one service whose last deploy failed, with its container output', async () => {
  const faults = faultsOf(await read<Service[]>('/services'), await read<Job[]>('/jobs'))
  expect(faults.map((fault) => fault.name)).toEqual(['worker'])
  const output = answer(data, `/jobs/${faults[0]?.jobId}/container-logs`, START)
  expect(await output.text()).toContain('REDIS_PASSWORD')
})

test('a finished log streams whole and closes', async () => {
  const done = data.jobs.find((job) => job.status === 'success')
  const text = await answer(data, `/jobs/${done?.id}/logs`, START).text()
  expect(text.trimEnd().endsWith('data: [DONE]')).toBe(true)
})

test('an unknown path is not found', () => {
  expect(answer(data, '/jobs/none', START).status).toBe(404)
  expect(answer(data, '/deploy', START).status).toBe(404)
})
