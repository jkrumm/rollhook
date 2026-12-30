/**
 * The hero's demo: a rolling deploy that plays by itself until a visitor reaches for it. The markup is the first frame, so
 * it stands in the HTML and hydration moves nothing; engine.ts then moves the requests and roll.ts says what happens.
 */
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Button } from 'basalt-ui/ui/button'
import { ANSWERED_BEFORE, startEngine, type Engine, type Kind } from '../engine'
import { TRACKS, pictureOf, placeOf, wayOf, type Lane, type Layout, type Lit } from '../geometry'
import { GLOW, HALO, HEAD, TAIL } from '../light'
import { OPENING, SERVICE, type Container, type Roll } from '../roll'
import { STAGE } from '../words'
import { Ways } from './Ways'
import line from '../line.module.css'
import s from './stage.module.css'

const CHECKS = [1, 2, 3, 4, 5, 6] as const
/** The log shows its last lines; the older ones have glided out at the top. */
const ROWS = 4
/** On a phone a line of the log wraps at this many letters (stage.module.css) and the box has room for two rows more. */
const LETTERS = 44
const PHONE_ROWS = 6

/** Rows a text takes when it wraps between words. */
function rowsOf(text: string): number {
  let rows = 1
  let used = 0
  for (const word of text.trim().split(' ')) {
    const next = used === 0 ? word.length : used + 1 + word.length
    if (next > LETTERS) rows++
    used = next > LETTERS ? word.length : next
  }
  return rows
}
const LANES = [0, 1] as const satisfies readonly Lane[]
/** The lane that serves while the first frame stands. */
const OPEN_LANE: Lane = 0

/** The first frame, from the function that draws every other one. */
function openingOf(layout: Layout) {
  const track = TRACKS[layout]
  const lights = Array.from({ length: track.count }, (_, i) => ({
    at: placeOf(track, i, 0),
    lane: OPEN_LANE,
  }))
  const lit: [Lit, Lit] = [
    { from: 0, to: track.lane },
    { from: 0, to: 0 },
  ]
  return { ...pictureOf(track, lights, lit), way: wayOf(track, lit) }
}
const OPEN = { wide: openingOf('wide'), tall: openingOf('tall') }
/** How far the line's light reaches along a container's edge. */
const REACH = 58
/** The part of the edge the light falls on, and the face behind it: on a phone the side away from the card's near corner. */
const EDGE = {
  wide: { edge: `M.5 ${-REACH}V${REACH}`, face: `M0 ${-REACH}H${REACH}V${REACH}H0z` },
  tall: { edge: `M.5 ${-REACH}V3`, face: `M0 ${-REACH}H${REACH}V0H0z` },
}

/** Puts an edge's drawing, light at (0, 0) and the container to its right, where the line crosses that edge. */
function edgeAt(layout: Layout, lane: Lane, side: number): string {
  const { mid, spread, level, leave } = TRACKS[layout]
  const along = side === 0 ? level : leave
  const across = mid + (lane === 0 ? -spread : spread)
  const inward = side === 0 ? 1 : -1
  if (layout === 'wide') return `matrix(${inward} 0 0 1 ${along} ${across})`
  return `matrix(0 ${inward} ${lane === 0 ? 1 : -1} 0 ${across} ${along})`
}

/** `left`: the lanes whose container gets no new request. Their way stays, dotted, when the line has gone. */
function Line({ layout, left }: { layout: Layout; left: readonly Lane[] }) {
  const track = TRACKS[layout]
  const open = OPEN[layout]
  return (
    <svg
      data-layout={layout}
      data-upright={layout === 'tall' || undefined}
      viewBox={`0 0 ${track.width} ${track.height}`}
      className={s[layout]}
      aria-hidden="true"
    >
      {left.map((lane) => (
        <path key={lane} className={line.quiet} d={track.lanes[lane]} />
      ))}
      <defs>
        <path id={`way-${layout}`} data-part="way" d={open.way} />
        <path id={`heads-${layout}`} data-part="head" d={open.heads} />
        <radialGradient
          id={`edge-${layout}`}
          gradientUnits="userSpaceOnUse"
          cx="0"
          cy="0"
          r={REACH}
        >
          <stop className={s.lit} offset="0" />
          <stop className={s.lit} offset="1" stopOpacity="0" />
        </radialGradient>
      </defs>
      {LANES.flatMap((lane) =>
        track.edges.map((_, side) => (
          <g
            key={`${lane} ${side}`}
            data-part="edge"
            opacity={open.edges[lane * 2 + side]}
            transform={edgeAt(layout, lane, side)}
          >
            <path className={s.spill} d={EDGE[layout].face} fill={`url(#edge-${layout})`} />
            <path className={s.edge} d={EDGE[layout].edge} stroke={`url(#edge-${layout})`} />
          </g>
        )),
      )}
      <g className={line.halo} strokeLinecap="round">
        {HALO.map(({ width, opacity }) => (
          <use key={width} href={`#way-${layout}`} strokeWidth={width} strokeOpacity={opacity} />
        ))}
      </g>
      {[line.lower, line.upper, line.body, line.sheen, line.gleam].map((part) => (
        <use key={part} href={`#way-${layout}`} className={part} strokeLinecap="round" />
      ))}
      <g className={line.glow}>
        {GLOW.map(({ width, opacity }) => (
          <use
            key={width}
            href={`#heads-${layout}`}
            className={line.head}
            strokeWidth={width}
            strokeOpacity={opacity}
          />
        ))}
      </g>
      {TAIL.map(({ width, opacity }, i) => (
        <path
          key={width}
          className={line.tail}
          data-part="tail"
          d={open.tails[i]}
          strokeWidth={width}
          strokeOpacity={opacity}
        />
      ))}
      <use href={`#heads-${layout}`} className={line.head} strokeWidth={HEAD} />
    </svg>
  )
}

function healthOf({ state, seconds }: Container): string {
  if (state === 'starting') return `${STAGE.health.watched} ${seconds} s`
  return seconds < CHECKS.length ? STAGE.health.failed : STAGE.health.passed
}

function Card({ lane, container }: { lane: Lane; container: Container }) {
  const { state, seconds, version, id, fresh } = container
  return (
    <div className={s.card} data-at={lane} data-state={state} data-fresh={fresh || undefined}>
      <p className={s.name}>
        <i className={s.dot} />
        <b>{SERVICE}</b>
        <code>{version}</code>
      </p>
      <p className={s.checks}>
        {CHECKS.map((check) => (
          <i key={check} data-on={seconds >= check || undefined} />
        ))}
      </p>
      <p className={s.state}>
        <b>{STAGE.states[state]}</b>
        <span>{healthOf(container)}</span>
        <code>{id}</code>
      </p>
    </div>
  )
}

function Glyph({ paused }: { paused: boolean }) {
  return (
    <svg viewBox="0 0 16 16" className="size-icon" fill="currentColor" aria-hidden="true">
      <path d={paused ? 'M5 3.5v9l7.5-4.5z' : 'M4.5 3.5h2v9h-2zM9.5 3.5h2v9h-2z'} />
    </svg>
  )
}

/** `children`: the page's promise, which stands beside the card that ships. */
export function Stage({ children }: { children?: ReactNode }) {
  const root = useRef<HTMLDivElement>(null)
  const answered = useRef<HTMLElement>(null)
  const failed = useRef<HTMLElement>(null)
  const engine = useRef<Engine>(null)
  const [roll, setRoll] = useState(OPENING.roll)
  const [queued, setQueued] = useState(false)
  const [paused, setPaused] = useState(false)
  const [said, setSaid] = useState('')

  useEffect(() => {
    if (root.current === null) return
    const started = startEngine(root.current, {
      roll: setRoll,
      queued: setQueued,
      tally: (ok, bad) => {
        if (answered.current !== null) answered.current.textContent = String(ok)
        if (failed.current !== null) failed.current.textContent = String(bad)
      },
      ended: (version, serves) => setSaid(serves ? STAGE.live(version) : STAGE.kept(version)),
    })
    engine.current = started
    return started.stop
  }, [])

  const lines: Roll['log'] = roll.log
  const left = LANES.filter((lane) => roll.lanes[lane]?.state === 'draining')
  const ship = (kind: Kind) => {
    setSaid('')
    engine.current?.ship(kind)
  }
  const pause = () => {
    engine.current?.hold(!paused)
    // The page's other pictures rest with the demo (WCAG 2.2.2): basalt sets every duration to zero under this attribute.
    const page = root.current?.closest('[data-page]')
    if (paused) page?.removeAttribute('data-motion')
    else page?.setAttribute('data-motion', 'reduced')
    setPaused(!paused)
  }

  return (
    <div ref={root} className={s.stage}>
      <div className={s.top}>
        {children}
        <Ways onShip={() => ship('good')} />
      </div>
      <div className={s.picture}>
        <div aria-hidden="true">
          {LANES.map((lane) => {
            const container = roll.lanes[lane]
            return container && <Card key={container.id} lane={lane} container={container} />
          })}
          <Line layout="wide" left={left} />
          <Line layout="tall" left={left} />
          <p className={s.from}>
            <span>{STAGE.from}</span>
            <code>{STAGE.host}</code>
          </p>
          <p className={s.tally}>
            <span>
              <b ref={answered}>{ANSWERED_BEFORE}</b>
              <span>{STAGE.answered}</span>
            </span>
            <span>
              <b ref={failed}>0</b>
              <span>{STAGE.failed}</span>
            </span>
          </p>
        </div>
      </div>
      <div className={s.foot}>
        <div className={s.server} aria-hidden="true">
          <p>
            <b>{STAGE.server}</b> {STAGE.log}
          </p>
          <ol className={s.log}>
            {lines.map(({ key, text }, i) => {
              const end = text.indexOf(']') + 1
              const from = lines
                .slice(i)
                .reduce((sum, one) => sum + rowsOf(one.text.slice(one.text.indexOf(']') + 1)), 0)
              return (
                <li
                  key={key}
                  style={
                    { '--row': ROWS - lines.length + i, '--phone-row': PHONE_ROWS - from } as object
                  }
                >
                  <span>{text.slice(0, end)}</span>
                  {text.slice(end)}
                </li>
              )
            })}
          </ol>
        </div>
        <div className={s.controls} data-reach="">
          <div className={s.buttons} data-density="comfortable">
            <Button onClick={() => ship('broken')}>{STAGE.shipBroken}</Button>
          </div>
          <p className={s.note}>
            <Button
              variant="ghost"
              size="sm"
              shape="icon"
              onClick={pause}
              aria-label={paused ? STAGE.resume : STAGE.pause}
            >
              <Glyph paused={paused} />
            </Button>
            {queued ? STAGE.queued : STAGE.note}
          </p>
          <output className="sr-only">{said}</output>
        </div>
      </div>
    </div>
  )
}
