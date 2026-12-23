import { randomBytes } from 'node:crypto'
import { beforeAll, describe, expect, it } from 'bun:test'
import {
  pushHeaders,
  APP_NAME,
  BASE_URL,
  HELLO_IMAGE,
  OTLP_SINK_URL,
  pollJobUntilDone,
  REGISTRY_HOST,
  PUSH_TOKEN,
  ROLLHOOK_SECRET,
} from '../setup/fixtures.ts'

interface SinkSpan {
  traceId: string
  spanId: string
  parentSpanId: string
  name: string
  status: { code?: number | string }
  attributes: Record<string, string>
}
interface SinkLog {
  traceId: string
  body: string
  severityNumber: number
  attributes: Record<string, string>
}

async function sink<T>(path: string): Promise<T> {
  const res = await fetch(`${OTLP_SINK_URL}${path}`)
  return (await res.json()) as T
}

// The exporters batch: poll the sink until the check holds.
async function until<T>(read: () => Promise<T>, ok: (v: T) => boolean, what: string): Promise<T> {
  const deadline = Date.now() + 30_000
  let last: T | undefined
  while (Date.now() < deadline) {
    last = await read()
    if (ok(last)) return last
    await new Promise((resolve) => setTimeout(resolve, 300))
  }
  throw new Error(
    `${what}: the sink never held it. Last read: ${JSON.stringify(last)?.slice(0, 2000)}`,
  )
}

const IMAGE_V1 = `${REGISTRY_HOST}/${HELLO_IMAGE}:v1`
const traceId = randomBytes(16).toString('hex')
const callerSpanId = randomBytes(8).toString('hex')
let jobId: string
let spans: SinkSpan[]

beforeAll(async () => {
  const res = await fetch(`${BASE_URL}/deploy`, {
    method: 'POST',
    headers: { ...pushHeaders(), traceparent: `00-${traceId}-${callerSpanId}-01` },
    body: JSON.stringify({ image_tag: IMAGE_V1 }),
  })
  expect(res.status).toBe(200)
  jobId = ((await res.json()) as { job_id: string }).job_id
  expect((await pollJobUntilDone(jobId)).status).toBe('success')
  spans = await until(
    async () => (await sink<SinkSpan[]>('/spans')).filter((s) => s.traceId === traceId),
    (all) =>
      all.some((s) => s.name === 'POST /deploy') &&
      all.some((s) => s.name === `deploy ${APP_NAME}`) &&
      all.some((s) => s.name === 'prune'),
    'the deploy trace',
  )
})

describe('telemetry', () => {
  it('one trace holds the request, the deploy and the rollout', () => {
    const byName = (name: string): SinkSpan => {
      const found = spans.filter((s) => s.name === name)
      expect(found, `span "${name}" in ${spans.map((s) => s.name).join(', ')}`).toHaveLength(1)
      return found[0]!
    }
    const request = byName('POST /deploy')
    const deploy = byName(`deploy ${APP_NAME}`)
    const rollout = byName('rollout')
    expect(request.parentSpanId).toBe(callerSpanId)
    expect(deploy.parentSpanId).toBe(request.spanId)
    for (const step of ['discover', 'validate', 'image', 'rollout', 'prune'])
      expect(byName(step).parentSpanId).toBe(deploy.spanId)
    for (const inner of ['scale up', 'drain'])
      expect(byName(inner).parentSpanId).toBe(rollout.spanId)
    expect(spans.filter((s) => s.name === 'wait healthy').length).toBeGreaterThan(0)
    for (const s of spans.filter((s) => s.name === 'wait healthy'))
      expect(s.parentSpanId).toBe(rollout.spanId)
    expect(deploy.attributes['deploy.status']).toBe('success')
  })

  it('GET /jobs/:id returns the trace id', async () => {
    const res = await fetch(`${BASE_URL}/jobs/${jobId}`, { headers: pushHeaders() })
    expect(((await res.json()) as { trace_id?: string }).trace_id).toBe(traceId)
  })

  it('health probes get no span and no secret is exported', async () => {
    await fetch(`${BASE_URL}/health`)
    await fetch(`${BASE_URL}/ready`)
    const all = await sink<SinkSpan[]>('/spans')
    expect(all.some((s) => s.name.includes('/health') || s.name.includes('/ready'))).toBe(false)
    expect(JSON.stringify(all)).not.toContain(ROLLHOOK_SECRET)
    expect(JSON.stringify(all)).not.toContain(PUSH_TOKEN)
  })

  it('a push is one span with the load as its child, and no span per blob', async () => {
    const all = await sink<SinkSpan[]>('/spans')
    const push = all.find((s) => s.name === `push ${HELLO_IMAGE}:v1`)
    expect(push, 'the push of v1 that setup made').toBeDefined()
    const load = all.find((s) => s.name === 'load image' && s.parentSpanId === push!.spanId)
    expect(load).toBeDefined()
    expect(load!.traceId).toBe(push!.traceId)
    expect(all.some((s) => s.name.includes('blobs'))).toBe(false)
  })

  it('the deploy log record and the four metrics arrive', async () => {
    const logs = await until(
      () => sink<SinkLog[]>('/logs'),
      (all) => all.some((l) => l.traceId === traceId),
      'the deploy log record',
    )
    const record = logs.find(
      (l) => l.traceId === traceId && l.body === `Deploy: ${APP_NAME} ${IMAGE_V1}`,
    )
    expect(record).toBeDefined()
    expect(record!.attributes['deploy.job_id']).toBe(jobId)
    expect(record!.attributes['deploy.status']).toBe('success')

    const names = await until(
      () => sink<string[]>('/metrics'),
      (all) =>
        [
          'rollhook.deploy.duration',
          'rollhook.image.load.duration',
          'rollhook.push.bytes',
          'rollhook.queue.depth',
        ].every((n) => all.includes(n)),
      'the four metrics',
    )
    expect(names).toContain('rollhook.deploy.duration')
  })
})
