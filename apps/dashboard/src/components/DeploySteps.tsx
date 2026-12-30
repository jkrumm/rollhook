import { cn, useFormat } from 'basalt-ui'
import { Meter } from 'basalt-ui/ui/meter'
import { stepText } from '../lib/rows'
import type { Step, StepId } from '../lib/steps'

const TONE = { done: 'neutral', active: 'accent', failed: 'bad', pending: 'neutral' } as const

// One line per step: its name, a bar with a mark at the usual time, its time. All share one scale.
export function DeploySteps({
  steps,
  usual,
}: {
  steps: readonly Step[]
  usual: Partial<Record<StepId, number>>
}) {
  const f = useFormat()
  const longest = Math.max(1, ...steps.flatMap(({ id, ms }) => [ms ?? 0, usual[id] ?? 0]))
  const marked = steps.some(({ id }) => usual[id] !== undefined)
  return (
    <div className="flex flex-col gap-2">
      <ul aria-label="Steps of the deploy" className="flex flex-col gap-2">
        {steps.map(({ id, label, state, ms }) => {
          const target = usual[id]
          const text = ms === undefined ? '\u2014' : stepText(ms, f)
          const base = target === undefined ? '' : `, usually ${stepText(target, f)}`
          return (
            <li key={id} className="grid grid-cols-12 items-center gap-x-3 text-xs">
              <span className={cn('col-span-5', state !== 'failed' && 'text-muted-foreground')}>
                {label}
                {state === 'failed' && ', failed'}
                {state === 'active' && ', running'}
              </span>
              <span className="col-span-5">
                <Meter
                  bare
                  value={ms ?? null}
                  max={longest}
                  target={target}
                  tone={TONE[state]}
                  sentence={`${label}: ${ms === undefined ? 'not reached' : text}${base}`}
                />
              </span>
              <span className="col-span-2 text-end tabular-nums">{text}</span>
            </li>
          )
        })}
      </ul>
      {marked && <p className="text-xs text-muted-foreground">Mark: the usual time of the step</p>}
    </div>
  )
}
