import { describe, expect, test } from 'bun:test'
import { spawnSync } from 'node:child_process'

const gate = new URL('../.github/gate.sh', import.meta.url).pathname

type Result = 'success' | 'failure' | 'cancelled' | 'skipped'
type Needs = Record<string, { result: Result; outputs?: Record<string, string> }>

const JOBS = ['lanes', 'js', 'go', 'vuln', 'e2e']
const LANES = ['js', 'go', 'e2e']

type Workflow = { jobs: Record<string, { needs?: string | string[]; if?: string }> }
const workflow = Bun.YAML.parse(
  await Bun.file(new URL('../.github/workflows/ci.yml', import.meta.url)).text(),
) as Workflow

/** The jobs of ci.yml a lane selects, each with the lane its `if` names. */
const laneJobs = [workflow.jobs.ci?.needs ?? []]
  .flat()
  .filter((job) => !['proven', 'lanes'].includes(job))
  .map((job) => {
    const { needs, if: condition = '' } = workflow.jobs[job] ?? {}
    const lane = /needs\.lanes\.outputs\.([a-z0-9-]+) == 'true'/.exec(condition)?.[1] ?? ''
    return { job, lane, condition, needed: [needs ?? []].flat() }
  })

/** What `lanes` outputs: the named lanes say true, every other false. */
function said(...touched: string[]): Needs[string] {
  return {
    result: 'success',
    outputs: Object.fromEntries(LANES.map((lane) => [lane, String(touched.includes(lane))])),
  }
}

/** The `needs` of the `ci` job: every needed job with one result, then what a case changes. */
function needs(
  base: Result,
  over: Needs = {},
  proven: Needs['proven'] = { result: 'skipped', outputs: { run: '' } },
): Needs {
  const all: Needs = { proven }
  for (const job of JOBS) all[job] = { result: base }
  all.lanes = { ...said(...LANES), result: base }
  return { ...all, ...over }
}

function run(fixture: Needs): { code: number | null; out: string } {
  const out = spawnSync('bash', [gate], {
    env: { ...process.env, NEEDS: JSON.stringify(fixture) },
    encoding: 'utf8',
  })
  return { code: out.status, out: out.stdout }
}

const standing = { result: 'success', outputs: { run: '123' } } as const
const emptied = { result: 'success', outputs: { run: '' } } as const

describe('gate.sh on a pull request (proven is skipped)', () => {
  test('every job green is green', () => {
    expect(run(needs('success')).code).toBe(0)
  })

  test('lane jobs skipped because their lane was not touched are green', () => {
    const fixture = needs('success', {
      lanes: said('js'),
      go: { result: 'skipped' },
      vuln: { result: 'skipped' },
      e2e: { result: 'skipped' },
    })
    expect(run(fixture).code).toBe(0)
  })

  test('every lane job of ci.yml is in the needs of ci and has a lane in gate.sh', () => {
    expect(laneJobs.map(({ job }) => job).sort()).toEqual(['e2e', 'go', 'js', 'vuln'])
    for (const { job, lane } of laneJobs)
      expect({ job, lane }).toEqual({ job, lane: expect.stringMatching(/^(js|go|e2e)$/) })
  })

  test('a due lane that was skipped is red', () => {
    for (const { job, lane } of laneJobs) {
      const fixture = needs('success', { lanes: said(lane), [job]: { result: 'skipped' } })
      expect({ job, code: run(fixture).code }).toEqual({ job, code: 1 })
    }
  })

  test('a job skipped while lanes said nothing about its lane is red', () => {
    const fixture = needs('success', {
      lanes: { result: 'success' },
      e2e: { result: 'skipped' },
    })
    expect(run(fixture).code).toBe(1)
  })

  // `proven` is skipped on a pull request, and an `if` without a status function is skipped with it (the implicit
  // success() reads the whole needs chain).
  test('every lane job of ci.yml runs on the results of what it needs, past a skipped proven', () => {
    expect(laneJobs.length).toBeGreaterThan(0)
    for (const { job, condition, needed } of laneJobs) {
      expect({ job, condition }).toEqual({
        job,
        condition: expect.stringContaining('!cancelled()'),
      })
      for (const need of needed) {
        expect({ job, condition }).toEqual({
          job,
          condition: expect.stringContaining(`needs.${need}.result == 'success'`),
        })
      }
    }
  })

  test('a failed or cancelled job is red', () => {
    expect(run(needs('success', { e2e: { result: 'failure' } })).code).toBe(1)
    expect(run(needs('success', { go: { result: 'cancelled' } })).code).toBe(1)
    expect(run(needs('success', { js: { result: 'failure' } })).code).toBe(1)
  })

  test('a failed lanes is red, and so is a job skipped beside it', () => {
    const fixture = needs('skipped', { lanes: { result: 'failure' }, js: { result: 'success' } })
    expect(run(fixture).code).toBe(1)
  })

  test('lanes not succeeding is red', () => {
    expect(run(needs('success', { lanes: { result: 'skipped' } })).code).toBe(1)
  })
})

describe('gate.sh on a push to master', () => {
  test('a proven run with the matrix skipped is green', () => {
    expect(run(needs('skipped', {}, standing)).code).toBe(0)
  })

  test('a proven run is red when any job failed or was cancelled', () => {
    expect(run(needs('skipped', { js: { result: 'failure' } }, standing)).code).toBe(1)
    expect(run(needs('skipped', { lanes: { result: 'cancelled' } }, standing)).code).toBe(1)
  })

  test('a run output with a proven job that did not succeed does not stand', () => {
    const failed = { result: 'failure', outputs: { run: '123' } } as const
    expect(run(needs('skipped', {}, failed)).code).toBe(1)
    const skipped = { result: 'skipped', outputs: { run: '123' } } as const
    expect(run(needs('skipped', {}, skipped)).code).toBe(1)
  })

  test('an empty run output with the matrix skipped is red', () => {
    expect(run(needs('skipped', { lanes: { result: 'success' } }, emptied)).code).toBe(1)
    expect(run(needs('skipped', {}, emptied)).code).toBe(1)
  })

  test('an empty run output holds the full rules: a green matrix is green', () => {
    expect(run(needs('success', {}, emptied)).code).toBe(0)
    expect(run(needs('success', { e2e: { result: 'failure' } }, emptied)).code).toBe(1)
  })

  test('a failed lanes is red', () => {
    expect(run(needs('success', { lanes: { result: 'failure' } }, emptied)).code).toBe(1)
  })

  test('a missing proven job changes nothing', () => {
    const fixture = needs('success')
    delete fixture.proven
    expect(run(fixture).code).toBe(0)
  })
})
