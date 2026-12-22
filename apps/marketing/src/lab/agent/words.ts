/**
 * The words of the lab page "agent", one module. Every fact here has a row in docs/design/landing.md; every command, exit
 * code and field is the CLI's own (internal/cli, src/docs).
 */

/** The text of /docs/agents, so the page and the docs hand over one prompt. */
export const PROMPT =
  'Read https://rollhook.com/.well-known/agent-skills/rollhook/SKILL.md and set this repository up for RollHook at https://rollhook.example.com. Tell me which steps I have to do myself.'

export const PROMPT_WORDS = {
  label: 'For your coding agent',
  copy: 'Copy prompt',
  copied: 'Copied',
} as const

export const START = { href: '/docs/quickstart', label: 'Get started' } as const

export const META = {
  title: 'RollHook | Rolling Docker Compose deployments',
  description:
    'Keep Docker Compose on your own server and get the deploys of a platform. A new container starts beside the old one and takes over when it is healthy.',
} as const

export const HERO = {
  /** His line (16 Dec 2026), broken over two strengths. */
  lead: 'Simple, lightweight, rolling',
  title: 'Docker Compose deployments',
  text: 'Push an image to your own server. The new container starts beside the old one, and traffic moves when its healthcheck passes.',
} as const

export const RUN = {
  label: 'A coding agent sets up a repository, ships it and fixes a failed deploy',
  host: 'Your server',
  requests: 'my-api.example.com',
  empty: 'No container',
  states: {
    starting: 'Starting',
    healthy: 'Healthy',
    unhealthy: 'Unhealthy',
    removed: 'Removed',
    stopped: 'Stopped',
  },
  play: 'Play',
  pause: 'Pause',
  previous: 'Previous step',
  next: 'Next step',
  step: 'Step',
  of: 'of',
} as const

export const SETUP = {
  title: 'Two files, five commands',
  text: 'It fits on one screen, whether your agent writes it or you do.',
  files: [
    {
      name: 'compose.yml',
      href: '/docs/compose-file',
      link: 'The compose file',
      notes: [
        ['healthcheck', 'decides when a new version gets traffic'],
        ['rollhook.allowed_repos', 'names the repository that may deploy'],
      ],
    },
    {
      name: '.github/workflows/deploy.yml',
      href: '/docs/github-actions',
      link: 'GitHub Actions',
      notes: [
        ['id-token', 'lets GitHub sign in, so you store no secret'],
        ['rollhook-action', 'builds, pushes, deploys and follows the log'],
      ],
    },
  ],
  commands: [
    {
      does: 'Ship it',
      input: 'rollhook deploy rollhook.example.com/my-api:e7d30f5 --wait',
      line: '[rollout] Service my-api rolled out successfully',
    },
    {
      does: 'Check it',
      input: 'rollhook verify my-api --sha e7d30f5',
      line: 'my-api runs e7d30f5, 1 of 1 replicas healthy',
    },
    {
      does: 'See what runs',
      input: 'rollhook status',
      line: 'my-api  running  e7d30f5  1/1  success 2m ago',
    },
    {
      does: 'Ask why it failed',
      input: 'rollhook why my-api',
      line: 'cache: connect ECONNREFUSED 127.0.0.1:6379',
    },
    {
      does: 'Go back',
      input: 'rollhook rollback my-api --wait',
      line: '[rollout] Service my-api rolled out successfully',
    },
  ],
  more: { href: '/docs/cli', label: 'Every command' },
} as const

export const COMPOSE: readonly FileLine[] = [
  ['services:'],
  ['  my-api:'],
  ['    image: rollhook.example.com/my-api:latest'],
  ['    healthcheck:', 'lit'],
  ['      test: [CMD, curl, -f, http://localhost:3000/health]', 'lit'],
  ['      interval: 5s', 'lit'],
  ['    labels:', 'lit'],
  ['      - rollhook.allowed_repos=myorg/my-api', 'lit'],
  ['      # and the labels of your proxy'],
  ['    networks: [proxy]'],
  [''],
  ['networks:'],
  ['  proxy:'],
  ['    external: true'],
]

export const WORKFLOW: readonly FileLine[] = [
  ['on:'],
  ['  push:'],
  ['    branches: [main]'],
  ['permissions:'],
  ['  id-token: write', 'lit'],
  ['  contents: read'],
  ['jobs:'],
  ['  deploy:'],
  ['    runs-on: ubuntu-latest'],
  ['    steps:'],
  ['      - uses: actions/checkout@v4'],
  ['      - uses: jkrumm/rollhook-action@v1', 'lit'],
  ['        with:', 'lit'],
  ['          url: ${{ vars.ROLLHOOK_URL }}', 'lit'],
  ['          image_name: my-api', 'lit'],
]

export type FileLine = readonly [text: string, mark?: 'lit' | 'add' | 'cut']

export const DEPLOY = {
  title: 'How a deploy goes',
  text: 'The old container keeps serving until the new one is healthy. A version that does not get there is removed, and the old one stays.',
  lanes: { old: 'Old container', new: 'New container', requests: 'Requests' },
  good: {
    input: 'rollhook deploy rollhook.example.com/my-api:e7d30f5 --wait',
    exit: 'exit 0',
    starting: 'Starting',
    healthy: 'Healthy, gets traffic',
    old: 'Serving',
    ends: ', then stopped',
    drained: 'Stopped',
  },
  bad: {
    input: 'rollhook deploy rollhook.example.com/my-api:9f2c1ab --wait',
    exit: 'exit 1',
    starting: 'Starting',
    failed: 'Unhealthy, removed',
    old: 'Serving all the way through',
  },
  seconds: ['0 s', '5 s', '10 s'],
  proof:
    'An example of 13 s. In the test suite no request fails during a deploy or a rollback, at one request every 50 ms.',
  test: {
    href: 'https://github.com/jkrumm/rollhook/blob/master/e2e/tests/zero-downtime.test.ts',
    label: 'Read the test',
  },
  more: { href: '/docs/how-it-works', label: 'How it works' },
} as const

export const CI = {
  title: 'The deploy log in your workflow',
  text: 'The action builds the image, pushes it and prints every line of the deploy as it happens. When the deploy fails, the step fails.',
  job: 'deploy',
  steps: ['Set up job', 'Run actions/checkout@v4'],
  action: 'Run jkrumm/rollhook-action@v1',
  after: 'Complete job',
  log: [
    ['Authenticating with RollHook...'],
    ['Building rollhook.example.com/my-api:e7d30f5...'],
    ['Pushing rollhook.example.com/my-api:e7d30f5...'],
    ['[discover] my-api in /srv/rollhook/apps/my-api/compose.yml'],
    ['[rollout] Scaling my-api: 1→2 (…)'],
    ['[rollout] 3b4005785008 healthy after 6.0s', 'lit'],
    ['[rollout] Draining old container c02f6a91be7d'],
    ['[rollout] Service my-api rolled out successfully', 'lit'],
    ['Deployment succeeded'],
  ] as readonly FileLine[],
  secret: {
    figure: '0',
    title: 'deploy secrets to store',
    text: 'GitHub signs in with the token of the run. RollHook answers with two short-lived ones.',
    from: { name: 'OIDC token', of: 'this workflow run' },
    to: [
      { name: 'Push credential', of: 'one repository' },
      { name: 'Deploy token', of: 'one service, 30 minutes' },
    ],
  },
  more: { href: '/docs/github-actions', label: 'Set up GitHub Actions' },
} as const

export const KIT = {
  title: 'What comes with it',
  push: {
    title: 'Push into Docker',
    text: 'docker push puts the image straight into the Docker of your server. No registry runs.',
    input: 'docker push rollhook.example.com/my-api:e7d30f5',
    exit: 'exit 0',
    layers: ['5f70bf18a086', 'c41d0aa93e1f', '9b2e7d0c55aa', 'e8a1f3b6d204'],
    pushed: 'Pushed',
    to: 'Docker on your server',
  },
  rollback: {
    title: 'Roll back',
    text: 'Return to a version that is still on the server. Five earlier images are kept.',
    input: 'rollhook rollback my-api --wait',
    exit: 'exit 0',
    running: 'running',
    kept: 'kept',
    versions: ['e7d30f5', '4b81d07', 'c41d0aa', '70be3f2', '18a5c96', 'd93e04b'],
  },
  notify: {
    title: 'A message when it ends',
    text: 'To ntfy, or as JSON to a webhook.',
    failed: ['Deployment failed: my-api', 'unhealthy', 'my-api:9f2c1ab'],
    done: ['Deployed my-api', 'my-api:e7d30f5'],
  },
  trace: {
    title: 'Each deploy is a trace',
    text: 'Traces, metrics and logs over OpenTelemetry.',
    root: 'deploy my-api',
    spans: ['discover', 'validate', 'image', 'rollout', 'prune'],
  },
  size: {
    title: 'One container',
    figure: '24',
    unit: 'MB',
    text: 'That is the whole download. The command line is another 4 MB. Open source, GPL-3.0.',
  },
} as const

export const AGENT = {
  title: 'JSON, exit codes, next command',
  text: 'Away from a terminal every command answers in JSON and ends with a fixed exit code. An error is one line, and it names the command to run next.',
  chain: [
    {
      input: 'rollhook verify my-ap --sha e7d30f5',
      exit: 'exit 4',
      lines: [
        [
          '{"error":"no service \\"my-ap\\"; deployable services (project/service): my-api/my-api",',
        ],
        ['"code":4,"next":"rollhook status"}', 'lit'],
      ] as readonly FileLine[],
    },
    {
      input: 'rollhook status',
      exit: 'exit 0',
      lines: [
        ['['],
        ['  {'],
        ['    "name": "my-api",', 'lit'],
        ['    "version": "e7d30f5",', 'lit'],
        ['    "state": "running",', 'lit'],
        ['    "replicas": 1,'],
        ['    "replicas_healthy": 1, …'],
      ] as readonly FileLine[],
    },
  ],
  /** Quiet, under the error it explains: the table is docs/cli. */
  codes: {
    label: 'Exit codes',
    now: '4',
    rows: [
      ['0', 'OK'],
      ['1', 'failed'],
      ['2', 'wrong usage'],
      ['3', 'not authorised'],
      ['4', 'not found'],
      ['5', 'conflict'],
      ['7', 'unreachable'],
      ['8', 'rate limited'],
      ['9', 'version mismatch'],
      ['10', 'still running'],
    ],
  },
  scopes: {
    title: 'A token with three scopes',
    text: 'The run at the top of this page needs only read, because GitHub does the deploys.',
    rows: [
      ['read', 'status, logs, why, verify', 46],
      ['operate', 'also deploy an image on the server, roll back', 73],
      ['push', 'also docker push', 100],
    ],
  },
  yours: {
    title: 'What stays with you',
    rows: [
      'The DNS names',
      'RollHook on the server',
      'The compose file in its apps directory',
      'The token for the agent',
    ],
  },
  more: { href: '/docs/agents', label: 'Coding agents' },
} as const

export const PROOF = {
  title: 'Two hundred deploys in a row',
  text: 'None failed. These are the deploys of the author’s own server, which runs Free Planning Poker and basalt-ui.com, from 19 to 22 December 2026.',
  input: 'rollhook jobs --limit 200',
  exit: 'exit 0',
  chart: 'Seconds per deploy, oldest first: 200 bars between 8 and 27 seconds, median 13.',
  figures: [
    ['13', 's', 'median'],
    ['8', 's', 'fastest'],
    ['27', 's', 'slowest'],
  ],
} as const

export const LIMITS = {
  title: 'What it leaves out',
  rows: [
    ['One host', 'It drives the Docker of one server. There is no scheduler and no failover.'],
    ['No builds', 'Your CI or your machine builds the image.'],
    [
      'Your proxy',
      'The reference stack brings Traefik. Another proxy has to follow container health.',
    ],
    ['The Docker socket', 'RollHook needs write access to it to replace a container.'],
  ],
  more: { href: '/docs/introduction', label: 'When to use something else' },
} as const

export const CLOSE = {
  title: 'No logins, no gateways, no accounts',
  input: 'rollhook verify my-api --sha e7d30f5 --wait',
  line: 'my-api runs e7d30f5, 1 of 1 replicas healthy',
  exit: 'exit 0',
} as const
