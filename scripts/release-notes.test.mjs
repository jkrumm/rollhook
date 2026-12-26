import { afterAll, describe, expect, it } from 'bun:test'
import {
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { runInNewContext } from 'node:vm'
import { generateNotes, prepare } from './release-notes.mjs'

const ROOT = join(import.meta.dirname, '..')
const VERSION = '1.2.0'
const HEADING = /^## 1\.2\.0 - \d{4}-\d{2}-\d{2}/
const dirs = []

afterAll(() => {
  for (const dir of dirs) rmSync(dir, { recursive: true, force: true })
})

/** A throwaway checkout holding one fragment and, when given, a lead; changie is the repo's own. */
function release(lead) {
  const cwd = mkdtempSync(join(tmpdir(), 'release-notes-'))
  dirs.push(cwd)
  cpSync(join(ROOT, '.changie.yaml'), join(cwd, '.changie.yaml'))
  mkdirSync(join(cwd, '.changes', 'unreleased'), { recursive: true })
  cpSync(join(ROOT, '.changes', 'header.tpl.md'), join(cwd, '.changes', 'header.tpl.md'))
  symlinkSync(join(ROOT, 'node_modules'), join(cwd, 'node_modules'))
  writeFileSync(
    join(cwd, '.changes', 'unreleased', 'Fixed-20261201-120000.yaml'),
    'kind: Fixed\nbody: A fix\ntime: 2026-12-01T12:00:00.000000+01:00\n',
  )
  if (lead !== undefined) writeFileSync(join(cwd, '.changes', 'unreleased', 'lead.md'), lead)
  const logger = { warn() {} }
  return { cwd, context: { cwd, nextRelease: { version: VERSION }, options: {}, logger } }
}

/** The GitHub release name .releaserc.json's template gives these notes: lodash's `<%= %>` over the same data. */
function releaseName(notes) {
  const config = JSON.parse(readFileSync(join(ROOT, '.releaserc.json'), 'utf8'))
  const github = config.plugins.find((p) => Array.isArray(p) && p[0] === '@semantic-release/github')
  const source = github?.[1]?.releaseNameTemplate
  if (!source)
    throw new Error('.releaserc.json sets no releaseNameTemplate for @semantic-release/github')
  if (source.includes('${')) throw new Error('this renderer reads <%= %> only')
  return source.replace(/<%=([\s\S]+?)%>/g, (_, expression) =>
    runInNewContext(expression, { nextRelease: { notes } }),
  )
}

/** The notes after the version heading. */
const afterHeading = (notes) => notes.split('\n').slice(1).join('\n')

describe('a release commit that reached master without its tag', () => {
  it('publishes the committed notes without batching the version again', () => {
    const { cwd, context } = release('# A title\n\nThe lead text.')
    prepare({}, context)
    const path = join(cwd, '.changes', `${VERSION}.md`)
    const batched = readFileSync(path, 'utf8')
    const changelog = readFileSync(join(cwd, 'CHANGELOG.md'), 'utf8')

    prepare({}, context)

    expect(readFileSync(path, 'utf8')).toBe(batched)
    expect(readFileSync(join(cwd, 'CHANGELOG.md'), 'utf8')).toBe(changelog)
  })

  it('refuses fragments that arrived since', () => {
    const { cwd, context } = release()
    prepare({}, context)
    writeFileSync(
      join(cwd, '.changes', 'unreleased', 'Fixed-20261202-120000.yaml'),
      'kind: Fixed\nbody: Another fix\ntime: 2026-12-02T12:00:00.000000+01:00\n',
    )
    expect(() => prepare({}, context)).toThrow('has new fragments')
  })
})

describe('a version committed and never tagged, below the next one', () => {
  const lost = (last, committed, next) => {
    const { cwd, context } = release()
    prepare({}, { ...context, lastRelease: { version: last }, nextRelease: { version: committed } })
    const fragment = join(cwd, '.changes', 'unreleased', 'Added-20261202-120000.yaml')
    const body = 'kind: Added\nbody: A feature\ntime: 2026-12-02T12:00:00.000000+01:00\n'
    writeFileSync(fragment, body)
    const run = () =>
      prepare({}, { ...context, lastRelease: { version: last }, nextRelease: { version: next } })
    return { cwd, fragment, body, run }
  }

  it('refuses, names the file and leaves the fragment', () => {
    const { cwd, fragment, body, run } = lost('1.33.0', '1.33.1', '1.34.0')
    expect(run).toThrow('.changes/1.33.1.md exists')
    expect(readFileSync(fragment, 'utf8')).toBe(body)
    expect(existsSync(join(cwd, '.changes', '1.34.0.md'))).toBe(false)
  })

  it('compares the versions as numbers', () => {
    expect(lost('1.9.0', '1.10.0', '1.11.0').run).toThrow('.changes/1.10.0.md exists')
  })
})

describe('a release without a fragment', () => {
  it('is refused', () => {
    const { cwd, context } = release()
    rmSync(join(cwd, '.changes', 'unreleased', 'Fixed-20261201-120000.yaml'))
    expect(() => generateNotes({}, context)).toThrow('a release needs one')
  })
})

describe('release title', () => {
  it('puts the lead title on the version heading, out of the body, and names the release by it', () => {
    const { context } = release('# A title\n\nThe lead text.')
    const notes = generateNotes({}, context)
    expect(notes.split('\n')[0]).toMatch(new RegExp(`${HEADING.source} — A title$`))
    expect(notes).not.toContain('# A title\n')
    expect(notes.split('\n')[1]).toBe('The lead text.')
    expect(releaseName(notes)).toBe('v1.2.0 — A title')
  })

  it('keeps the bare heading and the tag name for a lead without a title', () => {
    const { context } = release('The lead text.')
    const notes = generateNotes({}, context)
    expect(notes.split('\n')[0]).toMatch(new RegExp(`${HEADING.source}$`))
    expect(notes.split('\n')[1]).toBe('The lead text.')
    expect(releaseName(notes)).toBe('v1.2.0')
  })

  it('keeps the bare heading and the tag name for a release without a lead', () => {
    const { context } = release()
    const notes = generateNotes({}, context)
    expect(notes.split('\n')[0]).toMatch(new RegExp(`${HEADING.source}$`))
    expect(releaseName(notes)).toBe('v1.2.0')
  })

  it('does not take a title alone for lead text', () => {
    const bare = generateNotes({}, release().context)
    const notes = generateNotes({}, release('# A title\n').context)
    expect(notes.split('\n')[0]).toMatch(new RegExp(`${HEADING.source} — A title$`))
    expect(afterHeading(notes)).toBe(afterHeading(bare))
    expect(releaseName(notes)).toBe('v1.2.0 — A title')
  })

  it('files the title in the versioned notes and the changelog, and republishes it', () => {
    const { cwd, context } = release('# A title\n\nThe lead text.')
    const dryRun = generateNotes({}, context)
    prepare({}, context)

    const batched = readFileSync(join(cwd, '.changes', `${VERSION}.md`), 'utf8')
    expect(batched.split('\n')[0]).toMatch(new RegExp(`${HEADING.source} — A title$`))
    expect(batched).not.toContain('# A title\n')
    expect(readFileSync(join(cwd, 'CHANGELOG.md'), 'utf8')).toContain(batched.split('\n')[0])
    // the lead and its title line are consumed with the fragments
    expect(existsSync(join(cwd, '.changes', 'unreleased', 'lead.md'))).toBe(false)
    expect(existsSync(join(cwd, '.changes', 'unreleased', 'Fixed-20261201-120000.yaml'))).toBe(
      false,
    )
    // semantic-release asks for the notes again after the release commit
    expect(generateNotes({}, context)).toBe(dryRun)
  })
})
