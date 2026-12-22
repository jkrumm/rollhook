/**
 * The first screen's demo: a push at the start, RollHook's deployment screen at the end. It plays by itself while it is
 * in view, the healthy version first and the broken one after it, until a pointer, a focus or a touch takes it over. From
 * then on a push happens only when the visitor asks for one. Reduced motion shows the end of a deploy and never plays.
 */
import { vars } from 'basalt-ui/core/cn'
import { Button } from 'basalt-ui/ui/button'
import { Segmented } from 'basalt-ui/ui/segmented'
import { Status } from 'basalt-ui/ui/status'
import { useEffect, useRef, useState } from 'react'
import { StateGlyph } from '../glyphs'
import type { DEMO } from '../words'
import s from './deploy.module.css'
import { FIRST, type Frame, frameAt, type Kind, lengthOf } from './run'

type Words = typeof DEMO
type Play = { kind: Kind; ms: number }

const TICK_MS = 100
const HOLD_MS = 6500

const clock = (seconds: number) =>
  `${Math.floor(seconds / 60)}:${String(Math.floor(seconds % 60)).padStart(2, '0')}`
const reduced = () => matchMedia('(prefers-reduced-motion: reduce)').matches

function usePlay() {
  const box = useRef<HTMLElement>(null)
  const [play, setPlay] = useState<Play>({ kind: 'good', ms: FIRST })
  const [auto, setAuto] = useState(true)

  useEffect(() => {
    if (reduced()) setPlay({ kind: 'good', ms: lengthOf('good') })
  }, [])

  useEffect(() => {
    const node = box.current
    if (!node || reduced()) return
    let timer: ReturnType<typeof setInterval> | undefined
    const tick = () =>
      setPlay((now: Play): Play => {
        const end = lengthOf(now.kind)
        if (now.ms < end) return { ...now, ms: Math.min(end, now.ms + TICK_MS) }
        if (!auto) return now
        if (now.ms < end + HOLD_MS) return { ...now, ms: now.ms + TICK_MS }
        return { kind: now.kind === 'good' ? 'bad' : 'good', ms: 0 }
      })
    const seen = new IntersectionObserver(([entry]) => {
      clearInterval(timer)
      if (entry?.isIntersecting) timer = setInterval(tick, TICK_MS)
    })
    seen.observe(node)
    return () => {
      seen.disconnect()
      clearInterval(timer)
    }
  }, [auto])

  useEffect(() => {
    const node = box.current
    if (!node) return
    const takeOver = () => setAuto(false)
    const reaches = ['pointerenter', 'pointerdown', 'focusin'] as const
    for (const reach of reaches) node.addEventListener(reach, takeOver)
    return () => {
      for (const reach of reaches) node.removeEventListener(reach, takeOver)
    }
  }, [])

  const push = (kind: Kind) => {
    setAuto(false)
    setPlay({ kind, ms: reduced() ? lengthOf(kind) : 0 })
  }
  return { ...play, auto, box, push }
}

function phaseWords(frame: Frame, kind: Kind, words: Words): string {
  return frame.phase === 'end' ? words.phases[kind] : words.phases[frame.phase]
}

function Push({ frame, kind, words }: { frame: Frame; kind: Kind; words: Words }) {
  const { run, phase } = frame
  const ended = phase === 'end'
  return (
    <div className={s.push}>
      <pre className={s.terminal} data-fresh={phase === 'push'}>
        <span className={`${s.command} text-title`}>
          <b aria-hidden="true">$</b> git push
        </span>
        <span className={s.printed}>
          {run.old}..{run.sha} main {'->'} main
        </span>
      </pre>
      <p className={s.commit}>
        {run.message}
        <code>{run.sha}</code>
      </p>
      <p className={s.workflow} data-state={ended ? kind : 'running'}>
        <StateGlyph state={ended ? (kind === 'good' ? 'done' : 'failed') : 'active'} />
        <span>{words.workflow}</span>
        <span className={s.quiet}>{phaseWords(frame, kind, words)}</span>
        <time className={s.time}>{clock(frame.clock)}</time>
      </p>
      <ol className={s.log} aria-hidden="true">
        {frame.log.map(([at, line]) => (
          <li key={at}>{line}</li>
        ))}
      </ol>
    </div>
  )
}

function Steps({ frame, label }: { frame: Frame; label: string }) {
  const { run, second } = frame
  return (
    <ol className={s.steps} aria-label={label}>
      {frame.steps.map((step) => {
        const to = Math.min(step.to, Math.max(step.from, second))
        const took = Math.round(to - step.from)
        return (
          <li key={step.label} data-state={step.state}>
            <StateGlyph state={step.state} />
            <span className={s.stepLabel}>{step.label}</span>
            <span className={s.track} aria-hidden="true">
              <i
                style={vars({
                  '--from': `${(step.from / run.end) * 100}%`,
                  '--to': `${100 - (to / run.end) * 100}%`,
                })}
              />
            </span>
            <span className={s.took}>
              {step.state === 'pending' ? '–' : took < 1 ? '<1 s' : `${took} s`}
            </span>
          </li>
        )
      })}
    </ol>
  )
}

function Containers({ frame, words }: { frame: Frame; words: Words }) {
  const { before, after, run, share } = frame
  return (
    <div className={s.containers}>
      <h3 className={s.label}>{words.containers}</h3>
      <ul>
        <li data-gone={before.gone}>
          <code>{run.old}</code>
          <Status tone={before.tone}>{before.state}</Status>
        </li>
        <li data-gone={after?.gone ?? false} data-empty={after === undefined}>
          <code>{run.sha}</code>
          <Status tone={after?.tone ?? 'neutral'}>{after?.state ?? 'Not started'}</Status>
        </li>
      </ul>
      <h3 className={s.label}>{words.traffic}</h3>
      <div className={s.traffic} style={vars({ '--share': `${share}%` })}>
        <i aria-hidden="true" />
        <span>
          {run.old} {100 - share}%
        </span>
        <span>
          {run.sha} {share}%
        </span>
      </div>
    </div>
  )
}

function Outcome({ frame, kind, words }: { frame: Frame; kind: Kind; words: Words }) {
  const { phase, run } = frame
  if (phase === 'end' && kind === 'bad')
    return (
      <p className={s.outcome} data-kind="bad">
        <span>
          <b>The new container became unhealthy.</b> Version {run.old} still serves.
        </span>
        <code>{words.next}</code>
      </p>
    )
  const live = phase === 'end' ? run.sha : run.old
  return (
    <p className={s.outcome}>
      <span>
        <b>{words.address}</b> runs {live}
      </span>
    </p>
  )
}

export function Deploy({ words }: { words: Words }) {
  const { kind, ms, auto, box, push }: Play & Omit<ReturnType<typeof usePlay>, keyof Play> =
    usePlay()
  const frame = frameAt(kind, ms)
  const { phase, run } = frame
  const verdict = phase === 'end' ? kind : phase === 'deploy' ? 'deploy' : 'push'
  const tone = { push: 'neutral', deploy: 'accent', good: 'good', bad: 'bad' } as const
  const said =
    phase !== 'end' || auto
      ? ''
      : kind === 'good'
        ? `${run.sha} ${words.verdict.good}`
        : `${run.sha} ${words.verdict.bad}`

  return (
    <section ref={box} className={s.demo} aria-label={words.label}>
      <div className={s.side}>
        <Push frame={frame} kind={kind} words={words} />
        <div className={s.controls}>
          <Segmented
            aria-label={words.versions}
            value={kind}
            onValueChange={(next) => push(next === 'bad' ? 'bad' : 'good')}
            options={[
              { value: 'good', label: words.good },
              { value: 'bad', label: words.bad },
            ]}
          />
          <Button onClick={() => push(kind)}>
            <StateGlyph state="replay" />
            {words.again}
          </Button>
        </div>
      </div>
      <div className={s.card} data-verdict={verdict}>
        <header className={s.head}>
          <h2>{words.service}</h2>
          <Status tone={tone[verdict]}>{words.verdict[verdict]}</Status>
          <code>{run.sha}</code>
        </header>
        <p className={s.figure}>
          <b className="text-hero">{Math.max(0, Math.floor(frame.second))}</b>
          <span className="text-title">s</span>
          <small>{words.usual}</small>
        </p>
        <div className={s.body}>
          <Steps frame={frame} label={words.steps} />
          <Containers frame={frame} words={words} />
        </div>
        <Outcome frame={frame} kind={kind} words={words} />
      </div>
      <output className={s.said}>{said}</output>
    </section>
  )
}
