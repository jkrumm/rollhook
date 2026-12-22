/**
 * The demo's clock. It moves the requests along the line and plays the beats of a deploy. Everything runs on one animation
 * frame loop that stops off screen, so no timer outlives the picture. The figures are counted from the picture: a request is
 * answered when it leaves a container, and failed when it meets a lane with no container that serves.
 */
import { TRACKS, startOf, type Lane, type Layout } from './geometry'
import {
  BROKEN,
  OPENING,
  STILL,
  STILL_REST,
  broken,
  good,
  versionAt,
  type Beat,
  type Roll,
} from './roll'

export const ANSWERED_BEFORE = 240
const REST_MS = 3200
const STILL_DRAIN_MS = 1200
const LONGEST_FRAME_MS = 64
/** The way to a new container opens faster than the requests that take it, so the line never stands half drawn. */
const OPENS = 4
/** A visitor waits for the run before theirs: its steps go by faster, the requests keep their pace. */
const HURRY = 3

export type Kind = 'good' | 'broken'

type Show = {
  readonly roll: (roll: Roll) => void
  readonly tally: (answered: number, failed: number) => void
  readonly queued: (waits: boolean) => void
  /** A run the visitor asked for has ended: which version, and whether it serves. */
  readonly ended: (version: string, serves: boolean) => void
}

type Lit = { on: boolean; from: number; to: number }
type Request = { lane: Lane | null; last: number }

export type Engine = {
  readonly ship: (kind: Kind) => void
  readonly hold: (held: boolean) => void
  readonly stop: () => void
}

export function startEngine(root: HTMLElement, show: Show): Engine {
  const calm = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  let roll: Roll = calm ? STILL : OPENING.roll
  let beats: readonly Beat[] = calm ? [] : OPENING.rest
  let after: readonly Beat[] = calm ? STILL_REST : []
  let nextVersion = 2
  let turn: Kind = 'broken'
  let run: { version: string; serves: boolean } | null = null
  let queued: Kind | null = null
  let alone = !calm
  let reached = false
  let held = false
  let visible = false
  let waited = 0
  let travelled = 0
  let frame = 0
  let before = 0
  let answered = ANSWERED_BEFORE
  let failed = 0
  let layout: Layout = 'wide'
  let marks: SVGElement[] = []
  let paths: SVGElement[][] = [[], []]
  let requests: Request[] = []
  let lit: [Lit, Lit] = [
    { on: false, from: 0, to: 0 },
    { on: false, from: 0, to: 0 },
  ]

  const track = () => TRACKS[layout]
  const uses = (lane: Lane) => roll.route === 'both' || roll.route === lane
  const choose = (at: number): Lane => (roll.route === 'both' ? (at % 2 === 0 ? 0 : 1) : roll.route)
  const serves = (lane: Lane) =>
    ['healthy', 'serving', 'draining'].includes(roll.lanes[lane]?.state ?? '')

  const draw = () => {
    const { at, loop, lane } = track()
    requests.forEach((request, i) => {
      const place = at((startOf(track(), i) + travelled) % loop, request.lane ?? 0)
      marks[i]?.setAttribute('transform', `translate(${place.x} ${place.y})rotate(${place.turn})`)
    })
    paths.forEach((pair, i) => {
      const { from, to } = lit[i as Lane]
      for (const path of pair) {
        path.setAttribute('stroke-dasharray', `${Math.max(0, to - from)} ${lane * 2}`)
        path.setAttribute('stroke-dashoffset', String(-from))
      }
    })
  }

  /** Reads the drawing the width shows, and puts every request where the server drew it, in the lane that serves. */
  const settle = () => {
    const shown = [...root.querySelectorAll<SVGSVGElement>('svg[data-layout]')].find(
      (svg) => svg.getClientRects().length > 0,
    )
    if (shown === undefined) return
    layout = shown.dataset['layout'] === 'tall' ? 'tall' : 'wide'
    marks = [...shown.querySelectorAll<SVGElement>('[data-request]')]
    paths = [0, 1].map((lane) => [...shown.querySelectorAll<SVGElement>(`[data-lane="${lane}"]`)])
    const { toFork, lane, loop } = track()
    requests = marks.map((_, i) => {
      const last = (startOf(track(), i) + travelled) % loop
      return { last, lane: last < toFork ? null : choose(i) }
    })
    lit = [0, 1].map((which) => ({
      on: uses(which as Lane),
      from: 0,
      to: uses(which as Lane) ? lane : 0,
    })) as [Lit, Lit]
    draw()
  }

  const move = (ms: number) => {
    const { speed, toFork, lane, loop, fork, level } = track()
    const way = (speed * ms) / 1000
    travelled += way
    requests.forEach((request, i) => {
      const now = (startOf(track(), i) + travelled) % loop
      if (now < request.last) request.lane = null
      if (now >= toFork && request.lane === null) request.lane = choose(i)
      const door = toFork + level - fork
      if (request.last < door && now >= door && request.lane !== null && !serves(request.lane))
        failed++
      if (request.last < toFork + lane && now >= toFork + lane) answered++
      request.last = now
    })
    for (const one of lit) {
      if (one.on) one.to = Math.min(lane, one.to + way * OPENS)
      else one.from = Math.min(one.to, one.from + way)
    }
    draw()
    show.tally(answered, failed)
  }

  const apply = (beat: Beat) => {
    const route = roll.route
    roll = beat.step(roll)
    show.roll(roll)
    if (roll.route === route) return
    if (calm) return settle()
    lit = lit.map((one, i) => {
      const on = uses(i as Lane)
      return on && !one.on ? { on, from: 0, to: 0 } : { ...one, on }
    }) as [Lit, Lit]
  }

  const drained = () =>
    calm ? waited >= STILL_DRAIN_MS : lit.every((one) => one.on || one.from >= one.to)

  const begin = (kind: Kind, mine: boolean) => {
    const lane: Lane = roll.route === 1 ? 1 : 0
    const next = versionAt(nextVersion)
    beats =
      kind === 'good' ? good({ lane, id: roll.lanes[lane]?.id ?? '' }, next) : broken({ lane })
    if (kind === 'good') nextVersion++
    run = mine
      ? { version: kind === 'good' ? next.version : BROKEN.version, serves: kind === 'good' }
      : null
    waited = 0
  }

  const tick = (time: number) => {
    frame = requestAnimationFrame(tick)
    const ms = Math.min(time - before, LONGEST_FRAME_MS)
    before = time
    waited += queued === null ? ms : ms * HURRY
    if (!calm) move(ms)
    const beat = beats[0]
    if (beat !== undefined) {
      if (beat.wait === 'drained' ? !drained() : waited < beat.wait) return
      waited = 0
      beats = beats.slice(1)
      apply(beat)
      if (beats.length === 0 && run !== null) show.ended(run.version, run.serves)
      return
    }
    if (queued !== null) {
      begin(queued, true)
      queued = null
      show.queued(false)
      return
    }
    if (alone && !reached && waited > REST_MS) {
      begin(turn, false)
      turn = turn === 'good' ? 'broken' : 'good'
    }
  }

  const follow = () => {
    cancelAnimationFrame(frame)
    if (!visible || held) return
    before = performance.now()
    frame = requestAnimationFrame(tick)
  }

  /** The parts a visitor reaches for; the hero's words are not among them, so reading them does not stop the demo. */
  const reachable = [...root.querySelectorAll<HTMLElement>('[data-reach]')]
  const reach = () => {
    reached = true
  }
  const release = () => {
    reached = reachable.some(
      (part) => part.matches(':hover') || part.contains(document.activeElement),
    )
    waited = 0
  }

  const seen = new IntersectionObserver(([entry]) => {
    visible = entry?.isIntersecting ?? false
    follow()
  })
  const sized = new ResizeObserver(() => {
    const shown = root.querySelector<SVGSVGElement>(`svg[data-layout=${layout}]`)
    if (marks.length === 0 || shown?.getClientRects().length === 0) settle()
  })
  seen.observe(root)
  sized.observe(root)
  for (const part of reachable) {
    part.addEventListener('pointerenter', reach)
    part.addEventListener('focusin', reach)
    part.addEventListener('pointerleave', release)
    part.addEventListener('focusout', release)
  }
  if (calm) show.roll(roll)
  settle()

  return {
    ship(kind) {
      alone = false
      if (after.length > 0) {
        for (const beat of after) roll = beat.step(roll)
        after = []
        show.roll(roll)
        settle()
      }
      if (beats.length === 0) return begin(kind, true)
      queued = kind
      show.queued(true)
    },
    hold(next) {
      held = next
      follow()
    },
    stop() {
      cancelAnimationFrame(frame)
      seen.disconnect()
      sized.disconnect()
      for (const part of reachable) {
        part.removeEventListener('pointerenter', reach)
        part.removeEventListener('focusin', reach)
        part.removeEventListener('pointerleave', release)
        part.removeEventListener('focusout', release)
      }
    },
  }
}
