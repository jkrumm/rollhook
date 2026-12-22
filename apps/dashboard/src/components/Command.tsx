import { CopyButton } from 'basalt-ui/ui/copy-button'

export function Command({ children }: { children: string }) {
  return (
    <span className="flex min-w-0 items-center gap-1">
      <code className="min-w-0 font-mono text-sm wrap-anywhere">{children}</code>
      <CopyButton value={children} label="command" size="sm" />
    </span>
  )
}
