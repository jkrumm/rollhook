/**
 * The line of the page: requests that enter at one side, bend to the container that serves them and run out at the other.
 * One drawing, two layouts: `x` runs from left to right, `y` from top to bottom on a phone. The server draws the first
 * frame from the same table the browser moves the requests along, so hydration changes nothing on the screen.
 */
import { TAIL } from './light'

export type Lane = 0 | 1

type Shape = {
  readonly axis: 'x' | 'y'
  readonly width: number
  readonly height: number
  /** Across the axis: the line's rest position, and how far a lane lies from it. */
  readonly mid: number
  readonly spread: number
  /** Along the axis: where the line starts, forks, is level in its lane, leaves it and is one line again. */
  readonly start: number
  readonly fork: number
  readonly level: number
  readonly leave: number
  readonly join: number
  /** Requests on the line, the room between two, how far one runs in a second, and the longest tail. */
  readonly count: number
  readonly step: number
  readonly speed: number
  readonly tail: number
}

const SHAPES = {
  wide: {
    axis: 'x',
    width: 1232,
    height: 392,
    mid: 196,
    spread: 102,
    start: -704,
    fork: 272,
    level: 424,
    leave: 808,
    join: 960,
    count: 28,
    step: 96,
    speed: 190,
    tail: 104,
  },
  tall: {
    axis: 'y',
    width: 358,
    height: 432,
    mid: 179,
    spread: 25,
    start: -28,
    fork: 44,
    level: 96,
    leave: 300,
    join: 352,
    count: 9,
    step: 56,
    speed: 84,
    tail: 52,
  },
} as const satisfies Record<string, Shape>

export type Layout = keyof typeof SHAPES
export type Place = { readonly x: number; readonly y: number }

const SAMPLES = 48

export type Track = Shape & {
  /** Distance from the start to the fork, along one lane, and round the whole loop of requests. */
  readonly toFork: number
  readonly lane: number
  readonly loop: number
  /** Distance from the fork to where a lane meets its container, and to where it leaves it. */
  readonly edges: readonly [number, number]
  /** The far end of the line, along the axis. */
  readonly far: number
  readonly lanes: readonly [string, string]
  readonly at: (distance: number, lane: Lane) => Place
}

const round = (value: number) => Math.round(value * 100) / 100

/** An S from (0, 0) to (run, 1): distance, progress along the axis and progress across it. */
function curve(run: number, rise: number) {
  const points: { d: number; along: number; across: number }[] = []
  let d = 0
  for (let i = 0; i <= SAMPLES; i++) {
    const t = i / SAMPLES
    const u = 1 - t
    const along = run * (1.5 * u * u * t + 1.5 * u * t * t + t * t * t)
    const across = 3 * u * t * t + t * t * t
    const before = points.at(-1)
    if (before !== undefined) d += Math.hypot(along - before.along, (across - before.across) * rise)
    points.push({ d, along, across })
  }
  return { length: d, points }
}

function track(shape: Shape): Track {
  const bend = curve(shape.level - shape.fork, shape.spread)
  const flat = shape.leave - shape.level
  const lane = 2 * bend.length + flat
  const toFork = shape.fork - shape.start
  const sign = (which: Lane) => (which === 0 ? -1 : 1)

  const place = (along: number, across: number): Place =>
    shape.axis === 'x'
      ? { x: round(along), y: round(across) }
      : { x: round(across), y: round(along) }

  const onBend = (d: number) => {
    const next = Math.max(
      1,
      bend.points.findIndex((point) => point.d >= d),
    )
    const b = bend.points[next]!
    const a = bend.points[next - 1]!
    const share = (d - a.d) / (b.d - a.d)
    const mix = (from: number, to: number) => from + (to - from) * share
    return { along: mix(a.along, b.along), across: mix(a.across, b.across) }
  }

  const at = (distance: number, which: Lane): Place => {
    const side = sign(which)
    const d = distance - toFork
    if (d <= 0) return place(shape.start + distance, shape.mid)
    if (d >= lane) return place(shape.join + d - lane, shape.mid)
    if (d < bend.length) {
      const p = onBend(d)
      return place(shape.fork + p.along, shape.mid + side * shape.spread * p.across)
    }
    if (d <= bend.length + flat) {
      return place(shape.level + d - bend.length, shape.mid + side * shape.spread)
    }
    const p = onBend(lane - d)
    return place(shape.join - p.along, shape.mid + side * shape.spread * p.across)
  }

  const point = (along: number, across: number) =>
    shape.axis === 'x' ? `${along} ${across}` : `${across} ${along}`
  const path = (which: Lane) => {
    const out = shape.mid + sign(which) * shape.spread
    const a = (shape.fork + shape.level) / 2
    const b = (shape.leave + shape.join) / 2
    return [
      `M${point(shape.fork, shape.mid)}`,
      `C${point(a, shape.mid)} ${point(a, out)} ${point(shape.level, out)}`,
      `L${point(shape.leave, out)}`,
      `C${point(b, out)} ${point(b, shape.mid)} ${point(shape.join, shape.mid)}`,
    ].join('')
  }
  const far = shape.axis === 'x' ? 2400 : shape.height + 28

  return {
    ...shape,
    toFork,
    lane,
    loop: shape.count * shape.step,
    edges: [bend.length, bend.length + flat],
    far,
    lanes: [path(0), path(1)],
    at,
  }
}

export const TRACKS: Readonly<Record<Layout, Track>> = {
  wide: track(SHAPES.wide),
  tall: track(SHAPES.tall),
}

/** Requests come unevenly: how far each is off its even place, in steps. */
const UNEVEN = [0, 0.24, -0.18, 0.3, 0.05, -0.27, 0.16, -0.08, 0.29, -0.22, 0.11]
/** Spreads the numbers of the requests over 0 to 1, so that neighbors differ. */
const spreadOf = (index: number, by: number) => (index * by) % 1

/** Where request `index` is after the line has moved by `travelled`: each runs at its own pace. */
export function placeOf(at: Track, index: number, travelled: number): number {
  const start = (index + 0.4 + UNEVEN[index % UNEVEN.length]!) * at.step
  return (start + travelled * (0.86 + 0.28 * spreadOf(index, 0.618))) % at.loop
}

export const lengthOf = (at: Track, index: number) =>
  at.tail * (0.35 + 0.65 * spreadOf(index, 0.382))

/** A lane's line reaches from `from` to `to`, counted from the fork. */
export type Lit = { readonly from: number; readonly to: number }
type Light = { readonly at: number; readonly lane: Lane | null }

const STEPS = TAIL.length
/** How far the line runs before its start: past the edge of the widest screen. */
const FAR_BEFORE = 1700
/** How finely a bend is drawn. */
const BEND_STEP = 5
const SEAM = 4
const clamp = (value: number) => Math.min(1, Math.max(0, value))

/**
 * The channel as one path, so that its light does not add up where the lanes part: the way in and out, and of each lane what
 * is lit.
 */
export function wayOf(at: Track, lit: readonly [Lit, Lit]): string {
  const line = (distances: readonly number[], lane: Lane) => {
    const points = distances.map((d) => at.at(at.toFork + d, lane))
    return `M${points.map(({ x, y }) => `${x} ${y}`).join('L')}`
  }
  const lanes = lit.map(({ from, to }, lane) => {
    if (to <= from) return ''
    // A whole lane reaches into the straight line on both sides: two ends that only touch show a seam.
    const first = from === 0 ? -SEAM : from
    const last = to === at.lane ? to + SEAM : to
    const steps = Math.ceil((last - first) / BEND_STEP)
    const [enters, leaves] = at.edges
    const distances = Array.from(
      { length: steps + 1 },
      (_, i) => first + ((last - first) * i) / steps,
    )
    return line(
      distances.filter((d, i) => i === 0 || i === steps || d <= enters || d >= leaves),
      lane as Lane,
    )
  })
  const before = line([-FAR_BEFORE - at.toFork, 0], 0)
  return [before, ...lanes, line([at.lane, at.lane + at.far - at.join], 0)].join('')
}

/**
 * One frame of the lights as path data: a stroke per share of the tails, the heads as points, and how much light falls on the
 * two edges of each lane's container. All requests share a path, so a frame costs a handful of attributes.
 */
export function pictureOf(at: Track, lights: readonly Light[], lit: readonly [Lit, Lit]) {
  const tails = TAIL.map(() => '')
  let heads = ''
  const edges = lit.map(({ from, to }) =>
    at.edges.map((edge) => 0.35 * clamp((to - edge) / 40) * clamp((edge - from) / 40)),
  )
  lights.forEach(({ at: head, lane }, i) => {
    const length = lengthOf(at, i)
    const points = Array.from({ length: STEPS + 1 }, (_, step) => {
      const { x, y } = at.at(head - (length * step) / STEPS, lane ?? 0)
      return `${x} ${y}`
    })
    heads += `M${points[0]}h0`
    TAIL.forEach((_, part) => {
      tails[part] += `M${points.slice(0, STEPS + 1 - part).join('L')}`
    })
    if (lane === null) return
    at.edges.forEach((edge, side) => {
      const past = head - at.toFork - edge
      edges[lane]![side]! += Math.exp(-((past / (past < 0 ? length / 3 : length)) ** 2))
    })
  })
  return { tails, heads, edges: edges.flat().map((light) => round(clamp(light))) }
}
