import type { ReactElement, ReactNode } from 'react'

type GlyphProps = { className?: string }

function Glyph({ className, children }: GlyphProps & { children: ReactNode }): ReactElement {
  return (
    <svg
      viewBox="0 0 16 16"
      className={className}
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {children}
    </svg>
  )
}

export const DoneGlyph = ({ className }: GlyphProps): ReactElement => (
  <Glyph className={className}>
    <path d="M3.5 8.5 6.5 11.5 12.5 4.5" />
  </Glyph>
)

export const ActiveGlyph = ({ className }: GlyphProps): ReactElement => (
  <Glyph className={className}>
    <circle cx="8" cy="8" r="5" />
    <circle cx="8" cy="8" r="1.5" fill="currentColor" stroke="none" />
  </Glyph>
)

export const PendingGlyph = ({ className }: GlyphProps): ReactElement => (
  <Glyph className={className}>
    <circle cx="8" cy="8" r="5" strokeDasharray="2 3.24" />
  </Glyph>
)

export const FailedGlyph = ({ className }: GlyphProps): ReactElement => (
  <Glyph className={className}>
    <path d="M4.5 4.5 11.5 11.5M11.5 4.5 4.5 11.5" />
  </Glyph>
)
