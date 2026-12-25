/**
 * semantic-release plugin: the release notes come from changie fragments, not from commit subjects.
 *
 *   generateNotes  .changes/<version>.md when it exists (semantic-release asks a second time after the
 *                  release commit), else `changie batch <version> --dry-run`, which prints and deletes nothing
 *   prepare        `changie batch <version>` (consumes the fragments and the lead; skipped when a run that never
 *                  tagged already committed the file), then `changie merge` (rebuilds CHANGELOG.md);
 *                  @semantic-release/git commits .changes/ and CHANGELOG.md
 *
 * semantic-release alone computes the version. A real release with no fragment is refused; a dry run says so
 * and continues. A lead, when the release has one, is .changes/unreleased/lead.md (AGENTS.md §Deploy); its
 * first line may be `# <title>`, which moves onto the version heading as `## 1.2.0 - 2026-12-02 — <title>`
 * (the GitHub release name comes from that heading, .releaserc.json) and stays out of the lead text.
 */
import { execFileSync } from 'node:child_process'
import { existsSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const CHANGES = '.changes'
const UNRELEASED = join(CHANGES, 'unreleased')
const LEAD = 'lead.md'
/** The lead without its title line; changie resolves --header-path inside the unreleased directory and consumes the file. */
const LEAD_TEXT = '.lead-text.md'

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

/** The lead's `# <title>` line and the text under it; either may be missing, and so may the lead. */
function readLead(cwd) {
  const path = join(cwd, UNRELEASED, LEAD)
  const lead = existsSync(path) ? readFileSync(path, 'utf8').trim() : ''
  const titled = /^# (.+)\n?/.exec(lead)
  return {
    title: titled?.[1]?.trim() || undefined,
    text: (titled ? lead.slice(titled[0].length) : lead).trim(),
  }
}

/** `changie batch <version>` with the lead's text as the header; its title is added to the version heading. */
function batch(cwd, version, extraArgs) {
  const { title, text } = readLead(cwd)
  const textPath = join(cwd, UNRELEASED, LEAD_TEXT)
  if (text) writeFileSync(textPath, `${text}\n`)
  try {
    const notes = changie(cwd, [
      'batch',
      version,
      ...extraArgs,
      ...(text ? ['--header-path', LEAD_TEXT] : []),
    ])
    return { notes, title }
  } finally {
    rmSync(textPath, { force: true })
  }
}

/** The title after the day on the first line, the version heading. */
function withTitle(notes, title) {
  if (!title) return notes
  const [heading = '', ...rest] = notes.split('\n')
  return [`${heading.trimEnd()} — ${title}`, ...rest].join('\n')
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
  const { notes, title } = batch(cwd, nextRelease.version, ['--dry-run'])
  return withTitle(notes.trim(), title)
}

const isAbove = (a, b) => a.localeCompare(b, 'en', { numeric: true }) > 0

/** A versioned file above the last release that is not the next version: committed and never tagged. */
function lostVersion(cwd, last, next) {
  if (!last) return undefined
  return readdirSync(join(cwd, CHANGES))
    .map((name) => /^(\d+\.\d+\.\d+)\.md$/.exec(name)?.[1])
    .find((version) => version && version !== next && isAbove(version, last))
}

/** Why fragments cannot be released on top of a version file that never got its tag, and the way out. */
function untagged(version) {
  return new Error(
    `${CHANGES}/${version}.md exists and ${UNRELEASED} has new fragments: in one commit, remove that file and restore what the release commit deleted from ${UNRELEASED}, fragments and lead.md`,
  )
}

export function prepare(_pluginConfig, context) {
  const { cwd, lastRelease, nextRelease } = context
  const lost = lostVersion(cwd, lastRelease?.version, nextRelease.version)
  if (lost) throw untagged(lost)
  const batched = join(cwd, CHANGES, `${nextRelease.version}.md`)
  // A release commit reached master without its tag: the notes are published as they are, so fragments added
  // since would be left out of them.
  if (!existsSync(batched)) {
    const { title } = batch(cwd, nextRelease.version, [])
    // changie consumed the fragments and the lead text; the lead itself, title line included, goes with them
    rmSync(join(cwd, UNRELEASED, LEAD), { force: true })
    // the versioned file is what CHANGELOG.md is merged from and what the second generateNotes reads
    writeFileSync(batched, withTitle(readFileSync(batched, 'utf8'), title))
  } else if (fragmentCount(cwd) > 0) {
    throw untagged(nextRelease.version)
  }
  changie(cwd, ['merge'])
}
