import { StepRail, type StepRailProps } from 'basalt-ui/cards'
import type { Step } from '../lib/steps'
import { ActiveGlyph, DoneGlyph, FailedGlyph, PendingGlyph } from './StepGlyphs'

type RailStep = StepRailProps['steps'][number]

const LOOK = {
  done: { tone: 'neutral', icon: DoneGlyph },
  active: { tone: 'accent', icon: ActiveGlyph },
  failed: { tone: 'bad', icon: FailedGlyph },
  pending: { tone: 'neutral', icon: PendingGlyph },
} satisfies Record<Step['state'], Pick<RailStep, 'tone' | 'icon'>>

export function DeploySteps({ steps }: { steps: readonly Step[] }) {
  return (
    <StepRail
      label="Steps of the deploy"
      seconds
      steps={steps.map(({ id, label, state, startedAt, ms }) => ({
        id,
        label,
        ...LOOK[state],
        // The log's clock counts whole seconds: a step under one has a time and no length.
        durationMs: ms === undefined || ms < 1_000 ? null : ms,
        // A step still ahead has no time: the rail prints a dash for it.
        at: startedAt ?? Number.NaN,
      }))}
    />
  )
}
