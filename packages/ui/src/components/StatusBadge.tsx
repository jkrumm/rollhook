import type { JobStatus } from '../types'
import { cn } from '../lib/utils'

const statusConfig: Record<JobStatus, { label: string; className: string }> = {
  queued: { label: 'queued', className: 'bg-(color:--basalt-warn)/15 text-(color:--basalt-warn)' },
  running: {
    label: 'running',
    className: 'bg-(color:--basalt-brand)/15 text-(color:--basalt-brand) animate-pulse',
  },
  success: {
    label: 'success',
    className: 'bg-(color:--basalt-good)/15 text-(color:--basalt-good)',
  },
  failed: { label: 'failed', className: 'bg-(color:--basalt-bad)/15 text-(color:--basalt-bad)' },
}

interface StatusBadgeProps {
  status: JobStatus
  className?: string
}

export function StatusBadge({ status, className }: StatusBadgeProps) {
  const { label, className: statusClass } = statusConfig[status]
  return (
    <span
      className={cn(
        'inline-flex items-center rounded px-1.5 py-0.5 text-xs font-medium',
        statusClass,
        className,
      )}
    >
      {label}
    </span>
  )
}
