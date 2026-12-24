import { useFormat } from 'basalt-ui'
import type { QueryStateLike } from 'basalt-ui/cards'
import { PageSummary } from 'basalt-ui/page'
import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'
import { medianDuration } from '../lib/deploys'
import { durationText } from '../lib/rows'
import { type Fault, headline } from '../lib/services'
import { isDown } from '../queries/is-down'

type Loaded<T> = QueryStateLike & { data?: readonly T[] | undefined; refetch: () => unknown }

// The answer of the page: is production fine.
export function Summary({
  services,
  jobs,
  faults,
  docker,
}: {
  services: Loaded<Service>
  jobs: Loaded<Job>
  faults: readonly Fault[]
  docker: unknown
}) {
  const f = useFormat()
  if (isDown(services) && services.data === undefined)
    return docker === 'unreachable' ? (
      <PageSummary
        sentence="RollHook cannot reach Docker"
        facts={['Check its socket mount or DOCKER_HOST']}
      />
    ) : (
      <PageSummary sentence="Could not tell whether production is fine" />
    )
  if (services.data === undefined || (jobs.data === undefined && !isDown(jobs)))
    return <PageSummary phase="loading" facts={[]} />

  const deploys = jobs.data ?? []
  const oldest = deploys.at(-1)
  const failed = deploys.filter((job) => job.status === 'failed').length
  const usual = medianDuration(deploys)
  return (
    <PageSummary
      sentence={headline(services.data, faults)}
      facts={[
        oldest && `${deploys.length} deploys since ${f.date(new Date(oldest.created_at), 'day')}`,
        failed > 0 && `${failed} failed`,
        usual !== undefined && `median ${durationText(usual, f)}`,
      ]}
    />
  )
}
