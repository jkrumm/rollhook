import { useFormat } from 'basalt-ui'
import { BarList, type BarListItem, type LegendEntry, type QueryStateLike } from 'basalt-ui/cards'
import tokens from '../basalt.tokens'
import type { Job } from '../api/generated/models/job'
import type { Service } from '../api/generated/models/service'
import { jobsOf } from '../lib/deploys'
import { cliName } from '../lib/services'
import { durationText } from '../lib/rows'
import { LABELS, SERVER_STEPS, stepMedians } from '../lib/steps'

const SERIES: LegendEntry[] = SERVER_STEPS.map((id) => ({
  key: id,
  label: LABELS[id],
  color: tokens.series.step[id],
}))

// The median of each step per service over the listed deploys, the slowest service first.
function itemsOf(services: readonly Service[], jobs: readonly Job[]): BarListItem[] {
  return services
    .flatMap((service): BarListItem[] => {
      const parts = stepMedians(jobsOf(service, jobs))
      const value = Object.values(parts).reduce((sum, ms) => sum + ms, 0)
      const key = `${service.project}/${service.service}`
      return value > 0 ? [{ key, label: cliName(service, services), value, parts }] : []
    })
    .toSorted((a, b) => b.value - a.value)
}

export function TimeSpent({
  services,
  jobs,
}: {
  services: QueryStateLike & { data?: readonly Service[] | undefined }
  jobs: QueryStateLike & { data?: readonly Job[] | undefined }
}) {
  const f = useFormat()
  return (
    <BarList
      title="Where the time goes"
      subtitle="Median per step"
      phase={services.data ? jobs : services}
      items={itemsOf(services.data ?? [], jobs.data ?? [])}
      series={SERIES}
      format={(ms) => durationText(ms, f)}
      empty={{ cause: 'No step times recorded yet.' }}
      bodyRows={8}
    />
  )
}
