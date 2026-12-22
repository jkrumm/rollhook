/** Every word of the page. A fact has its source in docs/design/landing.md; the log and output lines are RollHook's own. */
import { BROKEN, SERVICE, versionAt } from './roll'

export const DOCS = {
  start: '/docs/quickstart',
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

export const META = {
  title: 'RollHook | Rolling Docker Compose deployments',
  description:
    'Simple, lightweight, rolling Docker Compose deployments. Push an image, the new container starts beside the old one and takes the traffic when it is healthy.',
}

export const CTA = { start: 'Get started', prompt: 'Copy the agent prompt', copied: 'Copied' }

export const HERO = {
  title: 'Simple, lightweight, rolling Docker Compose deployments',
  text: 'Push an image to your own server. The new container starts beside the old one and takes the traffic when it is healthy.',
}

export const STAGE = {
  label: 'A rolling deploy',
  from: 'Requests',
  host: `${SERVICE}.example.com`,
  answered: 'answered in this demo',
  failed: 'failed',
  note: 'Demo. Time runs faster here.',
  ship: 'Ship a new version',
  shipBroken: 'Ship a broken one',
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

export const TIME = {
  title: 'A rolling deploy',
  line: 'The old container serves until the new one is healthy.',
  steps: [
    { title: 'Push', text: 'The image goes straight into the Docker of your host.' },
    { title: 'Start', text: 'The new container comes up beside the old one.' },
    { title: 'Healthcheck', text: 'It has to pass before the old container stops.' },
    { title: 'Switch', text: 'Requests move over and the old container drains.' },
  ],
  broken: {
    title: 'A broken version',
    line: 'It is removed, and the old container keeps serving.',
    label: 'Unhealthy, removed',
  },
  old: versionAt(0).version,
  next: versionAt(1).version,
  bad: BROKEN.version,
  more: { href: DOCS.how, label: 'How it works' },
}

export const SETUP = {
  title: 'The whole setup',
  line: 'One workflow step, and a compose file with a healthcheck and one label.',
  joint: 'RollHook finds the service by its image.',
  copyWorkflow: 'Copy the workflow file',
  copyCompose: 'Copy the compose file',
  more: [
    { href: DOCS.actions, label: 'GitHub Actions' },
    { href: DOCS.compose, label: 'The compose file' },
  ],
}

export const CI = {
  title: 'The deploy log in CI',
  line: 'It streams into the workflow, and the step fails when the deploy fails.',
  job: 'deploy',
  repo: 'myorg/my-api',
  end: `${SERVICE}.example.com`,
  before: [
    'Authenticating with RollHook...',
    `Building rollhook.example.com/${SERVICE}:${versionAt(1).version}...`,
    `Pushing rollhook.example.com/${SERVICE}:${versionAt(1).version}...`,
  ],
  after: ['Deployment succeeded'],
  secret: {
    title: 'No deploy secret',
    text: 'GitHub signs a token for the job. RollHook trades it for a push credential and a deploy token that ends on its own.',
    rows: [
      ['Repository', 'myorg/my-api'],
      ['Service', SERVICE],
      ['Valid for', '30 minutes'],
    ],
  },
}

export const BENTO = {
  title: 'Rollback, alerts and traces',
  line: 'One container beside your apps.',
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
    text: 'The server and the command line.',
    rows: [
      { label: 'Server image', value: '24 MB', size: 24 },
      { label: 'Command line', value: '4 MB', size: 4 },
    ],
  },
}

export const AGENT = {
  title: 'Coding agents',
  line: 'One prompt sets the repository up. Commands answer in JSON.',
  copy: 'Copy the prompt',
  loop: {
    label: 'An agent ships a version, checks it and reads why it failed',
    push: 'docker push',
    deploy: 'rollhook deploy --wait',
    verify: 'rollhook verify',
    why: 'rollhook why',
    ok: 'exit 0',
    bad: 'exit 1',
    fix: 'fix and push again',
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

export const PROOF = {
  title: 'Measured on my server',
  line: 'It runs Free Planning Poker and basalt-ui.com.',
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
  test: 'In the test suite a request goes out every 50 ms during a deploy and a rollback. None fails.',
  source: { href: TEST, label: 'Read the test' },
}

export const LIMITS = {
  title: 'Limits',
  line: 'What to know before you start.',
  picture:
    'Your CI builds the image, one host runs it: Traefik, your app and RollHook on the Docker socket',
  labels: { push: 'docker push', host: 'One host', socket: 'Docker socket' },
  nodes: { ci: 'Your CI', proxy: 'Traefik', app: SERVICE, server: 'RollHook' },
  items: [
    { title: 'It builds nothing', text: 'Your CI or your machine builds the image.' },
    {
      title: 'Traefik in front',
      text: 'The reference stack uses it. Another proxy has to respect healthchecks.',
    },
    { title: 'One host', text: 'There is no cluster and no second machine to fail over to.' },
    {
      title: 'The Docker socket',
      text: 'RollHook writes to it, so guard its tokens like a login to the host.',
    },
  ],
}

export const CLOSE = {
  title: 'No logins, no gateways, no accounts',
  text: 'Open source, GPL-3.0.',
}
