/** The measured deploy gap: `make bench-gap` writes the file, the page only reads it. */
import { createFormat } from 'basalt-ui'
import bench from '../../../../e2e/bench/compose-gap.json'

const f = createFormat({ locale: 'en-GB' })

/** The faster of the two measured boot times: the smaller gap, so the page claims no more than it must. */
export const BOOT = Math.min(...bench.scenarios.map((scenario) => scenario.bootSeconds))
export const RATE = bench.load.requestsPerSecond
export const DAY = f.date(new Date(bench.date), 'long', { timeZone: 'UTC' })
export const RUNS = bench.scenarios[0]!.runs.length

function median(tool: string) {
  const found = bench.scenarios.find(
    (scenario) => scenario.tool === tool && scenario.bootSeconds === BOOT,
  )
  if (!found) throw new Error(`compose-gap.json: no ${tool} run at ${BOOT} s boot`)
  return { failed: f.number(found.median.failed), sent: f.number(found.median.sent) }
}

export const COMPOSE_GAP = median('docker compose up -d')
export const ROLLHOOK_GAP = median('rollhook')
