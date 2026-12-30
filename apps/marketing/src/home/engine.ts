/**
 * The demo's clock. It moves the requests along the line and plays the beats of a deploy. Everything runs on one animation
 * frame loop that stops off screen, so no timer outlives the picture. The figures are counted from the picture: a request is
 * answered when it leaves a container, and failed when it meets a lane with no container that serves.
 */
import { TRACKS, lengthOf, pictureOf, placeOf, wayOf, type Lane, type Layout } from './geometry'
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
/** The way to an old container goes out behind its last request, and catches up with it at this pace. */
const CLOSES = 2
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
  let heads: SVGElement[] = []
  let edges: SVGElement[] = []
  let way: SVGElement[] = []
  let next: Lane = 0
  let requests: Request[] = []
  let lit: [Lit, Lit] = [
    { on: false, from: 0, to: 0 },
    { on: false, from: 0, to: 0 },
  ]

  const track = () => TRACKS[layout]
  const uses = (lane: Lane) => roll.route === 'both' || roll.route === lane
  /** While both serve, the proxy gives each container every second request. */
  const choose = (): Lane => {
    if (roll.route !== 'both') return roll.route
    next = next === 0 ? 1 : 0
    return next
  }
  const serves = (lane: Lane) =>
    ['healthy', 'serving', 'draining'].includes(roll.lanes[lane]?.state ?? '')

  const draw = () => {
    const picture = pictureOf(
      track(),
      requests.map(({ last, lane }) => ({ at: last, lane })),
      lit,
    )
    marks.forEach((mark, i) => mark.setAttribute('d', picture.tails[i]!))
    heads.forEach((mark) => mark.setAttribute('d', picture.heads))
    edges.forEach((edge, i) => edge.setAttribute('opacity', String(picture.edges[i])))
    // The channel is drawn anew only while a way opens or closes.
    const drawn = wayOf(track(), lit)
    for (const path of way) if (path.getAttribute('d') !== drawn) path.setAttribute('d', drawn)
  }

  /** Reads the drawing the width shows, and puts every request where the server drew it, in the lane that serves. */
  const settle = () => {
    const shown = [...root.querySelectorAll<SVGSVGElement>('svg[data-layout]')].find(
      (svg) => svg.getClientRects().length > 0,
    )
    if (shown === undefined) return
    layout = shown.dataset['layout'] === 'tall' ? 'tall' : 'wide'
    const all = (part: string) => [...shown.querySelectorAll<SVGElement>(`[data-part=${part}]`)]
    marks = all('tail')
    heads = all('head')
    edges = all('edge')
    way = all('way')
    const { toFork, lane, count } = track()
    requests = Array.from({ length: count }, (_, i) => {
      const last = placeOf(track(), i, travelled)
      return { last, lane: last < toFork ? null : choose() }
    })
    lit = [0, 1].map((which) => ({
      on: uses(which as Lane),
      from: 0,
      to: uses(which as Lane) ? lane : 0,
    })) as [Lit, Lit]
    draw()
  }

  const move = (ms: number) => {
    const { speed, toFork, lane, edges: doors } = track()
    const run = (speed * ms) / 1000
    travelled += run
    requests.forEach((request, i) => {
      const now = placeOf(track(), i, travelled)
      if (now < request.last) request.lane = null
      if (now >= toFork && request.lane === null) request.lane = choose()
      const door = toFork + doors[0]
      if (request.last < door && now >= door && request.lane !== null && !serves(request.lane))
        failed++
      if (request.last < toFork + lane && now >= toFork + lane) answered++
      request.last = now
    })
    lit.forEach((one, i) => {
      if (one.on) {
        one.to = Math.min(lane, one.to + run * OPENS)
        return
      }
      const behind = requests.map((request, at) =>
        request.lane === i && request.last < toFork + lane
          ? request.last - toFork - lengthOf(track(), at)
          : lane,
      )
      one.from = Math.max(one.from, Math.min(one.to, one.from + run * CLOSES, ...behind))
    })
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
