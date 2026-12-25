import { expect, test } from 'bun:test'
import { job, service } from './fixtures'
import {
  byActivity,
  cliName,
  faultOf,
  faultsOf,
  headline,
  logsCommand,
  replicasText,
  rollbackCommand,
  serviceVerdict,
  stillServes,
} from './services'

const failed = {
  id: 'f',
  image_tag: 'example.com/web:v2',
  status: 'failed',
  failure: { kind: 'unhealthy', hint: 'Read its output.' },
} as const
const failedJob = job({
  id: 'f',
  status: 'failed',
  image_tag: 'example.com/web:v2',
  failure: {
    kind: 'unhealthy',
    hint: 'Read its output.',
    message: 'rolling deploy failed: container c2 became unhealthy',
  },
})

test('a service state maps to a verdict, a deploy that runs or failed speaks before it', () => {
  expect(serviceVerdict(service({}))).toEqual({ tone: 'good', label: 'Healthy' })
  expect(serviceVerdict(service({ state: 'unhealthy' })).tone).toBe('bad')
  expect(serviceVerdict(service({ state: 'not_deployed' })).tone).toBe('neutral')
  expect(serviceVerdict(service({ last_job: failed })).label).toBe('Deploy failed')
  expect(serviceVerdict(service({ last_job: failed, state: 'unhealthy' })).label).toBe('Unhealthy')
  const running = { ...failed, status: 'running' } as const
  expect(serviceVerdict(service({ last_job: running, state: 'starting' })).label).toBe('Deploying')
})

test('what is not fine follows rollhook doctor, a service waiting for its first deploy is no fault', () => {
  expect(faultOf(service({}))).toBeUndefined()
  expect(faultOf(service({ state: 'starting' }))).toBeUndefined()
  expect(faultOf(service({ state: 'not_deployed' }))).toBeUndefined()
  expect(faultOf(service({ state: 'stopped' }))).toBe('stopped')
  expect(faultOf(service({ state: 'unhealthy', last_job: failed }))).toBe('deploy_failed')
})

test('a fault names its reason, what still serves and the next command', () => {
  expect(faultsOf([service({ last_job: failed })], [failedJob])).toEqual([
    {
      key: 'shop/web',
      name: 'web',
      why: 'Container c2 became unhealthy. Version v1 still serves.',
      command: 'rollhook why web',
      jobId: 'f',
    },
  ])
  const replicas = [
    { id: 'a', health: 'healthy' },
    { id: 'b', health: 'unhealthy' },
  ] as const
  expect(faultsOf([service({ state: 'unhealthy', replicas: [...replicas] })], [])[0]).toMatchObject(
    {
      why: '1 of 2 containers fail the healthcheck.',
      command: 'rollhook logs --service web',
    },
  )
})

test('the old version still serves unless it is the failed one or has no healthy replica', () => {
  expect(stillServes(service({ last_job: failed }))).toBe('Version v1 still serves.')
  expect(stillServes(service({ last_job: failed, version: 'v2' }))).toBeUndefined()
  expect(stillServes(service({ last_job: failed, replicas: null }))).toBeUndefined()
})

test('a newest deploy that found no service is a fault of its own', () => {
  const stray = job({ id: 'abcdef0123', app: 'blog', service: undefined, status: 'failed' })
  expect(faultsOf([service({})], [stray])).toMatchObject([
    { name: 'blog', command: 'rollhook logs abcdef01' },
  ])
  expect(faultsOf([service({})], [job({}), stray])).toEqual([])
})

test('the headline answers whether production is fine', () => {
  const down = service({ service: 'api', state: 'stopped', replicas: null })
  expect(headline([service({}), service({ service: 'api' })], [])).toBe('All 2 services healthy')
  expect(headline([service({})], [])).toBe('1 service healthy')
  const broken = service({ last_job: failed })
  expect(headline([broken], faultsOf([broken], [failedJob]))).toBe(
    '1 service healthy, the last deploy of web failed',
  )
  expect(headline([service({}), down], faultsOf([service({}), down], []))).toBe(
    '1 of 2 services healthy, look at api',
  )
  const replicas = [
    { id: 'a', health: 'healthy' },
    { id: 'b', health: 'unhealthy' },
  ] as const
  const half = service({ service: 'api', state: 'unhealthy', replicas: [...replicas] })
  expect(headline([service({}), half], faultsOf([service({}), half], []))).toBe(
    '1 of 2 services healthy, look at api',
  )
  const rollout = service({
    state: 'starting',
    replicas: [
      { id: 'a', health: 'healthy' },
      { id: 'b', health: 'starting' },
    ],
  })
  expect(headline([rollout], [])).toBe('1 service healthy')
  expect(headline([], [])).toBe('Nothing runs yet')
})

test('the CLI name and the rollback carry the project once two share the service name', () => {
  const web = service({ rollback_to: ['v0'] })
  const twin = service({ project: 'blog' })
  expect(cliName(web, [web])).toBe('web')
  expect(cliName(web, [web, twin])).toBe('shop/web')
  expect(rollbackCommand(web, [web])).toBe('rollhook rollback web --to v0 --wait')
  expect(rollbackCommand(web, [web, twin])).toBe(
    'rollhook rollback web --project shop --to v0 --wait',
  )
  expect(rollbackCommand(twin, [web, twin])).toBeUndefined()
})

test('a deploy without a service is named by the start of its id', () => {
  expect(logsCommand({ id: 'abcdef0123' })).toBe('rollhook logs abcdef01')
})

test('the newest deploy comes first, a running one before all', () => {
  const at = (name: string, finished_at?: string) =>
    service({
      service: name,
      last_job: {
        id: name,
        image_tag: 'x:v',
        status: finished_at ? 'success' : 'running',
        finished_at,
      },
    })
  const order = byActivity([
    service({ service: 'never' }),
    at('old', '2026-12-20T00:00:00Z'),
    at('new', '2026-12-21T00:00:00Z'),
    at('now'),
  ])
  expect(order.map((s) => s.service)).toEqual(['now', 'new', 'old', 'never'])
})

test('replicas read as a count, or as how many are ready', () => {
  expect(replicasText(service({}))).toBe('1 replica')
  expect(replicasText(service({ replicas: null }))).toBe('no replica')
  const replicas = service({
    replicas: [
      { id: 'a', health: 'none' },
      { id: 'b', health: 'starting' },
    ],
  })
  expect(replicasText(replicas)).toBe('1 of 2 ready')
})

test('the headline names the services that wait for their first deploy', () => {
  const waiting = service({ service: 'new', state: 'not_deployed', replicas: [] })
  const up = service({ replicas: [{ id: 'a', health: 'healthy' }] })
  expect(headline([up, waiting], [])).toBe('1 service healthy, 1 not deployed yet')
  const broken = { ...up, last_job: failed }
  expect(headline([broken, waiting], faultsOf([broken, waiting], [failedJob]))).toBe(
    '1 service healthy, the last deploy of web failed, 1 not deployed yet',
  )
})
