/** Every word of the page. A fact has its source in docs/design/landing.md; the log and output lines are RollHook's own. */
import { BROKEN, SERVICE, versionAt } from './roll'

export const DOCS = {
  start: '/docs/quickstart',
  ship: '/docs/ship',
  api: '/docs/api',
  agents: '/docs/agents',
  how: '/docs/how-it-works',
  compose: '/docs/compose-file',
  actions: '/docs/github-actions',
  tokens: '/docs/tokens',
  cli: '/docs/cli',
  rollback: '/docs/rollback',
  monitoring: '/docs/monitoring',
} as const

const TEST = 'https://github.com/jkrumm/rollhook/blob/master/e2e/tests/zero-downtime.test.ts'
const METHOD = 'https://github.com/jkrumm/rollhook/blob/master/e2e/bench/README.md'

export const META = {
  title: 'RollHook | Rolling zero-downtime Docker Compose deployments',
  description:
    'One command or one workflow step ships your app to your own server. The new container starts beside the old one and takes the traffic when it is healthy.',
}

export const CTA = { start: 'Get started', prompt: 'Copy the setup prompt', copied: 'Copied' }

export const HERO = {
  /** In parts: `zero-downtime` keeps its two halves on one line. */
  title: ['Rolling ', 'zero-downtime', ' Docker Compose deployments'],
  text: 'One command ships your app to your own server. The new container starts beside the old one and takes the traffic when it is healthy.',
}

export const STAGE = {
  label: 'A rolling deploy',
  from: 'Requests',
  host: `${SERVICE}.example.com`,
  answered: 'answered in this demo',
  failed: 'failed',
  note: 'Demo. Time runs faster here.',
  ways: 'Ship from',
  ship: 'Ship it',
  shipBroken: 'Ship a broken version',
  copy: 'Copy',
  more: 'Read more',
  queued: 'Queued. RollHook runs one deploy at a time.',
  pause: 'Pause the demo',
  resume: 'Run the demo',
  server: 'RollHook',
  log: 'deploy log',
  health: { watched: 'Healthcheck', passed: 'Healthcheck passed', failed: 'Healthcheck failed' },
  states: {
    starting: 'Starting',
    healthy: 'Healthy',
    serving: 'Serving',
    draining: 'Draining',
    unhealthy: 'Unhealthy',
    gone: 'Removed',
  },
  live: (version: string) => `Version ${version} serves now. No request failed.`,
  kept: (version: string) =>
    `Version ${version} never got healthy and was removed. No request failed.`,
}

export const COMPARE = {
  title: 'No gap between versions',
  figure: (sent: string) => `of ${sent} requests failed`,
  load: (rate: number, boot: number, runs: number, day: string) =>
    `Measured on ${day}: ${rate} requests a second during one deploy, behind Traefik on one host, to an app that takes ${boot} s to start and drains for 3 s. Medians of ${runs} runs.`,
  method: { href: METHOD, label: 'How it was measured' },
  before: {
    command: 'docker compose up -d',
    text: 'Compose stops the old container first, so requests fail until the new one is up.',
    label: 'Nothing answers',
  },
  after: {
    command: `rollhook ship ${SERVICE}`,
    text: 'The old container serves until the new one is healthy. A version that never gets healthy is removed.',
  },
  old: versionAt(0).version,
  next: versionAt(1).version,
  more: { href: DOCS.how, label: 'How it works' },
}

export const SETUP = {
  title: 'One step in your workflow',
  joint:
    'The compose file needs a healthcheck and one label. RollHook finds the service by its image.',
  copyWorkflow: 'Copy the workflow file',
  copyCompose: 'Copy the compose file',
  more: [
    { href: DOCS.actions, label: 'GitHub Actions' },
    { href: DOCS.compose, label: 'The compose file' },
  ],
}

export const BENTO = {
  title: 'Rollback, alerts and traces',
  rollback: {
    title: 'Rollback',
    text: 'One command returns to an earlier version. Five images stay on the host.',
    command: `rollhook rollback ${SERVICE} --wait`,
    versions: ['e6a90b3', '4e1d7c0', '9f2c1ab', 'c83a5d2', '17be6f4'],
    live: 'Serving',
  },
  notify: {
    title: 'Notifications',
    text: 'ntfy or a webhook when a deploy ends.',
    sent: [
      { title: `Deployed ${SERVICE}`, text: `${SERVICE}:${versionAt(1).version}`, good: true },
      { title: `Deployment failed: ${SERVICE}`, text: `${SERVICE}:${BROKEN.version}`, good: false },
    ],
  },
  push: {
    title: 'Push without a registry',
    text: 'docker push goes straight into Docker.',
    to: 'Docker',
    host: 'on your host',
    images: [versionAt(1).version, versionAt(0).version],
  },
  why: {
    title: 'Why a deploy failed',
    text: 'One command returns the failure, a hint, the job log and what the app printed.',
    command: `rollhook why ${SERVICE}`,
    rows: [
      ['Failure', `rolling deploy failed: container ${BROKEN.id} became unhealthy`],
      [
        'Hint',
        'The new container started but its healthcheck failed: read its own output with rollhook logs 6f1d2c9e --container',
      ],
      ['Job log', `[rollout] Rollback: stopping new container ${BROKEN.id}`],
      ['App', 'Error: DATABASE_URL is not set'],
    ],
  },
  trace: {
    title: 'One trace per deploy',
    text: 'OpenTelemetry, a span for each step.',
    label: 'Trace of a deploy',
  },
  size: {
    title: 'Download size',
    rows: [
      { label: 'Server image', value: '24 MB', size: 24 },
      { label: 'Command line', value: '4 MB', size: 4 },
    ],
  },
}

export const AGENT = {
  title: 'Your agent sets it up',
  text: 'Paste the prompt. It asks for your server and writes the two files.',
  copy: 'Copy the prompt',
  loop: {
    label: 'An agent ships a version, checks it and reads why it failed',
    push: 'edit',
    deploy: `rollhook ship ${SERVICE}`,
    verify: 'rollhook verify',
    why: 'rollhook why',
    ok: 'exit 0',
    bad: 'exit 1',
    fix: 'fix and ship again',
  },
  facts: [
    {
      title: 'Scoped tokens',
      text: 'Three scopes: read, operate and push. An agent that only checks needs read.',
      code: 'rollhook token create --scope read --ttl 720h',
    },
    {
      title: 'Errors with a next step',
      text: 'Fixed exit codes, and one line that names the command to run next.',
      code: '{"code":4,"next":"rollhook status"}',
    },
    {
      title: 'A skill',
      text: 'The whole workflow as a file your agent reads.',
      code: 'npx skills add jkrumm/rollhook',
    },
  ],
  more: { href: DOCS.agents, label: 'Set up an agent' },
}

export const SCREEN = {
  title: 'One screen',
  text: 'It shows what runs, what was deployed and why a deploy failed.',
  alt: 'The RollHook dashboard: eight services, the deploy that runs now with its steps, and a failed deploy with its reason and the next command',
  demo: {
    label: 'Open the demo',
    href: '/demo',
    note: 'Dashboard in your browser, on recorded data.',
    frame: 'The RollHook dashboard, running on recorded data',
  },
}

export const RELEASE = {
  title: 'Latest release',
  all: 'Changelog',
}

export const PROOF = {
  title: 'Measured on my server',
  median: 'median deploy',
  row: 'deploys in a row without a failure',
  range: 'fastest and slowest',
  unit: 's',
  to: 'to',
  from: '19 December 2026',
  until: '22 December 2026',
  key: (median: number) => `Each bar is one deploy. The line is the median, ${median} s.`,
  chart: (count: number, median: number, fastest: number, slowest: number) =>
    `${count} deploys, ${fastest} to ${slowest} seconds, median ${median} seconds`,
  runs: 'The server runs Free Planning Poker and basalt-ui.com.',
  test: 'In the test suite a request goes out every 50 ms during a deploy and a rollback. None fails.',
  source: { href: TEST, label: 'Read the test' },
}

export const CLOSE = {
  title: 'No logins, no gateways, no accounts',
  text: 'Open source, GPL-3.0. One container, 24 MB.',
}
