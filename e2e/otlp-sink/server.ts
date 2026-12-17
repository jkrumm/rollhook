/**
 * OTLP sink for E2E tests: a collector that keeps what RollHook sends.
 *
 *   POST /v1/traces | /v1/metrics | /v1/logs   OTLP/HTTP with JSON bodies (RollHook runs with
 *                                              OTEL_EXPORTER_OTLP_PROTOCOL=http/json)
 *   GET  /spans                                every span received, flattened
 *   GET  /logs                                 every log record received, flattened
 *   GET  /metrics                              the names of the metrics received
 *
 * RollHook reaches it as http://otlp-sink:8080 inside the stack's network.
 */
import process from 'node:process'

const PORT = Number.parseInt(process.env.PORT ?? '8080')

type AnyValue = {
  stringValue?: string
  intValue?: string | number
  boolValue?: boolean
  doubleValue?: number
}
type KeyValue = { key: string; value: AnyValue }

interface Span {
  traceId: string
  spanId: string
  parentSpanId: string
  name: string
  status: { code?: number | string; message?: string }
  attributes: Record<string, string>
}
interface LogRecord {
  traceId: string
  spanId: string
  body: string
  severityNumber: number
  attributes: Record<string, string>
}

const spans: Span[] = []
const logs: LogRecord[] = []
const metrics = new Set<string>()

function attrs(list: KeyValue[] | undefined): Record<string, string> {
  const out: Record<string, string> = {}
  for (const { key, value } of list ?? []) {
    out[key] = String(
      value.stringValue ?? value.intValue ?? value.boolValue ?? value.doubleValue ?? '',
    )
  }
  return out
}

// OTLP/JSON writes ids as hex; a protojson encoder writes the bytes as base64. Either way the test sees hex.
function hex(id: string | undefined, hexLength: number): string {
  if (!id) return ''
  if (new RegExp(`^[0-9a-f]{${hexLength}}$`).test(id)) return id
  return Buffer.from(id, 'base64').toString('hex')
}

interface OtlpBody {
  resourceSpans?: { scopeSpans?: { spans?: RawSpan[] }[] }[]
  resourceLogs?: { scopeLogs?: { logRecords?: RawLog[] }[] }[]
  resourceMetrics?: { scopeMetrics?: { metrics?: { name: string }[] }[] }[]
}
interface RawSpan {
  traceId?: string
  spanId?: string
  parentSpanId?: string
  name: string
  status?: { code?: number | string; message?: string }
  attributes?: KeyValue[]
}
interface RawLog {
  traceId?: string
  spanId?: string
  body?: AnyValue
  severityNumber?: number
  attributes?: KeyValue[]
}

function collect(path: string, body: OtlpBody): void {
  if (path === '/v1/traces') {
    for (const rs of body.resourceSpans ?? [])
      for (const ss of rs.scopeSpans ?? [])
        for (const s of ss.spans ?? [])
          spans.push({
            traceId: hex(s.traceId, 32),
            spanId: hex(s.spanId, 16),
            parentSpanId: hex(s.parentSpanId, 16),
            name: s.name,
            status: s.status ?? {},
            attributes: attrs(s.attributes),
          })
  } else if (path === '/v1/logs') {
    for (const rl of body.resourceLogs ?? [])
      for (const sl of rl.scopeLogs ?? [])
        for (const r of sl.logRecords ?? [])
          logs.push({
            traceId: hex(r.traceId, 32),
            spanId: hex(r.spanId, 16),
            body: r.body?.stringValue ?? '',
            severityNumber: r.severityNumber ?? 0,
            attributes: attrs(r.attributes),
          })
  } else if (path === '/v1/metrics') {
    for (const rm of body.resourceMetrics ?? [])
      for (const sm of rm.scopeMetrics ?? []) for (const m of sm.metrics ?? []) metrics.add(m.name)
  }
}

Bun.serve({
  port: PORT,
  async fetch(req) {
    const { pathname } = new URL(req.url)
    if (req.method === 'POST' && pathname.startsWith('/v1/')) {
      collect(pathname, (await req.json()) as OtlpBody)
      return Response.json({})
    }
    if (pathname === '/spans') return Response.json(spans)
    if (pathname === '/logs') return Response.json(logs)
    if (pathname === '/metrics') return Response.json([...metrics])
    if (pathname === '/health') return Response.json({ status: 'ok' })
    return new Response('not found', { status: 404 })
  },
})
console.log(`otlp sink listening on ${PORT}`)
