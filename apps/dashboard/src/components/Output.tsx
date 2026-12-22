import { Heading } from 'basalt-ui/page'
import { Card } from 'basalt-ui/ui/card'
import { CopyButton } from 'basalt-ui/ui/copy-button'

// Printed lines of a server or a container. They wrap: a phone reads them without scrolling sideways.
export function Output({ title, lines }: { title: string; lines: readonly string[] }) {
  const text = lines.join('\n')
  return (
    <section className="flex min-w-0 flex-col gap-2">
      <div className="flex items-center justify-between gap-3">
        <Heading level={3}>{title}</Heading>
        <CopyButton value={text} label={title} size="sm" />
      </div>
      <Card>
        <pre className="font-mono text-xs whitespace-pre-wrap wrap-anywhere">{text}</pre>
      </Card>
    </section>
  )
}
