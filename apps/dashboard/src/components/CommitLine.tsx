import { useFormat } from 'basalt-ui'
import type { Job } from '../api/generated/models/job'
import { shortSha } from '../lib/deploys'
import { age } from '../lib/rows'

// Who made the commit, how long ago it was deployed, and the way to it.
export function CommitLine({ job, now }: { job: Job; now: number }) {
  const f = useFormat()
  const { author, sha, url } = job.commit ?? {}
  const short = sha && shortSha(sha)
  return (
    <p className="flex flex-wrap items-center gap-x-3 text-xs text-muted-foreground">
      {author && <span>{author}</span>}
      <span>{age(job.created_at, f, now)}</span>
      {short &&
        (url?.startsWith('https://') ? (
          <a
            className="inline-flex min-h-6 items-center font-mono underline"
            href={url}
            target="_blank"
            rel="noreferrer"
          >
            {short}
          </a>
        ) : (
          <span className="font-mono">{short}</span>
        ))}
    </p>
  )
}
