/**
 * The line of the page: requests that enter at one side, bend to the container that serves them and run out at the other.
 * One drawing, two layouts: `x` runs from left to right, `y` from top to bottom on a phone. The server draws the first
 * frame from the same table the browser moves the requests along, so hydration changes nothing on the screen.
 */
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
  /** Requests on the line, the room between two of them, and how far one runs in a second. */
  readonly count: number
  readonly step: number
  readonly speed: number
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
    count: 30,
    step: 88,
    speed: 250,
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
    speed: 105,
  },
} as const satisfies Record<string, Shape>

export type Layout = keyof typeof SHAPES
export type Place = { readonly x: number; readonly y: number; readonly turn: number }

const SAMPLES = 48

export type Track = Shape & {
  /** Distance from the start to the fork, along one lane, and round the whole loop of requests. */
  readonly toFork: number
  readonly lane: number
  readonly loop: number
  readonly entry: string
  readonly exit: string
  readonly lanes: readonly [string, string]
  readonly at: (distance: number, lane: Lane) => Place
}

const round = (value: number) => Math.round(value * 100) / 100

/** An S from (0, 0) to (run, 1): distance, progress along the axis, progress across it and the slope there. */
function curve(run: number, rise: number) {
  const points: { d: number; along: number; across: number; slope: number }[] = []
  let d = 0
  for (let i = 0; i <= SAMPLES; i++) {
    const t = i / SAMPLES
    const u = 1 - t
    const along = run * (1.5 * u * u * t + 1.5 * u * t * t + t * t * t)
    const across = 3 * u * t * t + t * t * t
    const before = points.at(-1)
    if (before !== undefined) d += Math.hypot(along - before.along, (across - before.across) * rise)
    const slope = Math.atan2(6 * u * t * rise, run * (1.5 * u * u + 1.5 * t * t))
    points.push({ d, along, across, slope })
  }
  return { length: d, points }
}

function track(shape: Shape): Track {
  const bend = curve(shape.level - shape.fork, shape.spread)
  const flat = shape.leave - shape.level
  const lane = 2 * bend.length + flat
  const toFork = shape.fork - shape.start
  const sign = (which: Lane) => (which === 0 ? -1 : 1)

  const place = (along: number, across: number, slope: number): Place =>
    shape.axis === 'x'
      ? { x: round(along), y: round(across), turn: round((slope * 180) / Math.PI) }
      : { x: round(across), y: round(along), turn: round(90 - (slope * 180) / Math.PI) }

  const onBend = (d: number) => {
    const next = Math.max(
      1,
      bend.points.findIndex((point) => point.d >= d),
    )
    const b = bend.points[next]!
    const a = bend.points[next - 1]!
    const share = (d - a.d) / (b.d - a.d)
    const mix = (from: number, to: number) => from + (to - from) * share
    return {
      along: mix(a.along, b.along),
      across: mix(a.across, b.across),
      slope: mix(a.slope, b.slope),
    }
  }

  const at = (distance: number, which: Lane): Place => {
    const side = sign(which)
    const d = distance - toFork
    if (d <= 0) return place(shape.start + distance, shape.mid, 0)
    if (d >= lane) return place(shape.join + d - lane, shape.mid, 0)
    if (d < bend.length) {
      const p = onBend(d)
      return place(shape.fork + p.along, shape.mid + side * shape.spread * p.across, side * p.slope)
    }
    if (d <= bend.length + flat) {
      return place(shape.level + d - bend.length, shape.mid + side * shape.spread, 0)
    }
    const p = onBend(lane - d)
    return place(shape.join - p.along, shape.mid + side * shape.spread * p.across, -side * p.slope)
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
    entry: `M${point(shape.axis === 'x' ? -2400 : shape.start, shape.mid)}L${point(shape.fork, shape.mid)}`,
    exit: `M${point(shape.join, shape.mid)}L${point(far, shape.mid)}`,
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

/** Where request `index` is before anything moved. */
export function startOf(at: Track, index: number): number {
  return (index + 0.4 + UNEVEN[index % UNEVEN.length]!) * at.step
}
