import { expect, test } from 'bun:test'
import { jobsOf, jobVerdict, leadJob, liveSince, median, tagOf, usualDuration } from './deploys'
import { job, service } from './fixtures'

test('a job status maps to a verdict', () => {
  expect(jobVerdict({ status: 'success', trigger: 'deploy' })).toEqual({
    tone: 'good',
    label: 'Live',
  })
  expect(jobVerdict({ status: 'success', trigger: 'rollback' }).label).toBe('Rolled back')
  expect(jobVerdict({ status: 'failed', trigger: 'deploy' }).tone).toBe('bad')
  expect(jobVerdict({ status: 'running', trigger: 'deploy' }).tone).toBe('accent')
  expect(jobVerdict({ status: 'queued', trigger: 'deploy' }).tone).toBe('neutral')
})

test('tagOf reads the tag of an image reference', () => {
  expect(tagOf('ghcr.io/acme/api:b7710fe')).toBe('b7710fe')
  expect(tagOf('localhost:5000/api:1.2.3')).toBe('1.2.3')
  expect(tagOf('ghcr.io/acme/api@sha256:abc')).toBe('')
  expect(tagOf('api')).toBe('')
})

test('the deploy that runs leads, else the newest', () => {
  const newest = job({ id: 'new', status: 'queued' })
  const running = job({ id: 'run', status: 'running' })
  expect(leadJob([newest, running])?.id).toBe('run')
  expect(leadJob([job({ id: 'a' }), job({ id: 'b' })])?.id).toBe('a')
  expect(leadJob([])).toBeUndefined()
})

test('median takes the middle, or the mean of the two in the middle', () => {
  expect(median([3, 1, 2])).toBe(2)
  expect(median([1, 2, 3, 10])).toBe(2.5)
  expect(median([])).toBeUndefined()
})

test('the usual duration is the median of the other successful deploys of the same service', () => {
  const mine = job({ id: 'me' })
  const jobs = [
    mine,
    job({ id: 'a', updated_at: '2026-12-21T11:00:10Z' }),
    job({ id: 'b', updated_at: '2026-12-21T11:00:14Z' }),
    job({ id: 'failed', status: 'failed', updated_at: '2026-12-21T11:05:00Z' }),
    job({ id: 'other', service: 'api', updated_at: '2026-12-21T11:05:00Z' }),
  ]
  expect(usualDuration(mine, jobs)).toBe(12_000)
  expect(usualDuration(mine, [mine])).toBeUndefined()
})

test('jobs of a service are told apart from a namesake in another project', () => {
  const namesake = job({ id: 'x', compose_path: '/apps/blog/compose.yml' })
  const jobs = [job({ id: 'a' }), namesake, job({ id: 'b' })]
  const known = service({
    last_job: { id: 'a', image_tag: 'example.com/web:v1', status: 'success' },
  })
  expect(jobsOf(known, jobs).map((j) => j.id)).toEqual(['a', 'b'])
  // Two stacks started from one compose file; a job from before projects were recorded belongs to any.
  const staging = job({ id: 's', project: 'staging' })
  const shop = job({ id: 'p', project: 'shop' })
  expect(jobsOf(known, [job({ id: 'a' }), staging, shop]).map((j) => j.id)).toEqual(['a', 'p'])
  // The newest job is off the list: the image repository decides.
  const other = job({ id: 'c', image_tag: 'example.com/blog-web:v1' })
  expect(jobsOf(service({}), [job({ id: 'a' }), other]).map((j) => j.id)).toEqual(['a'])
})

test('a failed deploy leaves the age of the version before it', () => {
  const last_job = { id: 'f', image_tag: 'x:v2', status: 'failed', finished_at: 'later' } as const
  const older = job({ id: 'o', updated_at: '2026-12-20T11:00:20Z' })
  const mine = [older, job({ id: 'a' }), job({ id: 'f', status: 'failed' })]
  expect(liveSince(service({ last_job }), mine)).toBe('2026-12-21T11:00:20Z')
  expect(liveSince(service({ last_job: { ...last_job, status: 'success' } }), mine)).toBe('later')
  expect(liveSince(service({}), [])).toBeUndefined()
})
