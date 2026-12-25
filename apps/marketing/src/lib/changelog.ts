/**
 * The releases of CHANGELOG.md as the page draws them. The file is written by the release (docs/release.md); its oldest
 * entries come from another tool, with other headings and a commit link after each line.
 */
import type { SiteRelease } from 'basalt-ui/static'
import { createElement, Fragment, type ReactNode } from 'react'
import { REPO } from './site'

export type Release = Omit<SiteRelease, 'summary' | 'groups'> & {
  readonly summary?: string
  readonly groups: readonly { readonly label: string; readonly items: readonly string[] }[]
}

const HEADING =
  /^#{1,2} \[?(\d+\.\d+\.\d+)\]?(?:\([^)]*\))? (?:- (\d{4}-\d{2}-\d{2})|\((\d{4}-\d{2}-\d{2})\))(?: — (.+))?$/
const LABELS: Readonly<Record<string, string>> = { 'Bug Fixes': 'Fixed', Features: 'Added' }

/** "* **scope:** text ([sha](url))" of an old entry is "scope: text". */
const plain = (line: string) =>
  line
    .replace(/^[*-] /, '')
    .replace(/ ?\(\[[0-9a-f]{7,40}\]\([^)]*\)\)/g, '')
    .replace(/,? closes \[[^\]]*#[^\]]*\]\([^)]*\)/g, '')
    .replace(/\*\*(.+?)\*\*/g, '$1')
    .trim()

export function parseChangelog(text: string): Release[] {
  const releases: Release[] = []
  for (const block of text.split(/^(?=#{1,2} \[?\d+\.\d+\.\d+)/m)) {
    const [first = '', ...rest] = block.split('\n')
    const heading = HEADING.exec(first.trim())
    if (heading === null) continue
    const [, version = '', dashed, bracketed, title] = heading
    const [lead = '', ...sections] = rest.join('\n').split(/^### /m)
    const summary = lead.trim()
    releases.push({
      version,
      date: dashed ?? bracketed ?? '',
      href: `${REPO}/releases/tag/v${version}`,
      ...(title !== undefined && { title }),
      ...(summary !== '' && { summary }),
      groups: sections.map((section) => {
        const [label = '', ...lines] = section.split('\n')
        return {
          label: LABELS[label.trim()] ?? label.trim(),
          items: lines.filter((line) => /^[*-] /.test(line)).map(plain),
        }
      }),
    })
  }
  return releases
}

/** `inline` as a component, for a page's own markup. */
export const Inline = ({ text }: { text: string }) => inline(text)

/** Code spans and addresses of a line as elements, the rest as text. */
export function inline(text: string): ReactNode {
  const parts = text.split(/(`[^`]+`|https?:\/\/[^\s),]+[^\s),.])/)
  return createElement(
    Fragment,
    null,
    ...parts.map((part, i) => {
      if (i % 2 === 0) return part
      return part.startsWith('`')
        ? createElement('code', { key: i }, part.slice(1, -1))
        : createElement('a', { key: i, href: part }, part.replace(/^https?:\/\//, ''))
    }),
  )
}
