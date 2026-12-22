/** The state glyphs of RollHook's dashboard: a step ahead, running, done, failed. */
import type { ReactNode } from 'react'

export type StepState = 'pending' | 'active' | 'done' | 'failed'

const PATHS: Record<StepState | 'replay', ReactNode> = {
  pending: <circle cx="8" cy="8" r="5" strokeDasharray="2 3.24" />,
  active: (
    <>
      <circle cx="8" cy="8" r="5" />
      <circle cx="8" cy="8" r="1.5" fill="currentColor" stroke="none" />
    </>
  ),
  done: <path d="M3.5 8.5 6.5 11.5 12.5 4.5" />,
  failed: <path d="M4.5 4.5 11.5 11.5M11.5 4.5 4.5 11.5" />,
  replay: <path d="M12.5 8A4.5 4.5 0 1 1 11 4.6M11.2 2v2.8H8.4" />,
}

export function StateGlyph({
  state,
  className,
}: {
  state: StepState | 'replay'
  className?: string
}) {
  return (
    <svg
      viewBox="0 0 16 16"
      width="16"
      height="16"
      className={className}
      data-glyph-state={state}
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {PATHS[state]}
    </svg>
  )
}
