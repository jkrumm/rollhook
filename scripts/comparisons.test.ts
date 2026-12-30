import { describe, expect, test } from 'bun:test'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

const root = new URL('..', import.meta.url).pathname
const guides = join(root, 'apps/marketing/src/guides')
const pages = readdirSync(guides).filter((file) => /^rollhook-vs-.+\.mdx$/.test(file))
const link = /\]\(https:\/\/[^)\s]+\)/

const read = (file: string) => readFileSync(join(guides, file), 'utf8')

const cells = (row: string) =>
  row
    .slice(1, -1)
    .split(/(?<!\\)\|/)
    .map((cell) => cell.trim())

/** The lines of the section under a level-two heading. */
function section(page: string, heading: RegExp): string {
  return page.split(/^## /m).find((part) => heading.test(part.split('\n')[0] ?? '')) ?? ''
}

/** The list under "Never claimed:" in the landing page's plan, without the rule about sources. */
const banned = (
  /^Never claimed: (.+)$/m.exec(readFileSync(join(root, 'docs/design/landing.md'), 'utf8'))?.[1] ??
  ''
)
  .split(/, (?:a comparison)/)[0]!
  .split(', ')
  .map((phrase) => phrase.replace(/^an? |["“”.]/g, ''))

describe('the comparison pages', () => {
  test('there is one for each product', () => {
    expect(pages.toSorted()).toEqual([
      'rollhook-vs-coolify.mdx',
      'rollhook-vs-docker-rollout.mdx',
      'rollhook-vs-dokploy.mdx',
      'rollhook-vs-kamal.mdx',
    ])
  })

  for (const file of pages) {
    describe(file, () => {
      const page = read(file)

      test('every table row about the other product carries a link', () => {
        const [head = [], , ...rows] = page
          .split('\n')
          .filter((line) => line.startsWith('|'))
          .map(cells)
        expect(head[1]).toBe('RollHook')
        expect(head).toHaveLength(3)
        expect(rows.length).toBeGreaterThanOrEqual(6)
        expect(rows.filter((row) => !link.test(row[2] ?? '')).map((row) => row[0])).toEqual([])
      })

      test('it names at least two things the other does better, each with its source', () => {
        const items = section(page, /is better$/)
          .split('\n')
          .filter((line) => line.startsWith('- '))
        expect(items.length).toBeGreaterThanOrEqual(2)
        expect(items.filter((item) => !link.test(item))).toEqual([])
      })

      test('it says the version and the day it was read', () => {
        expect(page).toMatch(/v\d+\.\d+(\.\d+)?\]\(https:/)
        expect(page).toMatch(/read \d{1,2} \w{3} \d{4}/)
      })

      test('it claims nothing from the never-claimed list', () => {
        expect(banned).toContain('production ready')
        expect(
          banned.filter((phrase) => page.toLowerCase().includes(phrase.toLowerCase())),
        ).toEqual([])
      })
    })
  }
})
