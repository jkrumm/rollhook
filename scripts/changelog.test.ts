import { describe, expect, test } from 'bun:test'
import { readdirSync, readFileSync } from 'node:fs'
import { parseChangelog } from '../apps/marketing/src/lib/changelog'

const root = new URL('..', import.meta.url).pathname
const releases = parseChangelog(readFileSync(`${root}CHANGELOG.md`, 'utf8'))

describe('the changelog page', () => {
  test('has every release the repository has notes of, once', () => {
    const notes = readdirSync(`${root}.changes`)
      .map((file) => /^(\d+\.\d+\.\d+)\.md$/.exec(file)?.[1])
      .filter((version) => version !== undefined)
    expect(releases.map((release) => release.version).toSorted()).toEqual(notes.toSorted())
  })

  test('is newest first, and each release has a day and a change', () => {
    const days = releases.map((release) => String(release.date))
    expect(days).toEqual(days.toSorted().toReversed())
    for (const { version, date, groups } of releases) {
      expect([version, date]).toEqual([version, expect.stringMatching(/^\d{4}-\d{2}-\d{2}$/)])
      expect([version, groups.flatMap((group) => group.items).length > 0]).toEqual([version, true])
    }
  })

  test('drops the reference an old entry closes, whatever it names', () => {
    const forms = ['#27272a', 'hi#signal', 'hi#level', '#1e1f25']
    const [release] = parseChangelog(
      [
        '# [1.10.0](https://example.com/compare) (2026-03-17)',
        '',
        '### Features',
        '',
        ...forms.map(
          (form) =>
            `* serve it ([eea6ade](https://example.com/commit/eea6ade)), closes [${form}](https://example.com/issues/1)`,
        ),
      ].join('\n'),
    )
    expect(release?.groups[0]?.items).toEqual(forms.map(() => 'serve it'))
  })

  test('reads both formats', () => {
    const [now, old] = parseChangelog(
      [
        '# Changelog',
        '',
        '## 1.24.0 - 2026-12-10 — A title',
        'A lead.',
        '',
        '### Fixed',
        '',
        '* Runs `rollhook why`.',
        '# [1.10.0](https://example.com/compare) (2026-03-17)',
        '',
        '### Features',
        '',
        '* **dashboard:** serve it ([eea6ade](https://example.com/commit/eea6adeea27dddb30a56601efc8d7309e636c40f))',
      ].join('\n'),
    )
    expect(now).toMatchObject({
      version: '1.24.0',
      title: 'A title',
      summary: 'A lead.',
      groups: [{ label: 'Fixed', items: ['Runs `rollhook why`.'] }],
    })
    expect(old).toMatchObject({
      version: '1.10.0',
      date: '2026-03-17',
      groups: [{ label: 'Added', items: ['dashboard: serve it'] }],
    })
  })
})
