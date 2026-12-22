import { Alert } from 'basalt-ui/ui/alert'
import { Button } from 'basalt-ui/ui/button'
import type { Fault } from '../lib/services'
import { Command } from './Command'

// What is not fine, each with its reason and the command that says more.
export function Faults({
  faults,
  onOpen,
}: {
  faults: readonly Fault[]
  onOpen: (id: string) => void
}) {
  return faults.map(({ key, name, why, command, jobId }) => (
    <Alert key={key} tone="bad" title={faults.length > 1 ? name : undefined}>
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2">
        <p className="min-w-0 wrap-anywhere">{why}</p>
        <div className="flex min-w-0 flex-wrap items-center gap-3">
          <Command>{command}</Command>
          {jobId && (
            <Button size="sm" onClick={() => onOpen(jobId)}>
              Open deploy
            </Button>
          )}
        </div>
      </div>
    </Alert>
  ))
}
