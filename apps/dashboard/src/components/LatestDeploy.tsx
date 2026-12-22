import { useFormat, useNow } from 'basalt-ui'
import { CardFigure, type FrameFigure, type QueryStateLike } from 'basalt-ui/cards'
import { Card, CardBand, CardPhase, Inset } from 'basalt-ui/ui/card'
import { Skeleton } from 'basalt-ui/ui/skeleton'
import type { Job } from '../api/generated/models/job'
import {
  durationOf,
  isBusy,
  jobVerdict,
  leadJob,
  nameOf,
  tagOf,
  usualDuration,
} from '../lib/deploys'
import { useJobLog } from '../lib/job-log'
import { durationDelta, durationFigure, usualPill } from '../lib/rows'
import { stepsOf } from '../lib/steps'
import { DeploySteps } from './DeploySteps'

const TITLE = 'Latest deploy'

// The figure and the six steps before they arrive, at their height.
function Loading() {
  return (
    <div className="flex flex-col gap-4">
      <div className="text-sm">
        <Skeleton className="w-24" />
      </div>
      <Skeleton className="w-40" height={30} />
      <div className="flex flex-col gap-3">
        {['queue', 'check', 'image', 'start', 'health', 'drain'].map((step) => (
          <Skeleton key={step} height={20} />
        ))}
      </div>
    </div>
  )
}

function Deploy({ job, jobs }: { job: Job; jobs: readonly Job[] }) {
  const f = useFormat()
  const busy = isBusy(job.status)
  const now = useNow(busy ? 1_000 : 60_000)
  const { lines } = useJobLog(job.id)
  const ms = busy ? Math.max(0, now - Date.parse(job.created_at)) : durationOf(job)
  const usual = usualDuration(job, jobs)
  const figure: FrameFigure = {
    label: nameOf(job),
    ...durationFigure(ms, f),
    // A deploy that still runs is neither late nor early: its base stands without a difference.
    delta: busy ? usualPill(usual, f) : durationDelta(ms, usual, f),
    status: jobVerdict(job),
    period: tagOf(job.image_tag),
    periodMono: true,
  }

  return (
    <div className="flex flex-col gap-4">
      <CardFigure figure={figure} />
      <DeploySteps steps={stepsOf(lines, job.status, now)} />
    </div>
  )
}

export function LatestDeploy({
  jobs,
  onOpen,
}: {
  jobs: QueryStateLike & { data?: readonly Job[] | undefined }
  onOpen: (id: string) => void
}) {
  const job = leadJob(jobs.data ?? [])
  return (
    <Card flush data-shot="latest-deploy" data-shot-absent="empty">
      <CardBand
        title={TITLE}
        actions={[
          {
            id: 'open',
            label: 'Open log',
            enabled: () => job !== undefined,
            run: () => job && onOpen(job.id),
          },
        ]}
      />
      <Inset>
        <CardPhase
          phase={jobs}
          label="the latest deploy"
          skeleton={<Loading />}
          empty={{ cause: 'No deploy yet.' }}
        >
          {job && jobs.data && <Deploy key={job.id} job={job} jobs={jobs.data} />}
        </CardPhase>
      </Inset>
    </Card>
  )
}
