/**
 * The demo's script: what RollHook does during a deploy, beat by beat. Pure data, no clock and no DOM. The log lines are the
 * server's own words (internal/jobs/executor.go, internal/jobs/steps/rollout.go, held by scripts/lab-roll.test.ts); only the time is
 * shorter.
 */
import type { Lane } from './geometry'

export type State = 'starting' | 'healthy' | 'serving' | 'draining' | 'unhealthy' | 'gone'

export type Container = {
  readonly version: string
  readonly id: string
  readonly state: State
  /** Seconds its healthcheck has been watched, as the log counts them. */
  readonly seconds: number
  /** It came up while the page was watching: it may move in. */
  readonly fresh: boolean
}

export type Roll = {
  readonly lanes: readonly [Container | null, Container | null]
  /** Where a request goes at the fork. `both`: the proxy knows the new container, the old one is not stopped yet. */
  readonly route: Lane | 'both'
  readonly log: readonly { readonly key: number; readonly text: string }[]
}

export type Beat = {
  /** Milliseconds after the beat before it, or when the last request has left the old container. */
  readonly wait: number | 'drained'
  readonly step: (roll: Roll) => Roll
}

export const SERVICE = 'my-api'
const HOST = 'rollhook.example.com'
const JOB = '6f1d2c9e'
const KEPT_LINES = 12
const HEALTHY_AFTER = 6
const FAILED_AFTER = 4

const VERSIONS = [
  { version: '4e1d7c0', id: '81c2f0a9d4e7' },
  { version: '9f2c1ab', id: '3b4005785008' },
  { version: 'c83a5d2', id: 'e07b19c44d2f' },
  { version: '17be6f4', id: '5ad6c3802b91' },
] as const
export const BROKEN = { version: 'b07d1e5', id: '7c91e2d04ab3' } as const

export const versionAt = (index: number) => VERSIONS[index % VERSIONS.length]!

const other = (lane: Lane): Lane => (lane === 0 ? 1 : 0)

function say(...lines: string[]) {
  return (roll: Roll): Roll => {
    const next = (roll.log.at(-1)?.key ?? 0) + 1
    const added = lines.map((text, i) => ({ key: next + i, text }))
    return { ...roll, log: [...roll.log, ...added].slice(-KEPT_LINES) }
  }
}

function put(lane: Lane, change: (now: Container | null) => Container | null) {
  return (roll: Roll): Roll => ({
    ...roll,
    lanes:
      lane === 0 ? [change(roll.lanes[0]), roll.lanes[1]] : [roll.lanes[0], change(roll.lanes[1])],
  })
}

const become = (lane: Lane, state: State) => put(lane, (now) => now && { ...now, state })
const route =
  (to: Roll['route']) =>
  (roll: Roll): Roll => ({ ...roll, route: to })
const all =
  (...steps: ((roll: Roll) => Roll)[]) =>
  (roll: Roll): Roll =>
    steps.reduce((now, step) => step(now), roll)

/** Up to a new container whose healthcheck has been watched for `seconds`. */
function start(lane: Lane, next: { version: string; id: string }, seconds: number): Beat[] {
  const image = `${HOST}/${SERVICE}:${next.version}`
  const fresh: Container = { ...next, state: 'starting', seconds: 0, fresh: true }
  return [
    { wait: 0, step: say(`[queue] Deployment queued: ${SERVICE} @ ${image}`) },
    { wait: 300, step: say(`[discover] ${SERVICE} in /srv/rollhook/apps/${SERVICE}/compose.yml`) },
    { wait: 250, step: say('[validate] OK') },
    { wait: 250, step: say(`[image] ${image} is on this host`) },
    {
      wait: 350,
      step: all(
        say(`[rollout] Scaling ${SERVICE}: 1→2 (${image})`),
        put(lane, () => fresh),
      ),
    },
    { wait: 350, step: say(`[rollout] Waiting for ${next.id} (1/1)`) },
    ...Array.from({ length: seconds }, (_, second) => ({
      wait: 420,
      step: put(lane, (now) => now && { ...now, seconds: second + 1 }),
    })),
  ]
}

/** A version that gets healthy: both serve until the proxy has seen the new one, then the old one drains. */
export function good(
  serving: { lane: Lane; id: string },
  next: { version: string; id: string },
): Beat[] {
  const lane = other(serving.lane)
  return [
    ...start(lane, next, HEALTHY_AFTER),
    {
      wait: 200,
      step: all(
        become(lane, 'healthy'),
        say(
          `[rollout] ${next.id} healthy after ${HEALTHY_AFTER}.0s`,
          '[rollout] New containers healthy; waiting 5s before draining old containers (reverse-proxy discovery)',
        ),
      ),
    },
    { wait: 350, step: all(route('both'), become(lane, 'serving')) },
    {
      wait: 2400,
      step: all(
        route(lane),
        become(serving.lane, 'draining'),
        say(`[rollout] Draining old container ${serving.id}`),
      ),
    },
    {
      wait: 'drained',
      step: all(
        become(serving.lane, 'gone'),
        say(`[rollout] Service ${SERVICE} rolled out successfully`),
      ),
    },
    {
      wait: 450,
      step: all(
        put(serving.lane, () => null),
        say(`[executor] Deployment successful: ${SERVICE}`),
      ),
    },
  ]
}

/** A version whose healthcheck fails: it is removed, and no request ever went to it. */
export function broken(serving: { lane: Lane }): Beat[] {
  const lane = other(serving.lane)
  const why = `rolling deploy failed: container ${BROKEN.id} became unhealthy`
  return [
    ...start(lane, BROKEN, FAILED_AFTER),
    {
      wait: 350,
      step: all(become(lane, 'unhealthy'), say(`[rollout] Rollback triggered: ${why}`)),
    },
    { wait: 900, step: say(`[rollout] Rollback: stopping new container ${BROKEN.id}`) },
    { wait: 700, step: all(become(lane, 'gone'), say(`[executor] ERROR: ${why}`)) },
    {
      wait: 450,
      step: all(
        put(lane, () => null),
        say(
          `[executor] FAILED (unhealthy): The new container started but its healthcheck failed: read its own output with rollhook logs ${JOB} --container (a deploy token cannot: use a read or operate token) and fix the app or its healthcheck.`,
        ),
      ),
    },
  ]
}

const FIRST: Roll = {
  lanes: [{ ...versionAt(0), state: 'serving', seconds: HEALTHY_AFTER, fresh: false }, null],
  route: 0,
  log: [],
}

/** Beats the first picture has behind it: the new container is up and its healthcheck counts. */
const OPENING_BEATS = 8
const firstRun = good({ lane: 0, id: versionAt(0).id }, versionAt(1))
const play = (beats: readonly Beat[]): Roll => {
  const roll = beats.reduce((now, beat) => beat.step(now), FIRST)
  const still = (now: Container | null) => now && { ...now, fresh: false }
  return { ...roll, lanes: [still(roll.lanes[0]), still(roll.lanes[1])] }
}

/** The server's whole log of a good deploy, for the workflow's picture. */
export const RUN_LOG = play(firstRun).log.map((line) => line.text)

export const OPENING = {
  roll: play(firstRun.slice(0, OPENING_BEATS)),
  rest: firstRun.slice(OPENING_BEATS),
}

/** The picture for a reader who asked for less motion: the requests have moved, the old container still drains. */
export const STILL = play(
  firstRun.slice(
    0,
    firstRun.findIndex((beat) => beat.wait === 'drained'),
  ),
)
export const STILL_REST = firstRun.slice(firstRun.findIndex((beat) => beat.wait === 'drained'))
