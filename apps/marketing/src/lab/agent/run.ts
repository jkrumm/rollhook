/**
 * THE RUN: what a coding agent does with the prompt, step by step. The commands, exit codes, JSON fields and log lines are
 * the CLI's, the action's and the server's own (internal/cli, internal/jobs, jkrumm/rollhook-action); a commit is shown by
 * its first seven characters. The island plays it, the server renders its last step.
 */

export type ContainerState = 'starting' | 'healthy' | 'unhealthy' | 'removed' | 'stopped'
export type Bay = 'a' | 'b'
export interface Unit {
  readonly version: string
  readonly state: ContainerState
}
/** What runs on the server: two bays, and the one the requests go to. */
export interface Host {
  readonly a?: Unit
  readonly b?: Unit
  readonly serves?: Bay
}
export interface Frame {
  readonly host: Host
  readonly ms: number
}
/** A line of what the step wrote or printed. `at` is the frame it appears in; without it, it is there from the start. */
export interface Line {
  readonly text: string
  readonly mark?: 'lit' | 'add' | 'cut'
  readonly at?: number
}
export interface Step {
  readonly id: string
  readonly input: string
  readonly result: string
  readonly tone: 'good' | 'bad' | 'plain'
  /** The one line that mattered. */
  readonly line: string
  /** What happens between the call and its result; the last frame's host stays. */
  readonly frames: readonly Frame[]
  /** How long the finished step stands, in ms. */
  readonly hold: number
  readonly paper: { readonly name: string; readonly lines: readonly Line[] }
}
export interface Group {
  readonly name: string
  readonly steps: readonly Step[]
}

const FIRST = '4b81d07'
const BROKEN = '9f2c1ab'
const FIXED = 'e7d30f5'

const EMPTY: Host = {}
const LIVE: Host = { a: { version: FIRST, state: 'healthy' }, serves: 'a' }
const AFTER_FAILURE: Host = { ...LIVE, b: { version: BROKEN, state: 'removed' } }

const still = (host: Host, ms = 700): Frame[] => [{ host, ms }]
const plain = (text: string): Line => ({ text })
const lit = (text: string): Line => ({ text, mark: 'lit' })
/** Output of a command: it is there once the command has ended. */
const printed = (lines: readonly Line[], at: number): Line[] =>
  lines.map((line) => ({ ...line, at: line.at ?? at }))

export const GROUPS: readonly Group[] = [
  {
    name: 'Set up',
    steps: [
      {
        id: 'read',
        input: 'curl -s https://rollhook.com/.well-known/agent-skills/rollhook/SKILL.md',
        result: 'exit 0',
        tone: 'good',
        line: '## Set up a repository',
        frames: still(EMPTY),
        hold: 2200,
        paper: {
          name: 'SKILL.md',
          lines: printed(
            [
              plain('# RollHook'),
              plain(''),
              plain('RollHook runs next to Docker Compose apps on one host.'),
              plain('…'),
              lit('## Set up a repository'),
              plain(''),
              plain('1. Write the compose file.'),
              plain('2. Make the app handle `SIGTERM`.'),
              plain('3. Run `rollhook validate compose.yml` until it exits 0.'),
              plain('4. For GitHub, set the repository variable'),
              plain('   `ROLLHOOK_URL` and add:'),
            ],
            1,
          ),
        },
      },
      {
        id: 'compose',
        input: 'edit compose.yml',
        result: '+5',
        tone: 'plain',
        line: 'rollhook.allowed_repos=myorg/my-api',
        frames: still(EMPTY),
        hold: 3200,
        paper: {
          name: 'compose.yml',
          lines: [
            plain('services:'),
            plain('  my-api:'),
            plain('    image: rollhook.example.com/my-api:latest'),
            { text: '    healthcheck:', mark: 'add', at: 1 },
            {
              text: '      test: [CMD, curl, -f, http://localhost:3000/health]',
              mark: 'add',
              at: 1,
            },
            { text: '      interval: 5s', mark: 'add', at: 1 },
            { text: '    labels:', mark: 'add', at: 2 },
            { text: '      - rollhook.allowed_repos=myorg/my-api', mark: 'add', at: 2 },
            plain('    networks: [proxy]'),
            plain('…'),
          ],
        },
      },
      {
        id: 'workflow',
        input: 'edit .github/workflows/deploy.yml',
        result: '+4',
        tone: 'plain',
        line: 'uses: jkrumm/rollhook-action@v1',
        frames: still(EMPTY),
        hold: 2800,
        paper: {
          name: '.github/workflows/deploy.yml',
          lines: [
            plain('permissions:'),
            plain('  id-token: write'),
            plain('  contents: read'),
            plain('…'),
            plain('    steps:'),
            plain('      - uses: actions/checkout@v4'),
            { text: '      - uses: jkrumm/rollhook-action@v1', mark: 'add', at: 1 },
            { text: '        with:', mark: 'add', at: 1 },
            { text: '          url: ${{ vars.ROLLHOOK_URL }}', mark: 'add', at: 1 },
            { text: '          image_name: my-api', mark: 'add', at: 1 },
          ],
        },
      },
      {
        id: 'validate',
        input: 'rollhook validate compose.yml',
        result: 'exit 0',
        tone: 'good',
        line: '"ok": true',
        frames: still(EMPTY),
        hold: 2200,
        paper: {
          name: 'rollhook validate',
          lines: printed(
            [
              plain('{'),
              plain('  "file": "/work/my-api/compose.yml",'),
              lit('  "ok": true,'),
              plain('  "services": ['),
              plain('    {'),
              plain('      "service": "my-api",'),
              plain('      "ok": true,'),
              plain('      "problems": []'),
              plain('    }'),
              plain('  ]'),
              plain('}'),
            ],
            2,
          ),
        },
      },
      {
        id: 'ship',
        input: `git push && rollhook verify my-api --sha ${FIRST} --wait`,
        result: 'exit 0',
        tone: 'good',
        line: '"verified": true',
        frames: [
          { host: EMPTY, ms: 1100 },
          { host: { a: { version: FIRST, state: 'starting' } }, ms: 2400 },
          { host: LIVE, ms: 1200 },
        ],
        hold: 2400,
        paper: {
          name: 'jkrumm/rollhook-action@v1',
          lines: [
            { text: 'Authenticating with RollHook...', at: 1 },
            { text: `Building rollhook.example.com/my-api:${FIRST}...`, at: 1 },
            { text: `Pushing rollhook.example.com/my-api:${FIRST}...`, at: 1 },
            { text: '[discover] my-api in', at: 2 },
            { text: '  /srv/rollhook/apps/my-api/compose.yml', at: 2 },
            { text: '[rollout] Scaling my-api: 0→1', at: 2 },
            { text: '[rollout] c02f6a91be7d healthy after 6.0s', at: 3, mark: 'lit' },
            { text: '[rollout] Service my-api rolled out successfully', at: 3 },
            { text: 'Deployment succeeded', at: 3 },
          ],
        },
      },
    ],
  },
  {
    name: 'The next change',
    steps: [
      {
        id: 'broken',
        input: `git push && rollhook verify my-api --sha ${BROKEN} --wait`,
        result: 'exit 1',
        tone: 'bad',
        line: `"reason": "deploy of ${BROKEN} failed (unhealthy)…"`,
        frames: [
          { host: LIVE, ms: 900 },
          { host: { ...LIVE, b: { version: BROKEN, state: 'starting' } }, ms: 2600 },
          { host: { ...LIVE, b: { version: BROKEN, state: 'unhealthy' } }, ms: 1800 },
          { host: AFTER_FAILURE, ms: 500 },
        ],
        hold: 3400,
        paper: {
          name: 'jkrumm/rollhook-action@v1',
          lines: [
            { text: `Pushing rollhook.example.com/my-api:${BROKEN}...`, at: 1 },
            { text: '[rollout] Scaling my-api: 1→2', at: 2 },
            { text: '[rollout] Waiting for 7d1e90c4a2b6 (1/1)', at: 2 },
            { text: '[rollout] Rollback triggered:', at: 3, mark: 'lit' },
            { text: '  container 7d1e90c4a2b6 became unhealthy', at: 3, mark: 'lit' },
            { text: '[rollout] Rollback: stopping new container 7d1e90c4a2b6', at: 4 },
            { text: '[executor] FAILED (unhealthy): The new container started', at: 4 },
            { text: '  but its healthcheck failed: …', at: 4 },
          ],
        },
      },
      {
        id: 'why',
        input: 'rollhook why my-api',
        result: 'exit 0',
        tone: 'good',
        line: 'cache: connect ECONNREFUSED 127.0.0.1:6379',
        frames: still(AFTER_FAILURE, 900),
        hold: 4200,
        paper: {
          name: 'rollhook why',
          lines: printed(
            [
              plain('{'),
              plain('  "failure": {'),
              plain('    "kind": "unhealthy",'),
              plain('    "hint": "The new container started but its'),
              plain('      healthcheck failed: … fix the app or its'),
              plain('      healthcheck."'),
              plain('  },'),
              plain('  "container_output": {'),
              plain('    "lines": ['),
              lit('      "cache: connect ECONNREFUSED 127.0.0.1:6379"'),
              plain('    …'),
            ],
            2,
          ),
        },
      },
      {
        id: 'fix',
        input: 'edit src/cache.ts',
        result: '+1 −1',
        tone: 'plain',
        line: "url: 'redis://cache:6379',",
        frames: still(AFTER_FAILURE),
        hold: 2600,
        paper: {
          name: 'src/cache.ts',
          lines: [
            plain("import { createClient } from 'redis'"),
            plain(''),
            plain('export const cache = createClient({'),
            { text: "  url: 'redis://localhost:6379',", mark: 'cut', at: 1 },
            { text: "  url: 'redis://cache:6379',", mark: 'add', at: 1 },
            plain('})'),
          ],
        },
      },
      {
        id: 'verified',
        input: `git push && rollhook verify my-api --sha ${FIXED} --wait`,
        result: 'exit 0',
        tone: 'good',
        line: '"verified": true',
        frames: [
          { host: LIVE, ms: 900 },
          { host: { ...LIVE, b: { version: FIXED, state: 'starting' } }, ms: 2600 },
          {
            host: { ...LIVE, b: { version: FIXED, state: 'healthy' }, serves: 'b' },
            ms: 1800,
          },
          {
            host: {
              a: { version: FIRST, state: 'stopped' },
              b: { version: FIXED, state: 'healthy' },
              serves: 'b',
            },
            ms: 700,
          },
        ],
        hold: 7000,
        paper: {
          name: 'rollhook verify',
          lines: printed(
            [
              plain('{'),
              plain('  "project": "my-api",'),
              plain('  "service": "my-api",'),
              plain(`  "sha": "${FIXED}",`),
              lit(`  "version": "${FIXED}",`),
              plain('  "state": "running",'),
              plain('  "replicas": 1,'),
              plain('  "replicas_healthy": 1,'),
              lit('  "verified": true'),
              plain('}'),
            ],
            4,
          ),
        },
      },
    ],
  },
]

export const STEPS: readonly Step[] = GROUPS.flatMap((group) => group.steps)

/** Where the run stands: a step, and its beat. Beat 0 is the call, then one beat a frame, then the result. */
export interface Cursor {
  readonly step: number
  readonly beat: number
}

const CALL_MS = 800

export function stepAt(index: number): Step {
  const step = STEPS[index]
  if (step === undefined) throw new Error(`the run has no step ${index}`)
  return step
}

export const resultBeat = (step: Step): number => step.frames.length + 1
export const finished = (step: number): Cursor => ({ step, beat: resultBeat(stepAt(step)) })
export const END: Cursor = finished(STEPS.length - 1)

/** How long the cursor stands where it is, in ms. */
export function duration({ step, beat }: Cursor): number {
  const { frames, hold } = stepAt(step)
  if (beat === 0) return CALL_MS
  return frames[beat - 1]?.ms ?? hold
}

/** The step whose paper lies on the desk: the last one that has written or printed something. */
export function paperAt({ step, beat }: Cursor): Cursor {
  const there = stepAt(step).paper.lines.some((line) => (line.at ?? 0) <= beat)
  return there || step === 0 ? { step, beat } : finished(step - 1)
}

/** What runs on the server at the cursor: the step's own frame, or what the step before it left. */
export function hostAt({ step, beat }: Cursor): Host {
  if (beat > 0)
    return stepAt(step).frames[Math.min(beat, stepAt(step).frames.length) - 1]?.host ?? EMPTY
  return step === 0 ? EMPTY : (stepAt(step - 1).frames.at(-1)?.host ?? EMPTY)
}
