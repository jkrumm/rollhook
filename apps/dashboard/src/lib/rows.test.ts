import { expect, test } from 'bun:test'
import { jobVerdict, serviceVerdict, tagOf } from './rows'

test('a job status maps to a verdict', () => {
  expect(jobVerdict({ status: 'success', trigger: 'deploy' })).toEqual({
    tone: 'good',
    label: 'Live',
  })
  expect(jobVerdict({ status: 'success', trigger: 'rollback' })).toEqual({
    tone: 'good',
    label: 'Rolled back',
  })
  expect(jobVerdict({ status: 'failed', trigger: 'deploy' })).toEqual({
    tone: 'bad',
    label: 'Failed',
  })
  expect(jobVerdict({ status: 'running', trigger: 'deploy' }).tone).toBe('info')
  expect(jobVerdict({ status: 'queued', trigger: 'deploy' }).tone).toBe('neutral')
})

test('a service state maps to a verdict, a failed last deploy turns a running one to warn', () => {
  const replica = { id: 'a', health: 'healthy' } as const
  const base = { replicas: [replica], last_job: undefined }
  expect(serviceVerdict({ ...base, state: 'running' })).toEqual({ tone: 'good', label: 'Running' })
  expect(serviceVerdict({ ...base, state: 'starting' }).tone).toBe('info')
  expect(serviceVerdict({ ...base, state: 'unhealthy' }).tone).toBe('bad')
  expect(serviceVerdict({ replicas: [], last_job: undefined, state: 'not_deployed' })).toEqual({
    tone: 'neutral',
    label: 'Not deployed',
  })
  expect(serviceVerdict({ replicas: null, last_job: undefined, state: 'stopped' }).tone).toBe(
    'neutral',
  )
  expect(serviceVerdict({ ...base, state: 'running', replicas: [replica, replica] }).label).toBe(
    'Running, 2 replicas',
  )
  const failed = { id: 'j', image_tag: 'x', status: 'failed' } as const
  expect(serviceVerdict({ ...base, state: 'running', last_job: failed }).tone).toBe('warn')
  expect(serviceVerdict({ ...base, state: 'unhealthy', last_job: failed }).tone).toBe('bad')
})

test('tagOf reads the tag of an image reference', () => {
  expect(tagOf('ghcr.io/acme/api:b7710fe')).toBe('b7710fe')
  expect(tagOf('localhost:5000/api:1.2.3')).toBe('1.2.3')
  expect(tagOf('ghcr.io/acme/api@sha256:abc')).toBe('')
  expect(tagOf('api')).toBe('')
})
