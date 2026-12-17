/**
 * OTLP sink for E2E tests: a collector that keeps what RollHook sends.
 *
 *   POST /v1/traces | /v1/metrics | /v1/logs   OTLP/HTTP. Traces arrive as JSON (RollHook runs with
 *                                              OTEL_EXPORTER_OTLP_PROTOCOL=http/json); the Go metric and log
 *                                              exporters send protobuf whatever it says, so a small wire
 *                                              reader below takes those two.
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

// The Go exporter writes ids as upper-case hex; the tests compare lower-case.
function hex(id: string | undefined, hexLength: number): string {
  if (!id) return ''
  if (new RegExp(`^[0-9a-fA-F]{${hexLength}}$`).test(id)) return id.toLowerCase()
  return Buffer.from(id, 'base64').toString('hex')
}

// --- a protobuf wire reader: just enough for OTLP logs and metrics ---
type Wire = { field: number; value: number | Uint8Array }

function readFields(buf: Uint8Array): Wire[] {
  const out: Wire[] = []
  let i = 0
  const varint = (): number => {
    let result = 0
    let shift = 0
    for (;;) {
      const byte = buf[i++]!
      result += (byte & 0x7f) * 2 ** shift
      if ((byte & 0x80) === 0) return result
      shift += 7
    }
  }
  while (i < buf.length) {
    const tag = varint()
    const field = Math.floor(tag / 8)
    switch (tag & 7) {
      case 0:
        out.push({ field, value: varint() })
        break
      case 1:
        out.push({ field, value: buf.subarray(i, i + 8) })
        i += 8
        break
      case 2: {
        const len = varint()
        out.push({ field, value: buf.subarray(i, i + len) })
        i += len
        break
      }
      case 5:
        out.push({ field, value: buf.subarray(i, i + 4) })
        i += 4
        break
      default:
        throw new Error('unsupported protobuf wire type')
    }
  }
  return out
}

const bytesOf = (buf: Uint8Array, field: number): Uint8Array[] =>
  readFields(buf)
    .filter((f) => f.field === field && typeof f.value !== 'number')
    .map((f) => f.value as Uint8Array)
const text = (b: Uint8Array | undefined): string => (b ? new TextDecoder().decode(b) : '')

function protobufLogs(buf: Uint8Array): void {
  for (const rl of bytesOf(buf, 1))
    for (const sl of bytesOf(rl, 2))
      for (const rec of bytesOf(sl, 2)) {
        const attributes: Record<string, string> = {}
        for (const kv of bytesOf(rec, 6)) {
          const value = bytesOf(kv, 2)[0]
          attributes[text(bytesOf(kv, 1)[0])] = value ? text(bytesOf(value, 1)[0]) : ''
        }
        const severity = readFields(rec).find((f) => f.field === 2)?.value
        const body = bytesOf(rec, 5)[0]
        logs.push({
          traceId: Buffer.from(bytesOf(rec, 9)[0] ?? []).toString('hex'),
          spanId: Buffer.from(bytesOf(rec, 10)[0] ?? []).toString('hex'),
          body: body ? text(bytesOf(body, 1)[0]) : '',
          severityNumber: typeof severity === 'number' ? severity : 0,
          attributes,
        })
      }
}

function protobufMetrics(buf: Uint8Array): void {
  for (const rm of bytesOf(buf, 1))
    for (const sm of bytesOf(rm, 2))
      for (const m of bytesOf(sm, 2)) metrics.add(text(bytesOf(m, 1)[0]))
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
      if (req.headers.get('content-type')?.includes('json')) {
        collect(pathname, (await req.json()) as OtlpBody)
        return Response.json({})
      }
      const body = new Uint8Array(await req.arrayBuffer())
      if (pathname === '/v1/logs') protobufLogs(body)
      else if (pathname === '/v1/metrics') protobufMetrics(body)
      // An empty body is the empty protobuf message: a complete success answer.
      return new Response(null, {
        status: 200,
        headers: { 'content-type': 'application/x-protobuf' },
      })
    }
    if (pathname === '/spans') return Response.json(spans)
    if (pathname === '/logs') return Response.json(logs)
    if (pathname === '/metrics') return Response.json([...metrics])
    if (pathname === '/health') return Response.json({ status: 'ok' })
    return new Response('not found', { status: 404 })
  },
})
console.log(`otlp sink listening on ${PORT}`)
