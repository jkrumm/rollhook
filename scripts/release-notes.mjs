/**
 * semantic-release plugin: the release notes come from changie fragments, not from commit subjects.
 *
 *   generateNotes  .changes/<version>.md when it exists (semantic-release asks a second time after the
 *                  release commit), else `changie batch <version> --dry-run`, which prints and deletes nothing
 *   prepare        `changie batch <version>` (consumes the fragments and the lead), then `changie merge`
 *                  (rebuilds CHANGELOG.md); @semantic-release/git commits .changes/ and CHANGELOG.md
 *
 * semantic-release alone computes the version. A real release with no fragment is refused; a dry run says so
 * and continues. A lead, when the release has one, is .changes/unreleased/lead.md (AGENTS.md §Release).
 */
import { execFileSync } from 'node:child_process'
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

const CHANGES = '.changes'
const UNRELEASED = join(CHANGES, 'unreleased')
/** changie resolves --header-path inside the unreleased directory. */
const LEAD = 'lead.md'

/** The changie that bun installed at the version package.json pins. */
function changie(cwd, args) {
  return execFileSync(join(cwd, 'node_modules', '.bin', 'changie'), args, {
    cwd,
    encoding: 'utf8',
    maxBuffer: 16 * 1024 * 1024,
  })
}

function fragmentCount(cwd) {
  const dir = join(cwd, UNRELEASED)
  return existsSync(dir) ? readdirSync(dir).filter((name) => name.endsWith('.yaml')).length : 0
}

function leadArgs(cwd) {
  return existsSync(join(cwd, UNRELEASED, LEAD)) ? ['--header-path', LEAD] : []
}

export function generateNotes(_pluginConfig, context) {
  const { cwd, nextRelease, options, logger } = context
  const batched = join(cwd, CHANGES, `${nextRelease.version}.md`)
  if (existsSync(batched)) return readFileSync(batched, 'utf8').trim()

  if (fragmentCount(cwd) === 0) {
    const refusal = `no fragment in ${UNRELEASED}: a release needs one (bunx changie new)`
    if (!options.dryRun) throw new Error(refusal)
    logger.warn(refusal)
    return `(${refusal})`
  }
  return changie(cwd, ['batch', nextRelease.version, '--dry-run', ...leadArgs(cwd)]).trim()
}

export function prepare(_pluginConfig, context) {
  const { cwd, nextRelease } = context
  changie(cwd, ['batch', nextRelease.version, ...leadArgs(cwd)])
  changie(cwd, ['merge'])
}
