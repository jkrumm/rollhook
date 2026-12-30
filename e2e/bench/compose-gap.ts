// How many requests fail while a new version replaces the old one: `docker compose up -d` against RollHook, on one
// stack (e2e/setup/stack.ts), with the same images, healthcheck, Traefik and load. Run through `make bench-gap`;
// e2e/bench/README.md says what it shows and what not.
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'
import { arch, cpus, platform, totalmem } from 'node:os'
import { join } from 'node:path'
import process from 'node:process'
import { setup, teardown } from '../setup/global.ts'
import {
  assertCheckoutVisibleToDocker,
  buildHelloImages,
  buildServerImage,
  SERVER_IMAGE_REPO,
} from '../setup/images.ts'
import { type Answer, startPoller } from '../setup/poller.ts'
import {
  docker,
  E2E_DIR,
  freePorts,
  removeStack,
  ROOT,
  stackNames,
  sweepStale,
  type StackConfig,
} from '../setup/stack.ts'

const RESULT = join(E2E_DIR, 'bench', 'compose-gap.json')
const REQUESTS_PER_SECOND = 100
const BOOT_SECONDS = [1, 5]
const RUNS = 5
const WARMUP_MS = 3_000
// The load goes on this long after the first answer of the new version.
const TAIL_MS = 10_000
const DEPLOY_TIMEOUT_MS = 90_000

type Tool = 'docker compose up -d' | 'rollhook'
const TOOLS: Tool[] = ['docker compose up -d', 'rollhook']

interface Run {
  sent: number
  failed: number
  secondsWithoutAnswer: number
  // The failed requests by what failed.
  errors: Record<string, number>
}

const id = randomBytes(3).toString('hex') + 'g'
const serverImage = `${SERVER_IMAGE_REPO}:${id.slice(0, -1)}`

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

async function until(what: string, ok: () => boolean | Promise<boolean>, timeoutMs: number) {
  const deadline = Date.now() + timeoutMs
  while (!(await ok())) {
    if (Date.now() > deadline) throw new Error(`${what} did not happen within ${timeoutMs} ms`)
    await sleep(100)
  }
}

// Sets the boot time of the containers compose creates from here on: compose reads the .env beside the file.
function setBootDelay(stack: StackConfig, seconds: number): void {
  const env = join(stackNames(stack).dir, '.env')
  const rest = readFileSync(env, 'utf8')
    .split('\n')
    .filter((line) => line && !line.startsWith('E2E_BOOT_DELAY_MS='))
  writeFileSync(env, [...rest, `E2E_BOOT_DELAY_MS=${seconds * 1000}`, ''].join('\n'))
}

// `docker compose up -d` of one image tag, the command people run. --no-deps leaves the fixture's absent sibling
// alone, and --pull never stands for the registry: the image is already on the host, as it is after a pull.
function composeUp(stack: StackConfig, tag: string): Promise<void> {
  const names = stackNames(stack)
  return new Promise((resolve, reject) => {
    const child = spawn(
      'docker',
      [
        'compose',
        '--project-directory',
        names.dir,
        '--project-name',
        names.helloProject,
        'up',
        '-d',
        '--no-deps',
        '--pull',
        'never',
        'hello-world',
      ],
      {
        stdio: ['ignore', 'ignore', 'pipe'],
        env: { ...process.env, IMAGE_TAG: `${names.registryHost}/${names.helloImage}:${tag}` },
      },
    )
    let stderr = ''
    child.stderr.on('data', (chunk) => (stderr += chunk))
    child.on('error', reject)
    child.on('close', (code) =>
      code === 0 ? resolve() : reject(new Error(`docker compose up -d failed:\n${stderr}`)),
    )
  })
}

// The same change through RollHook: POST /deploy, then the job until it ends.
async function rollhookDeploy(stack: StackConfig, token: string, tag: string): Promise<void> {
  const names = stackNames(stack)
  const base = `http://localhost:${stack.rollhookPort}`
  const headers = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }
  const res = await fetch(`${base}/deploy?async=true`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ image_tag: `${names.registryHost}/${names.helloImage}:${tag}` }),
  })
  if (!res.ok) throw new Error(`POST /deploy: HTTP ${res.status} ${await res.text()}`)
  const { job_id } = (await res.json()) as { job_id: string }
  let status = ''
  await until(
    `job ${job_id} ending`,
    async () => {
      const job = (await (await fetch(`${base}/jobs/${job_id}`, { headers })).json()) as {
        status: string
      }
      status = job.status
      return status === 'success' || status === 'failed'
    },
    DEPLOY_TIMEOUT_MS,
  )
  if (status !== 'success') throw new Error(`job ${job_id} ${status}`)
}

function helloContainers(stack: StackConfig): number {
  return docker([
    'ps',
    '--quiet',
    '--filter',
    `label=com.docker.compose.project=${stackNames(stack).helloProject}`,
  ])
    .split('\n')
    .filter(Boolean).length
}

// Puts v1 back, outside the measurement: one container, and Traefik answers with it alone.
async function reset(stack: StackConfig): Promise<void> {
  await composeUp(stack, 'v1')
  const url = `http://localhost:${stack.traefikPort}/version`
  let streak = 0
  await until(
    'v1 serving alone',
    async () => {
      const res = await fetch(url).catch(() => null)
      const version = res?.ok ? ((await res.json()) as { version: string }).version : ''
      streak = version === 'v1' ? streak + 1 : 0
      return streak >= 20 && helloContainers(stack) === 1
    },
    DEPLOY_TIMEOUT_MS,
  )
}

// Time between the first failed request of an outage and the next one that was answered, over all outages.
function secondsWithoutAnswer(answers: Answer[]): number {
  let total = 0
  let downSince: number | null = null
  for (const answer of answers) {
    if (answer.error !== undefined) downSince ??= answer.sentAt
    else if (downSince !== null) {
      total += answer.sentAt - downSince
      downSince = null
    }
  }
  if (downSince !== null) total += answers.at(-1)!.sentAt - downSince
  return Math.round(total / 10) / 100
}

async function measure(stack: StackConfig, deploy: () => Promise<void>): Promise<Run> {
  const answers: Answer[] = []
  let newSeenAt: number | null = null
  const poller = startPoller(
    `http://localhost:${stack.traefikPort}/version`,
    1000 / REQUESTS_PER_SECOND,
    (answer) => {
      answers.push(answer)
      if (answer.version === 'v2') newSeenAt ??= performance.now()
    },
  )
  try {
    await sleep(WARMUP_MS)
    await deploy()
    const deployed = performance.now()
    await until('an answer of v2', () => newSeenAt !== null, DEPLOY_TIMEOUT_MS)
    // RollHook's job ends after the old container is gone, so the load covers its removal too.
    await sleep(Math.max(newSeenAt! + TAIL_MS, deployed + 2_000) - performance.now())
  } finally {
    await poller.stop()
  }
  answers.sort((a, b) => a.sentAt - b.sentAt)
  const errors: Record<string, number> = {}
  for (const { error } of answers) if (error !== undefined) errors[error] = (errors[error] ?? 0) + 1
  return {
    sent: answers.length,
    failed: Object.values(errors).reduce((sum, n) => sum + n, 0),
    secondsWithoutAnswer: secondsWithoutAnswer(answers),
    errors,
  }
}

function median(values: number[]): number {
  const sorted = [...values].sort((a, b) => a - b)
  const middle = Math.floor(sorted.length / 2)
  return sorted.length % 2 ? sorted[middle]! : (sorted[middle - 1]! + sorted[middle]!) / 2
}

function versions(stack: StackConfig) {
  const inProject = (service: string) =>
    docker([
      'ps',
      '--quiet',
      '--filter',
      `label=com.docker.compose.project=${stackNames(stack).infraProject}`,
      '--filter',
      `label=com.docker.compose.service=${service}`,
    ]).trim()
  const rollhook = inProject('rollhook')
  const git = (...args: string[]) =>
    execFileSync('git', args, { cwd: ROOT, encoding: 'utf8' }).trim()
  const release = git('describe', '--tags', '--abbrev=0')
  return {
    docker: docker(['version', '--format', '{{.Server.Version}}']).trim(),
    compose: docker(['compose', 'version', '--short']).trim(),
    composeInRollhook: docker(['exec', rollhook, 'docker-compose', 'version', '--short']).trim(),
    traefik: /Version:\s+(\S+)/.exec(
      docker(['exec', inProject('traefik'), 'traefik', 'version']),
    )![1],
    // The server is built from the checkout: the last release it contains, and how many commits changed the server
    // since (0 means the measured server is that release).
    rollhook: release,
    serverCommitsSinceRelease: Number(
      git('rev-list', '--count', `${release}..HEAD`, '--', 'cmd', 'internal', 'go.mod', 'go.sum'),
    ),
  }
}

function cleanup(): void {
  removeStack(id)
  docker(['rmi', serverImage], { ignoreErrors: true })
}

async function main(): Promise<void> {
  sweepStale()
  buildServerImage(serverImage)
  assertCheckoutVisibleToDocker()
  await buildHelloImages([id])
  const [rollhookPort, traefikPort, oidcPort, sinkPort] = await freePorts(4)
  const stack: StackConfig = {
    id,
    serverImage,
    rollhookPort: rollhookPort!,
    traefikPort: traefikPort!,
    oidcPort: oidcPort!,
    sinkPort: sinkPort!,
    // RollHook's default, what a user gets.
    drainDelayMs: null,
  }
  try {
    const token = await setup(stack)
    const measured = versions(stack)
    const scenarios = BOOT_SECONDS.flatMap((bootSeconds) =>
      TOOLS.map((tool) => ({ tool, bootSeconds, runs: [] as Run[] })),
    )
    for (const bootSeconds of BOOT_SECONDS) {
      setBootDelay(stack, bootSeconds)
      // The two take turns, so a slower or faster stretch of the host falls on both.
      for (let n = 1; n <= RUNS; n++) {
        for (const tool of TOOLS) {
          await reset(stack)
          const run = await measure(stack, () =>
            tool === 'rollhook' ? rollhookDeploy(stack, token, 'v2') : composeUp(stack, 'v2'),
          )
          scenarios.find((s) => s.tool === tool && s.bootSeconds === bootSeconds)!.runs.push(run)
          console.log(
            `boot ${bootSeconds} s, ${tool}, run ${n}: ${run.failed} of ${run.sent} failed, ${run.secondsWithoutAnswer} s without an answer`,
          )
        }
      }
    }
    const result = {
      date: new Date().toISOString().slice(0, 10),
      command: 'make bench-gap',
      load: { requestsPerSecond: REQUESTS_PER_SECOND, secondsAfterNewVersion: TAIL_MS / 1000 },
      host: {
        os: platform(),
        arch: arch(),
        cpus: cpus().length,
        memoryGiB: Math.round(totalmem() / 2 ** 30),
        githubRunner: process.env.GITHUB_ACTIONS === 'true',
      },
      versions: measured,
      scenarios: scenarios.map(({ tool, bootSeconds, runs }) => ({
        tool,
        bootSeconds,
        median: {
          sent: median(runs.map((r) => r.sent)),
          failed: median(runs.map((r) => r.failed)),
          secondsWithoutAnswer: median(runs.map((r) => r.secondsWithoutAnswer)),
        },
        runs,
      })),
    }
    writeFileSync(RESULT, `${JSON.stringify(result, null, 2)}\n`)
    console.table(
      result.scenarios.map((s) => ({ tool: s.tool, bootSeconds: s.bootSeconds, ...s.median })),
    )
  } finally {
    await teardown(stack)
  }
}

for (const signal of ['SIGINT', 'SIGTERM'] as const) {
  process.on(signal, () => {
    cleanup()
    process.exit(130)
  })
}

let code = 1
try {
  await main()
  code = 0
} catch (err) {
  console.error(err)
} finally {
  cleanup()
}
process.exit(code)
