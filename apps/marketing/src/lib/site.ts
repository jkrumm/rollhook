import type { SiteLink, SiteLinkGroup } from 'basalt-ui/static'
import { createFormat } from 'basalt-ui'

export const REPO = 'https://github.com/jkrumm/rollhook'
const ACTION = 'https://github.com/jkrumm/rollhook-action'
export const AUTHOR = { href: 'https://jkrumm.com', name: 'Johannes Krumm' } as const
/** Who a guide is by, in its article data: the product, not a person. */
export const AUTHORS = [
  { type: 'Organization' as const, name: 'RollHook', url: 'https://rollhook.com' },
]
export const GUIDES = {
  title: 'Docker Compose deploy guides',
  description:
    'How to update Docker Compose apps on one server without dropping requests, with tested commands, and dated comparisons with other tools.',
}
const format = createFormat({ locale: 'en-GB' })
export const formatDay = (date: Date) => format.date(date)
export const TAGLINE = 'Rolling zero-downtime Docker Compose deployments.'

/** Marks the link to the page itself, else, on a docs page, the first link into the docs. */
export function current(links: readonly SiteLink[], pathname: string): SiteLink[] {
  const here =
    links.find((link) => link.href === pathname) ??
    (pathname.startsWith('/docs/')
      ? links.find((link) => link.href.startsWith('/docs/'))
      : undefined)
  return links.map((link) => ({ ...link, current: link === here }))
}

export const NAV: readonly SiteLink[] = [
  { href: '/docs/introduction', label: 'Docs' },
  { href: '/docs/agents', label: 'Agents' },
  { href: '/changelog', label: 'Changelog' },
]

export const PRIMARY: SiteLink = { href: '/docs/quickstart', label: 'Get started' }

export const FOOTER: readonly SiteLinkGroup[] = [
  {
    title: 'Start',
    links: [
      { href: '/docs/introduction', label: 'Introduction' },
      { href: '/docs/quickstart', label: 'Quickstart' },
      { href: '/guides/zero-downtime-docker-compose', label: 'Zero-downtime guide' },
      {
        href: '/guides/docker-compose-rolling-update-without-swarm',
        label: 'Updates without Swarm',
      },
      { href: '/guides', label: 'Compare with other tools' },
      { href: '/docs/ship', label: 'Ways to ship' },
      { href: '/docs/github-actions', label: 'GitHub Actions' },
      { href: '/docs/troubleshooting', label: 'Troubleshooting' },
    ],
  },
  {
    title: 'Agents',
    links: [
      { href: '/docs/agents', label: 'Coding agents' },
      { href: '/llms.txt', label: 'llms.txt' },
      { href: '/.well-known/agent-skills/rollhook/SKILL.md', label: 'Agent skill' },
    ],
  },
  {
    title: 'Reference',
    links: [
      { href: '/docs/cli', label: 'Command line' },
      { href: '/docs/settings', label: 'Settings' },
      { href: '/docs/api', label: 'HTTP API' },
      { href: '/docs/rollback', label: 'Roll back' },
      { href: '/docs/server', label: 'Run the server' },
    ],
  },
  {
    title: 'Project',
    links: [
      { href: REPO, label: 'GitHub' },
      { href: ACTION, label: 'GitHub Action' },
      { href: '/changelog', label: 'Changelog' },
    ],
  },
]

export const ICONS = {
  ico: '/favicon.ico',
  svg: '/favicon.svg',
  appleTouch: '/apple-touch-icon.png',
  manifest: '/site.webmanifest',
} as const

/** What the home page's structured data says the product is. */
export const PRODUCT = {
  name: 'RollHook',
  type: 'SoftwareApplication',
  applicationCategory: 'DeveloperApplication',
  sameAs: [REPO],
} as const

export const LABELS = {
  nav: 'Main',
  menu: 'Menu',
  skip: 'Skip to content',
  scheme: 'Color scheme',
  schemes: { light: 'Light', dark: 'Dark', auto: 'System' },
  copy: 'Copy code',
  copied: 'Copied',
  toc: 'On this page',
  changes: 'All changes',
  feed: 'Follow the releases by feed',
  home: 'Home',
  docs: 'Docs',
  guides: 'Guides',
  checked: 'Commands and sources checked',
  forAgents: 'For agents',
  pages: 'Pages',
  previous: 'Previous',
  next: 'Next',
  search: {
    label: 'Search',
    placeholder: 'Search the docs',
    closeLabel: 'Close search',
    allLabel: 'All',
    typeLabels: { docs: 'Docs' },
    emptyLabel: 'No page matches.',
    resultsLabel: 'Results',
    loadingLabel: 'Searching',
    errorLabel: 'Search could not load.',
  },
} as const
