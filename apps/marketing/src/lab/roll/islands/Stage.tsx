/**
 * The hero's demo: a rolling deploy that plays by itself until a visitor reaches for it. The markup is the first frame, so
 * it stands in the HTML and hydration moves nothing; engine.ts then moves the requests and roll.ts says what happens.
 */
import { useEffect, useRef, useState } from 'react'
import { Button } from 'basalt-ui/ui/button'
import { ANSWERED_BEFORE, startEngine, type Engine, type Kind } from '../engine'
import { TRACKS, startOf, type Lane, type Layout } from '../geometry'
import { OPENING, SERVICE, type Container, type Roll } from '../roll'
import { STAGE } from '../words'
import line from '../line.module.css'
import s from './stage.module.css'

const CHECKS = [1, 2, 3, 4, 5, 6] as const
/** The log shows its last lines; the older ones have glided out at the top. */
const ROWS = 5
const LANES = [0, 1] as const satisfies readonly Lane[]
/** The lane that serves while the first frame stands. */
const OPEN_LANE: Lane = 0

function Line({ layout }: { layout: Layout }) {
  const track = TRACKS[layout]
  const strokes = [line.glow, line.track]
  return (
    <svg
      data-layout={layout}
      viewBox={`0 0 ${track.width} ${track.height}`}
      className={s[layout]}
      aria-hidden="true"
    >
      {strokes.map((stroke) => (
        <g key={stroke} className={stroke}>
          <path d={track.entry} />
          <path d={track.exit} />
          {LANES.map((lane) => (
            <path
              key={lane}
              d={track.lanes[lane]}
              data-lane={lane}
              strokeDasharray={`${lane === OPEN_LANE ? track.lane : 0} ${track.lane * 2}`}
              strokeDashoffset="0"
            />
          ))}
        </g>
      ))}
      <g className={s.requests}>
        {Array.from({ length: track.count }, (_, i) => {
          const { x, y, turn } = track.at(startOf(track, i), OPEN_LANE)
          return (
            <rect
              key={i}
              data-request=""
              x="-8"
              y="-1.5"
              width="16"
              height="3"
              rx="1.5"
              transform={`translate(${x} ${y})rotate(${turn})`}
            />
          )
        })}
      </g>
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

export function Stage() {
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
      <div className={s.picture}>
        <div aria-hidden="true">
          {LANES.map((lane) => {
            const container = roll.lanes[lane]
            return container && <Card key={container.id} lane={lane} container={container} />
          })}
          <Line layout="wide" />
          <Line layout="tall" />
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
        <ol className={s.log} aria-hidden="true">
          {lines.map(({ key, text }, i) => {
            const end = text.indexOf(']') + 1
            return (
              <li key={key} style={{ '--row': ROWS - lines.length + i }}>
                <span>{text.slice(0, end)}</span>
                {text.slice(end)}
              </li>
            )
          })}
        </ol>
        <div className={s.controls}>
          <div className={s.buttons} data-density="comfortable">
            <Button onClick={() => ship('good')}>{STAGE.ship}</Button>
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
