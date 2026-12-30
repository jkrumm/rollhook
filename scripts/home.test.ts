import { describe, expect, test } from 'bun:test'
import { readFileSync } from 'node:fs'
import { TRACKS, placeOf } from '../apps/marketing/src/home/geometry'
import {
  OPENING,
  STILL,
  broken,
  good,
  versionAt,
  type Beat,
  type Roll,
} from '../apps/marketing/src/home/roll'

const play = (from: Roll, beats: readonly Beat[]) =>
  beats.reduce((now, beat) => beat.step(now), from)
const READY: Roll = play(OPENING.roll, OPENING.rest)

test('the home page frame waits for a list the dashboard still marks', () => {
  const read = (path: string) => readFileSync(new URL(`../apps/${path}`, import.meta.url), 'utf8')
  const marker = 'data-shot="deploys"'
  expect(read('marketing/src/home/Demo.astro')).toContain(marker)
  expect(read('dashboard/src/components/Dashboard.tsx')).toContain(marker)
})

describe('the demo tells what RollHook does', () => {
  const root = new URL('../internal/jobs', import.meta.url).pathname
  const source = ['executor.go', 'steps/rollout.go', 'steps/pull.go']
    .map((file) => readFileSync(`${root}/${file}`, 'utf8'))
    .join('\n')
  /** The server's log formats: what stands between two verbs has to stand in the demo's line, in order. */
  const formats = [
    ...source.matchAll(
      /"((?:\[(?:queue|discover|validate|image|rollout|executor)\]) (?:[^"\\]|\\.)*)"/g,
    ),
  ].map(([, text]) => text!.split(/%(?:\.\d)?[a-z]/))
  const known = (line: string) =>
    formats.some((parts) => {
      let at = 0
      return parts.every((part, i) => {
        const found = line.indexOf(part, at)
        at = found + part.length
        return i === 0 ? found === 0 : found >= 0
      })
    })

  test('every log line is one the server writes', () => {
    const played = [good({ lane: 1, id: 'old' }, versionAt(2)), broken({ lane: 1 })]
    for (const { text: line } of played.flatMap((beats) => play({ ...READY, log: [] }, beats).log))
      expect([line, known(line)]).toEqual([line, true])
  })

  test('a good version takes over, and the old one serves until the new one is healthy', () => {
    let now = READY
    for (const beat of good({ lane: 1, id: 'old' }, versionAt(2))) {
      now = beat.step(now)
      const fresh = now.lanes[0]
      if (fresh?.state === 'starting' || fresh?.state === 'healthy') expect(now.route).toBe(1)
    }
    expect(now.route).toBe(0)
    expect(now.lanes[0]?.version).toBe(versionAt(2).version)
    expect(now.lanes[1]).toBeNull()
  })

  test('a broken version never gets a request and leaves the old one as it was', () => {
    let now = READY
    for (const beat of broken({ lane: 1 })) {
      now = beat.step(now)
      expect(now.route).toBe(1)
    }
    expect(now.lanes).toEqual(READY.lanes)
  })

  test('the still picture shows the new container serving beside the old one', () => {
    expect(STILL.route).toBe(1)
    expect(STILL.lanes.map((one) => one?.state)).toEqual(['draining', 'serving'])
  })
})

describe('the requests do not repeat within ten seconds', () => {
  for (const [name, track] of Object.entries(TRACKS)) {
    test(name, () => {
      const seconds = (time: number) =>
        Array.from({ length: track.count }, (_, i) => placeOf(track, i, time * track.speed)).sort(
          (a, b) => a - b,
        )
      const first = seconds(0)
      for (let time = 1; time <= 10; time += 0.1) {
        const off = seconds(time).map((place, i) => Math.abs(place - first[i]!))
        expect(Math.max(...off)).toBeGreaterThan(track.step / 2)
      }
    })
  }
})

describe('the line has no gap', () => {
  for (const [name, track] of Object.entries(TRACKS)) {
    test(name, () => {
      for (const lane of [0, 1] as const) {
        let before = track.at(0, lane)
        for (let d = 1; d <= track.loop; d++) {
          const now = track.at(d, lane)
          expect(Math.hypot(now.x - before.x, now.y - before.y)).toBeLessThan(1.1)
          before = now
        }
      }
    })
  }
})
