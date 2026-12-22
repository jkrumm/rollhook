/**
 * The example deploy as a function of time: what the push, the workflow and RollHook's six steps show after `ms` of the
 * play. The build before the deploy is shortened; the deploy itself runs a little faster than its clock says.
 */
import type { StepState } from '../glyphs'

export type Kind = 'good' | 'bad'
export type Phase = 'push' | 'build' | 'image' | 'deploy' | 'end'
type Container = { state: string; tone: 'good' | 'accent' | 'bad' | 'neutral'; gone: boolean }
export type Step = { label: string; from: number; to: number; state: StepState }

type Run = {
  sha: string
  message: string
  old: string
  /** Second of the deploy at which it ends, and the length of its play. */
  end: number
  play: number
  /** The new container is healthy, or unhealthy, in this second. */
  turn: number
  /** The dashboard's words. Each step runs to the first log line of the next: 1 + 6 + 6 = 13 s, and 1 + 25 + 3 = 29 s. */
  steps: readonly (readonly [string, number, number])[]
  log: readonly (readonly [number, string])[]
}

const NEW = '3b4005785008'
const BAD = '41a725c5d4e5'

export const RUNS: Record<Kind, Run> = {
  good: {
    sha: '9f2c1ab',
    message: 'Show the delivery date at checkout',
    old: '4c1d22e',
    end: 13,
    play: 8200,
    turn: 7,
    steps: [
      ['Queue', 0, 0.1],
      ['Compose check', 0.1, 0.2],
      ['Image', 0.2, 0.3],
      ['New containers', 0.3, 1],
      ['Healthcheck', 1, 7],
      ['Old containers drain', 7, 13],
    ],
    log: [
      [0.1, '[validate] OK'],
      [0.2, '[image] my-api:9f2c1ab is on this host'],
      [0.3, '[rollout] Scaling my-api: 1→2'],
      [1, `[rollout] Waiting for ${NEW} (1/1)`],
      [7, `[rollout] ${NEW} healthy after 6.0s`],
      [
        7.1,
        '[rollout] New containers healthy; waiting 5s before draining old containers (reverse-proxy discovery)',
      ],
      [12, '[rollout] Draining old container 10719181da7c'],
      [13, '[rollout] Service my-api rolled out successfully'],
    ],
  },
  bad: {
    sha: 'b83e0d7',
    message: 'Move sessions to Redis',
    old: '9f2c1ab',
    end: 29,
    play: 8200,
    turn: 26,
    steps: [
      ['Queue', 0, 0.1],
      ['Compose check', 0.1, 0.2],
      ['Image', 0.2, 0.3],
      ['New containers', 0.3, 1],
      ['Healthcheck', 1, 26],
      ['New containers removed', 26, 29],
    ],
    log: [
      [0.1, '[validate] OK'],
      [0.2, '[image] my-api:b83e0d7 is on this host'],
      [0.3, '[rollout] Scaling my-api: 1→2'],
      [1, `[rollout] Waiting for ${BAD} (1/1)`],
      [11, `[rollout] Still waiting for ${BAD}... (10s)`],
      [
        26,
        `[rollout] Rollback triggered: rolling deploy failed: container ${BAD} became unhealthy`,
      ],
      [29, '[executor] FAILED (unhealthy)'],
    ],
  },
}

const PUSH = 1100
const BUILD = 2300
const IMAGE = 1300
const BEFORE = PUSH + BUILD + IMAGE
/** Seconds since the push at which the build starts, the image is pushed and the deploy begins. */
const AT = { build: 2, image: 41, deploy: 46 } as const

export const lengthOf = (kind: Kind): number => BEFORE + RUNS[kind].play
/** Where the play stands in the HTML: both containers up, the healthcheck running. */
export const FIRST = BEFORE + (RUNS.good.play * 4) / RUNS.good.end

export type Frame = {
  run: Run
  phase: Phase
  /** Seconds since the push, and since the deploy was queued. */
  clock: number
  second: number
  steps: Step[]
  log: readonly (readonly [number, string])[]
  before: Container
  after: Container | undefined
  /** Share of the traffic the new container takes, in percent. */
  share: number
}

function phaseAt(ms: number, end: number): Phase {
  if (ms >= end) return 'end'
  if (ms < PUSH) return 'push'
  if (ms < PUSH + BUILD) return 'build'
  return ms < BEFORE ? 'image' : 'deploy'
}

function clockAt(ms: number, phase: Phase, second: number): number {
  if (phase === 'push') return 0
  if (phase === 'build') return AT.build + ((AT.image - AT.build) * (ms - PUSH)) / BUILD
  if (phase === 'image') return AT.image + ((AT.deploy - AT.image) * (ms - PUSH - BUILD)) / IMAGE
  return AT.deploy + second
}

function stateOf(kind: Kind, from: number, to: number, second: number, turn: number): StepState {
  if (second < 0 || second < from) return 'pending'
  if (second < to) return 'active'
  return kind === 'bad' && to === turn ? 'failed' : 'done'
}

function newContainer(kind: Kind, second: number, run: Run): Container | undefined {
  if (second < 0.8) return undefined
  if (second < run.turn) return { state: 'Starting', tone: 'accent', gone: false }
  if (kind === 'good') return { state: 'Serving', tone: 'good', gone: false }
  return second < run.end
    ? { state: 'Unhealthy', tone: 'bad', gone: false }
    : { state: 'Removed', tone: 'neutral', gone: true }
}

function oldContainer(kind: Kind, second: number, run: Run): Container {
  if (kind === 'bad' || second < 12) return { state: 'Serving', tone: 'good', gone: false }
  return second < run.end
    ? { state: 'Draining', tone: 'neutral', gone: false }
    : { state: 'Removed', tone: 'neutral', gone: true }
}

function shareAt(kind: Kind, second: number, run: Run): number {
  if (kind === 'bad' || second < run.turn) return 0
  return second < 12 ? 50 : 100
}

export function frameAt(kind: Kind, ms: number): Frame {
  const run = RUNS[kind]
  const phase = phaseAt(ms, lengthOf(kind))
  const second = ms < BEFORE ? -1 : Math.min(run.end, ((ms - BEFORE) / run.play) * run.end)
  return {
    run,
    phase,
    clock: clockAt(ms, phase, second),
    second,
    steps: run.steps.map(([label, from, to]) => ({
      label,
      from,
      to,
      state: stateOf(kind, from, to, second, run.turn),
    })),
    log: run.log.filter(([at]) => second >= at),
    before: oldContainer(kind, second, run),
    after: newContainer(kind, second, run),
    share: shareAt(kind, second, run),
  }
}
