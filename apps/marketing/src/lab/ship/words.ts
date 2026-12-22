/**
 * Every word of the page. A fact here has its row in docs/design/landing.md (Claims and their sources). The one example
 * deploy (my-api, 9f2c1ab) runs through the whole page: its log lines are the ones RollHook, Docker and the action print,
 * and its RollHook part takes 13 s, the median measured on the author's server.
 */
import { REPO } from '../../lib/site'

export const PAGE = {
  title: 'RollHook | Push to deploy for Docker',
  description:
    'The deploys of a platform on your own server. Push, the new container starts beside the old one, and it takes over once its healthcheck passes. No logins, no gateways, no accounts.',
} as const

export const START = { href: '/docs/quickstart', label: 'Get started' } as const

export const COPY = {
  label: 'Copy the prompt for your agent',
  copied: 'Copied',
  code: 'Copy code',
} as const

/** The text of /docs/agents, "Paste this prompt". */
export const PROMPT =
  'Read https://rollhook.com/.well-known/agent-skills/rollhook/SKILL.md and set this repository up for RollHook at https://rollhook.example.com. Tell me which steps I have to do myself.'

export const HERO = {
  title: ['Push to deploy', 'for Docker Compose'],
  lead: 'The deploys of a platform, on your own server.',
  rest: 'No logins, no gateways, no accounts.',
  note: 'An example deploy. The times on the line count from this push.',
} as const

/** The stations of the deploy line, in the order the log prints them. `time` is minutes and seconds since the push. */
export const CI = {
  time: '0:02',
  title: 'The log in your workflow',
  log: 'Run jkrumm/rollhook-action@v1',
  lead: 'One step builds the image, pushes it and follows the deploy.',
  rest: 'Every line streams into the job, and the step fails when the deploy fails.',
  secret: {
    title: 'No deploy secret',
    steps: [
      ['GitHub signs a token for the job.', 'repo:myorg/my-api:ref:refs/heads/main'],
      ['RollHook reads your label and trades it.', 'rollhook.allowed_repos=myorg/my-api'],
      ['The deploy token works for this one service.', 'my-api, 30 minutes'],
    ],
  },
  link: { href: '/docs/github-actions', label: 'GitHub Actions' },
  job: { name: 'deploy', state: 'Passed', took: '59s' },
  before: [
    { name: 'Set up job', took: '1s' },
    { name: 'Run actions/checkout@v4', took: '1s' },
  ],
  step: { name: 'Run jkrumm/rollhook-action@v1', took: '57s' },
  lines: [
    'Authenticating with RollHook...',
    'Building rollhook.example.com/my-api:9f2c1ab...',
    'Pushing rollhook.example.com/my-api:9f2c1ab...',
    'Triggering deployment: my-api → rollhook.example.com/my-api:9f2c1ab',
    '[validate] OK',
    '[rollout] Scaling my-api: 1→2 (rollhook.example.com/my-api:9f2c1ab)',
    '[rollout] Waiting for 3b4005785008 (1/1)',
    '[rollout] 3b4005785008 healthy after 6.0s',
    '[rollout] Draining old container 10719181da7c',
    '[rollout] Service my-api rolled out successfully',
    'Deployment succeeded',
  ],
} as const

export const IMAGE = {
  time: '0:41',
  title: 'The image, straight into Docker',
  log: '9f2c1ab: digest: sha256:4f1c0e7b92d6 size: 1367',
  lead: 'RollHook answers docker push and loads the image into the Docker of your host.',
  rest: 'No registry runs beside it.',
  command: 'docker push rollhook.example.com/my-api:9f2c1ab',
  layers: [
    { id: '5f70bf18a086', state: 'Layer already exists', width: 92 },
    { id: 'c2a7d6f01e3b', state: 'Layer already exists', width: 64 },
    { id: '71be3ad0c94f', state: 'Layer already exists', width: 38 },
    { id: '8d2f1c07b6aa', state: 'Pushed', width: 17, fresh: true },
  ],
  host: 'Docker on your host',
  images: [
    { tag: 'my-api:9f2c1ab', note: 'new', fresh: true },
    { tag: 'my-api:4c1d22e', note: 'running' },
    { tag: 'my-api:e07b3f9', note: 'kept' },
  ],
} as const

type CodeLine = { text: string; key?: true }

export const FILES = {
  time: '0:46',
  title: 'Two files for the whole setup',
  log: '[validate] OK',
  lead: 'Your compose file gets a healthcheck and one label. Your repository gets a workflow with one step.',
  rest: 'The marked lines are what RollHook asks for.',
  compose: {
    name: 'compose.yml',
    link: { href: '/docs/compose-file', label: 'The compose file' },
    lines: [
      { text: 'services:' },
      { text: '  my-api:' },
      { text: '    image: rollhook.example.com/my-api:latest' },
      { text: '    healthcheck:', key: true },
      { text: '      test: [CMD, curl, -f, http://localhost:3000/health]', key: true },
      { text: '      interval: 5s', key: true },
      { text: '    labels:', key: true },
      { text: '      - rollhook.allowed_repos=myorg/my-api', key: true },
      { text: '      - traefik.enable=true' },
      { text: '      - traefik.http.routers.my-api.rule=Host(`my-api.example.com`)' },
      { text: '    networks: [proxy]' },
      { text: '' },
      { text: 'networks:' },
      { text: '  proxy:' },
      { text: '    external: true' },
    ] satisfies CodeLine[] as readonly CodeLine[],
  },
  workflow: {
    name: '.github/workflows/deploy.yml',
    link: { href: '/docs/github-actions', label: 'The workflow' },
    lines: [
      { text: 'on:' },
      { text: '  push:' },
      { text: '    branches: [main]' },
      { text: 'permissions:' },
      { text: '  id-token: write', key: true },
      { text: '  contents: read' },
      { text: 'jobs:' },
      { text: '  deploy:' },
      { text: '    runs-on: ubuntu-latest' },
      { text: '    steps:' },
      { text: '      - uses: actions/checkout@v4' },
      { text: '      - uses: jkrumm/rollhook-action@v1', key: true },
      { text: '        with:', key: true },
      { text: '          url: ${{ vars.ROLLHOOK_URL }}', key: true },
      { text: '          image_name: my-api', key: true },
    ] satisfies CodeLine[] as readonly CodeLine[],
  },
} as const

export const ROLL = {
  time: '0:47',
  title: 'The new container beside the old',
  log: '[rollout] Scaling my-api: 1→2 (rollhook.example.com/my-api:9f2c1ab)',
  lead: 'Both run until the new one passes its healthcheck.',
  rest: 'Then the proxy sends traffic to it, and the old one finishes its requests and stops.',
  label:
    'A deploy of 13 seconds. The old container serves until second 12. The new one starts in second 1, is healthy in second 7 and serves from then on.',
  requests: 'Requests',
  old: { sha: '4c1d22e', state: 'serving' },
  fresh: { sha: '9f2c1ab', starting: 'starting', state: 'healthy, serving' },
  marks: [
    { at: 0, label: 'deploy' },
    { at: 7, label: 'healthy' },
    { at: 12, label: 'old stops' },
  ],
  proof: {
    figure: '0',
    label:
      'failed requests during a deploy and a rollback in the test suite, at one request every 50 ms',
    link: { href: `${REPO}/blob/master/e2e/tests/zero-downtime.test.ts`, label: 'The test' },
  },
} as const

export const BROKEN = {
  time: '0:53',
  title: 'Healthcheck before traffic',
  log: '[rollout] 3b4005785008 healthy after 6.0s',
  lead: 'A version that does not get healthy is removed, and the old one keeps serving.',
  rest: 'One command says why: the failure, a hint, the job log and what your app printed.',
  label:
    'A failed deploy. The old container serves the whole time. The new one starts in second 1, is unhealthy in second 26 and is removed.',
  old: { sha: '9f2c1ab', state: 'serving' },
  fresh: { sha: 'b83e0d7', starting: 'starting', state: 'removed' },
  marks: [
    { at: 0, label: 'deploy' },
    { at: 26, label: 'unhealthy' },
  ],
  command: 'rollhook why my-api',
  summary: 'shop/my-api: deploy of rollhook.example.com/my-api:b83e0d7 failed 1m ago (unhealthy)',
  rows: [
    ['message', 'rolling deploy failed: container 41a725c5d4e5 became unhealthy'],
    [
      'hint',
      'The new container started but its healthcheck failed: read its own output with rollhook logs … --container and fix the app or its healthcheck.',
    ],
  ],
  output: {
    label: 'container output (failed rollout)',
    lines: ['> my-api@2.15.0 start', 'INFO  loading configuration', 'ERROR REDIS_URL is not set'],
  },
  link: { href: '/docs/troubleshooting', label: 'Every failure kind' },
} as const

export const BENTO = {
  time: '0:58',
  title: 'Rollback, alerts and one dashboard',
  log: '[rollout] Draining old container 10719181da7c',
  lead: 'The rest of a deploy platform,',
  rest: 'for the apps in your compose files.',
  rollback: {
    title: 'Rollback',
    lead: 'Five images of each app stay on the host,',
    rest: 'so an earlier version is one command away.',
    command: 'rollhook rollback my-api --wait',
    live: 'Live',
    versions: ['2b9e441', '71ac5d0', 'e07b3f9', '4c1d22e', '9f2c1ab'],
  },
  notify: {
    title: 'Notifications',
    lead: 'ntfy or a webhook',
    rest: 'when a deploy ends.',
    items: [
      { title: 'Deployed my-api', text: 'my-api:9f2c1ab', tone: 'good' },
      {
        title: 'Deployment failed: worker',
        text: 'unhealthy: container 41a725c5d4e5 became unhealthy',
        tone: 'bad',
      },
      { title: 'Deployed docs', text: 'docs:90a4d1c', tone: 'good' },
    ],
  },
  trace: {
    title: 'OpenTelemetry',
    lead: 'Each deploy is one trace',
    rest: 'in the tool you use.',
    label: 'Trace of a deploy',
    name: 'deploy my-api',
    total: 13,
    spans: [
      { name: 'discover', from: 0, to: 0.3 },
      { name: 'validate', from: 0.3, to: 0.6 },
      { name: 'image', from: 0.6, to: 0.9 },
      { name: 'rollout', from: 0.9, to: 12.8 },
      { name: 'prune', from: 12.8, to: 13 },
    ],
  },
  dashboard: {
    title: 'One screen',
    lead: 'What runs, what was deployed',
    rest: 'and why it failed.',
    /** A lane: seconds of each deploy, oldest first; a minus is a failed one, 0 another service's. */
    services: [
      {
        name: 'my-api',
        version: '9f2c1ab',
        state: 'Healthy',
        tone: 'good',
        lane: [12, 0, 13, 0, 0, 14, 0, 11, 0, 13, 0, 0, 12, 0, 0, 13],
      },
      {
        name: 'web',
        version: 'e81c5f2',
        state: 'Healthy',
        tone: 'good',
        lane: [0, 21, 0, 0, 24, 0, 0, 0, 22, 0, 0, 25, 0, 0, 20, 0],
      },
      {
        name: 'worker',
        why: 'c07be31 became unhealthy, 2b7e9d0 still serves',
        version: '2b7e9d0',
        state: 'Deploy failed',
        tone: 'bad',
        lane: [0, 0, 0, 11, 0, 0, 12, 0, 0, 0, 11, 0, 0, -26, 0, 0],
      },
    ],
  },
} as const

export const PROOF = {
  time: '0:59',
  title: 'Deploys on the author’s server',
  log: '[rollout] Service my-api rolled out successfully',
  lead: 'The last 200 deploys, 19 to 22 December 2026.',
  rest: 'Free Planning Poker and basalt-ui.com run there.',
  figures: [
    { value: '13', unit: 's', label: 'the median deploy, from 8 to 27 s' },
    { value: '200', unit: '', label: 'deploys in a row without a failure' },
    { value: '24', unit: 'MB', label: 'to download RollHook' },
  ],
  limits: {
    title: 'Limits of RollHook',
    items: [
      ['One host', 'There is no cluster and no failover.'],
      ['Traefik in front', 'Another proxy has to follow the healthchecks of Docker.'],
      ['The Docker socket', 'RollHook writes to it, so its tokens deserve care.'],
      ['No builds', 'Your CI or your machine builds the image.'],
    ],
  },
} as const

export const AGENT = {
  time: '1:00',
  title: 'Deploys by your coding agent',
  log: 'my-api runs 9f2c1ab, 1 of 1 replicas healthy',
  lead: 'One prompt sets a repository up.',
  rest: 'From then on the agent ships, checks and rolls back with the same commands as you.',
  action: 'Copy the prompt',
  runLabel: 'An agent ships a feature',
  roles: { user: 'You', agent: 'Agent' },
  turns: [
    { role: 'user', text: 'Ship the Redis sessions and check that they run.' },
    {
      tool: 'rollhook deploy',
      input: 'rollhook.example.com/my-api:b83e0d7 --wait',
      state: 'failed',
      stateLabel: 'Exit 1',
      duration: '29 s',
    },
    {
      tool: 'rollhook why',
      input: 'my-api',
      output: '"kind": "unhealthy", "lines": ["ERROR REDIS_URL is not set"]',
      state: 'ok',
      stateLabel: 'Exit 0',
      duration: '0.3 s',
    },
    {
      role: 'agent',
      text: 'The new version needs REDIS_URL. 9f2c1ab still serves. I add the variable and push again.',
    },
    {
      tool: 'rollhook deploy',
      input: 'rollhook.example.com/my-api:c41f9aa --wait',
      state: 'ok',
      stateLabel: 'Exit 0',
      duration: '13 s',
    },
    {
      tool: 'rollhook verify',
      input: 'my-api --sha c41f9aa',
      output: '"version": "c41f9aa", "state": "running", "verified": true',
      state: 'ok',
      stateLabel: 'Exit 0',
      duration: '0.2 s',
    },
  ],
  facts: [
    { title: 'Three scopes', text: 'A token may read, operate or push.', code: '--scope read' },
    {
      title: 'JSON and exit codes',
      text: 'An error is one line that names the next command.',
      code: '"next": "rollhook why my-api"',
    },
    {
      title: 'A skill',
      text: 'It holds the setup and the commands.',
      code: 'npx skills add jkrumm/rollhook',
    },
  ],
  link: { href: '/docs/agents', label: 'Coding agents' },
} as const

export const CLOSE = {
  time: '1:00',
  state: 'Live',
  log: '[executor] Deployment successful: my-api',
  title: ['Live from', 'your next push'],
  lead: 'Simple, lightweight, rolling. Open source under GPL-3.0.',
} as const

export const DEMO = {
  label: 'A deploy of my-api',
  versions: 'Version to push',
  good: 'Healthy version',
  bad: 'Broken version',
  again: 'Push again',
  service: 'my-api',
  address: 'my-api.example.com',
  usual: 'usually 13 s',
  steps: 'Steps',
  containers: 'Containers',
  traffic: 'Traffic',
  workflow: 'Deploy workflow',
  phases: {
    push: 'Queued',
    build: 'Building',
    image: 'Pushing the image',
    deploy: 'Following the log',
    good: 'Passed',
    bad: 'Failed',
  },
  verdict: { push: 'Waiting', deploy: 'Deploying', good: 'Live', bad: 'Failed' },
  next: 'rollhook why my-api',
} as const
