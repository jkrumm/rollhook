import { useQuery } from '@tanstack/react-query'
import { CodeBlock } from 'basalt-ui/content'
import { Heading } from 'basalt-ui/page'
import { Sheet, SheetContent } from 'basalt-ui/ui/sheet'
import { Status } from 'basalt-ui/ui/status'
import { useJobLog } from '../lib/job-log'
import { jobVerdict, tagOf } from '../lib/rows'
import { containerLogQuery, jobQuery } from '../queries/deploys'

function JobDetail({ id }: { id: string }) {
  const job = useQuery(jobQuery(id))
  const log = useJobLog(id)
  const failure = job.data?.failure
  const container = useQuery({ ...containerLogQuery(id), enabled: !!failure?.container })
  const verdict = job.data ? jobVerdict(job.data) : undefined

  return (
    <div className="flex flex-col gap-4">
      {verdict && <Status tone={verdict.tone}>{verdict.label}</Status>}
      {failure && (
        <p>
          {failure.message} {failure.hint}
        </p>
      )}
      {container.data && (
        <>
          <Heading level={3}>Container output</Heading>
          <CodeBlock code={container.data} />
        </>
      )}
      <Heading level={3}>Log</Heading>
      <CodeBlock code={log.lines.join('\n')} settled={log.done} />
    </div>
  )
}

export function JobSheet({ id, onClose }: { id: string | null; onClose: () => void }) {
  const job = useQuery({ ...jobQuery(id ?? ''), enabled: !!id })
  const title = job.data ? (job.data.service ?? job.data.app) : 'Deploy'
  const tag = job.data ? tagOf(job.data.image_tag) : undefined

  return (
    <Sheet open={!!id} onOpenChange={(open) => !open && onClose()}>
      <SheetContent title={title} tag={tag}>
        {id && <JobDetail key={id} id={id} />}
      </SheetContent>
    </Sheet>
  )
}
