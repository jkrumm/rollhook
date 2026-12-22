import { CopyButton } from 'basalt-ui/ui/copy-button'
import { Fragment } from 'react'

export function Command({ children }: { children: string }) {
  return (
    <span className="flex min-w-0 items-center gap-1">
      <code className="min-w-0 font-mono text-sm wrap-anywhere">
        {/* A word moves to the next line whole, so a flag or an image name never breaks at its hyphen. */}
        {children.split(' ').map((word, i) => (
          <Fragment key={i}>
            {i > 0 && ' '}
            <span className="inline-block max-w-full">{word}</span>
          </Fragment>
        ))}
      </code>
      <CopyButton value={children} label="command" size="sm" />
    </span>
  )
}
