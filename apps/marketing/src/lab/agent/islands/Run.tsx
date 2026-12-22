/**
 * The run, played. The server renders it finished; awake and in view it starts over and plays by itself, rests while the
 * pointer is on it, and stops for good when the visitor picks a step or pauses. Out of view it rests. Under reduced motion
 * it stays finished and a step is a still frame. Its own autoplay is never read out: the paper is live only once the visitor drives.
 */
import { Fragment, useEffect, useRef, useState } from 'react'
import { RUN } from '../words'
import type { Bay, ContainerState, Cursor, Host, Line } from '../run'
import { duration, END, finished, GROUPS, hostAt, paperAt, resultBeat, stepAt, STEPS } from '../run'
import { wordsOf } from '../words-of'
import m from '../material.module.css'
import s from './run.module.css'

type Mode = 'waiting' | 'auto' | 'step' | 'still'

const FIRST_LOOK_MS = 2600
const LAST = STEPS.length - 1

const reduced = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches

function next({ step, beat }: Cursor): Cursor {
  if (beat < resultBeat(stepAt(step))) return { step, beat: beat + 1 }
  return { step: step === LAST ? 0 : step + 1, beat: 0 }
}

export default function Run() {
  const root = useRef<HTMLElement>(null)
  const [cursor, setCursor] = useState<Cursor>(END)
  const [mode, setMode] = useState<Mode>('still')
  const [seen, setSeen] = useState(false)
  const [reached, setReached] = useState(false)
  const [driven, setDriven] = useState(false)
  const [awake, setAwake] = useState(false)

  useEffect(() => {
    const box = root.current
    if (box === null) return
    setAwake(true)
    if (!reduced()) setMode('waiting')
    const watch = new IntersectionObserver(([entry]) => setSeen(entry?.isIntersecting ?? false), {
      threshold: 0.2,
    })
    watch.observe(box)
    return () => watch.disconnect()
  }, [])

  const { step, beat } = cursor
  const current = stepAt(step)
  const desk = paperAt(cursor)
  const paper = stepAt(desk.step)
  const done = beat >= resultBeat(current)
  const resting = !seen || (reached && mode !== 'step')

  useEffect(() => {
    if (mode === 'still' || resting || (mode === 'step' && done)) return
    const timer = setTimeout(
      () => {
        setMode((now: Mode) => (now === 'waiting' ? 'auto' : now))
        setCursor(next)
      },
      mode === 'waiting' ? FIRST_LOOK_MS : duration({ step, beat }),
    )
    return () => clearTimeout(timer)
  }, [mode, resting, done, step, beat])

  const go = (to: number) => {
    const at = (to + STEPS.length) % STEPS.length
    setDriven(true)
    if (reduced()) {
      setCursor(finished(at))
      return
    }
    setMode('step')
    setCursor({ step: at, beat: 0 })
  }
  const playing = mode === 'auto' || mode === 'waiting'
  const toggle = () => {
    setDriven(true)
    setReached(false)
    if (playing) {
      setMode('still')
      return
    }
    setMode('auto')
    if (step === LAST && done) setCursor({ step: 0, beat: 0 })
  }

  return (
    <section
      ref={root}
      className={s.run}
      data-awake={awake || undefined}
      data-rest={resting || undefined}
      aria-label={RUN.label}
    >
      <div
        className={s.rows}
        onPointerEnter={(event) => event.pointerType === 'mouse' && setReached(true)}
        onPointerLeave={() => setReached(false)}
      >
        <i
          className={`${s.plate} ${m.lit}`}
          aria-hidden="true"
          style={
            {
              '--row': step,
              '--group': GROUPS[0]!.steps.length > step ? 1 : 2,
            } as React.CSSProperties
          }
        />
        {GROUPS.map((group, index) => (
          <Rows
            key={group.name}
            group={group}
            from={index === 0 ? 0 : GROUPS[0]!.steps.length}
            cursor={cursor}
            onPick={go}
          />
        ))}
      </div>
      <div className={s.side}>
        <div className={s.bar}>
          <span className={s.barName}>{RUN.host}</span>
          <span className={s.count}>
            <span className={s.hidden}>{RUN.step} </span>
            {step + 1} {RUN.of} {STEPS.length}
          </span>
          <Control name={RUN.previous} glyph="M10 4 6 8l4 4" onPress={() => go(step - 1)} />
          <Control
            name={playing ? RUN.pause : RUN.play}
            glyph={playing ? 'M6 4v8M10 4v8' : 'M6 4l6 4-6 4z'}
            onPress={toggle}
          />
          <Control name={RUN.next} glyph="M6 4l4 4-4 4" onPress={() => go(step + 1)} />
        </div>
        <Server host={hostAt(cursor)} />
        <figure className={s.paper} aria-live={driven && done ? 'polite' : 'off'}>
          <figcaption>{paper.paper.name}</figcaption>
          <pre key={paper.id}>
            {paper.paper.lines.map((line, index) => (
              <PaperLine key={index} line={line} there={(line.at ?? 0) <= desk.beat} />
            ))}
          </pre>
        </figure>
      </div>
    </section>
  )
}

function Rows({
  group,
  from,
  cursor,
  onPick,
}: {
  group: (typeof GROUPS)[number]
  from: number
  cursor: Cursor
  onPick: (step: number) => void
}) {
  return (
    <div className={s.group}>
      <p>{group.name}</p>
      <ol>
        {group.steps.map((row, index) => {
          const at = from + index
          const now = at === cursor.step
          const known = at < cursor.step || (now && cursor.beat >= resultBeat(row))
          return (
            <li key={row.id} data-now={now || undefined}>
              <button
                type="button"
                className={`${m.row} ${s.row} focus-ring`}
                aria-current={now ? 'step' : undefined}
                data-known={known || undefined}
                data-calling={(now && cursor.beat === 0) || undefined}
                data-busy={(now && !known) || undefined}
                onClick={() => onPick(at)}
              >
                <code className={m.input}>
                  {wordsOf(row.input).map((word, place) => (
                    <Fragment key={place}>
                      <span className={word.whole ? m.word : undefined}>{word.text}</span>{' '}
                    </Fragment>
                  ))}
                </code>
                <span className={m.exit} data-tone={row.tone}>
                  {row.result}
                </span>
                <span className={m.line} data-line={row.id === 'why' ? 'stays' : ''}>
                  {row.line}
                </span>
              </button>
            </li>
          )
        })}
      </ol>
    </div>
  )
}

function Control({ name, glyph, onPress }: { name: string; glyph: string; onPress: () => void }) {
  return (
    <button type="button" className={`${s.control} focus-ring`} aria-label={name} onClick={onPress}>
      <svg viewBox="0 0 16 16" aria-hidden="true">
        <path d={glyph} />
      </svg>
    </button>
  )
}

const BAYS = [
  { bay: 'a', wire: 'M240 0V14Q240 24 230 24H130Q120 24 120 34V56' },
  { bay: 'b', wire: 'M240 0V14Q240 24 250 24H350Q360 24 360 34V56' },
] as const satisfies readonly { bay: Bay; wire: string }[]

function Server({ host }: { host: Host }) {
  return (
    <div className={s.server}>
      <span className={s.requests} data-served={host.serves !== undefined || undefined}>
        {RUN.requests}
      </span>
      <svg className={s.wires} viewBox="0 0 480 56" aria-hidden="true">
        {BAYS.map(({ bay, wire }) => (
          <g key={bay} data-serves={host.serves === bay || undefined}>
            <path d={wire} />
            <path d={wire} pathLength={100} className={s.pulse} />
            <path d={wire} pathLength={100} className={s.pulse} />
            <path d={wire} pathLength={100} className={s.pulse} />
          </g>
        ))}
      </svg>
      <div className={s.bays}>
        {BAYS.map(({ bay }) => (
          <Container key={bay} version={host[bay]?.version} state={host[bay]?.state} />
        ))}
      </div>
    </div>
  )
}

function Container({
  version,
  state,
}: {
  version?: string | undefined
  state?: ContainerState | undefined
}) {
  return (
    <div className={s.bay} data-state={state ?? 'none'}>
      <span className={s.vacant} aria-hidden={state !== undefined}>
        {RUN.empty}
      </span>
      <div className={`${m.container} ${s.unit}`} aria-hidden={state === undefined}>
        <span className={m.door}>
          <b>{version ?? '\u00a0'}</b>
          <span className={m.state} data-state={state}>
            {state === undefined ? '\u00a0' : RUN.states[state]}
          </span>
        </span>
      </div>
    </div>
  )
}

function PaperLine({ line, there }: { line: Line; there: boolean }) {
  return (
    <span className={m.code} data-mark={line.mark} data-there={there || undefined}>
      {line.text === '' ? ' ' : line.text}
      {'\n'}
    </span>
  )
}
