// A constant-rate load on one URL that records every answer: zero-downtime.test.ts and bench/compose-gap.ts.

export interface Answer {
  // Milliseconds (performance.now) at which the request was sent.
  sentAt: number
  // The `version` of a 2xx answer; unset when the request failed.
  version?: string
  // What failed: `HTTP <status>` or the fetch error.
  error?: string
}

const REQUEST_TIMEOUT_MS = 5_000

async function probe(url: string): Promise<Omit<Answer, 'sentAt'>> {
  try {
    const res = await fetch(url, { signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS) })
    if (!res.ok) {
      await res.body?.cancel()
      return { error: `HTTP ${res.status}` }
    }
    return { version: ((await res.json()) as { version: string }).version }
  } catch (err) {
    return { error: err instanceof Error ? err.message : String(err) }
  }
}

// Sends one request every intervalMs until stop(), whether or not the earlier ones have answered: a timer that fires
// late sends what is due, so the rate holds. stop() waits for the requests still in flight.
export function startPoller(url: string, intervalMs: number, record: (answer: Answer) => void) {
  const inFlight = new Set<Promise<void>>()
  const started = performance.now()
  let sent = 0
  const send = () => {
    const sentAt = performance.now()
    const p = probe(url).then((answer) => record({ sentAt, ...answer }))
    inFlight.add(p)
    void p.finally(() => inFlight.delete(p))
  }
  const timer = setInterval(() => {
    const due = Math.floor((performance.now() - started) / intervalMs)
    for (; sent < due; sent++) send()
  }, intervalMs)
  return {
    async stop() {
      clearInterval(timer)
      await Promise.all(inFlight)
    },
  }
}
