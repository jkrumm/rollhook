import { expect, test } from 'bun:test'
import { DURATIONS, LONGEST, MEDIAN } from '../apps/marketing/src/lab/agent/durations'
import {
  duration,
  END,
  finished,
  hostAt,
  paperAt,
  resultBeat,
  STEPS,
} from '../apps/marketing/src/lab/agent/run'
import { PROMPT } from '../apps/marketing/src/lab/agent/words'

/** The paper's box in run.module.css: nine lines. */
const PAPER_LINES = 9

test('the page hands over the prompt of the docs', async () => {
  const docs = await Bun.file(
    new URL('../apps/marketing/src/docs/agents.mdx', import.meta.url),
  ).text()
  expect(docs.replaceAll(/\s+/g, ' ')).toContain(PROMPT)
})

test('every paper fits its box and is whole when its step ends', () => {
  for (const step of STEPS) {
    expect(step.paper.lines.length).toBeLessThanOrEqual(PAPER_LINES)
    for (const line of step.paper.lines) expect(line.at ?? 0).toBeLessThanOrEqual(resultBeat(step))
  }
})

test('the paper before it stays until a command prints', () => {
  const last = STEPS.length - 1
  expect(paperAt({ step: last, beat: 0 })).toEqual(finished(last - 1))
  expect(paperAt(END)).toEqual(END)
})

test('a broken version never serves, and the run ends on the fixed one', () => {
  STEPS.forEach((step, index) => {
    for (let beat = 0; beat <= resultBeat(step); beat += 1) {
      const host = hostAt({ step: index, beat })
      if (host.serves !== undefined) expect(host[host.serves]?.state).toBe('healthy')
      expect(duration({ step: index, beat })).toBeGreaterThan(0)
    }
  })
  expect(hostAt(END)).toMatchObject({ serves: 'b', a: { state: 'stopped' } })
})

test('the figures are those of the 200 deploys', () => {
  const sorted = DURATIONS.toSorted((a, b) => a - b)
  expect(DURATIONS).toHaveLength(200)
  expect([sorted[0], sorted[100], sorted.at(-1)]).toEqual([8, MEDIAN, LONGEST])
})
