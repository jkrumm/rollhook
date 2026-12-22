import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'

// Records for the tests: a deploy of web that took 20 s, and the service it left running.
export const job = (over: Partial<Job>): Job => ({
  id: 'job-1',
  app: 'web',
  service: 'web',
  compose_path: '/apps/shop/compose.yml',
  image_tag: 'example.com/web:v1',
  status: 'success',
  trigger: 'deploy',
  created_at: '2026-12-21T11:00:00Z',
  updated_at: '2026-12-21T11:00:20Z',
  ...over,
})

export const service = (over: Partial<Service>): Service => ({
  project: 'shop',
  service: 'web',
  image: 'example.com/web',
  version: 'v1',
  digest: 'sha256:0',
  state: 'running',
  replicas: [{ id: 'c1', health: 'healthy' }],
  rollback_to: [],
  ...over,
})
