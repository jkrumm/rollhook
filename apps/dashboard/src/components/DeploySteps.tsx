import { StepRail, type StepRailRow } from 'basalt-ui/cards'
import type { Step, StepId } from '../lib/steps'

// The tone of each state: a failed step reads bad, a running one accent, the rest neutral.
const TONE = { done: 'neutral', active: 'accent', failed: 'bad', pending: 'neutral' } as const

// One rail per deploy: every step's bar on one scale, its usual time as the mark on that bar.
export function DeploySteps({
  steps,
  usual,
}: {
  steps: readonly Step[]
  usual: Partial<Record<StepId, number>>
}) {
  const rows: StepRailRow[] = steps.map(({ id, label, state, ms }) => ({
    id,
    // The state is in the words too, so a failed or running step reads without its color.
    label:
      state === 'failed' ? `${label}, failed` : state === 'active' ? `${label}, running` : label,
    durationMs: ms ?? null,
    targetMs: usual[id],
    tone: TONE[state],
  }))
  const marked = steps.some(({ id }) => usual[id] !== undefined)
  return (
    <div className="flex flex-col gap-2">
      <StepRail label="Steps of the deploy" steps={rows} />
      {marked && <p className="text-xs text-muted-foreground">Mark: the usual time of the step</p>}
    </div>
  )
}
