// The E2E driver (`bun run test`): builds the images once, starts two stacks and runs half of the test files in each,
// one bun test process per stack. A file of one stack runs after the other (they share the hello-world app); the two
// stacks share nothing (setup/stack.ts), so they run side by side, and so do two runs on one Docker host.
//
//   bun run test                       every file, two stacks
//   bun run test tests/deploy.test.ts  the named files, one stack
//   EXPORT_DEMO=1 bun run test         one stack: the demo export reads the jobs of the whole suite from one server
import { spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { readdirSync } from 'node:fs'
import { join, relative } from 'node:path'
import process from 'node:process'
import {
  docker,
  E2E_DIR,
  freePorts,
  removeStack,
  sweepStale,
  type StackConfig,
} from './setup/stack.ts'
import { setup, teardown } from './setup/global.ts'
import {
  assertCheckoutVisibleToDocker,
  buildHelloImages,
  buildServerImage,
  SERVER_IMAGE_REPO,
} from './setup/images.ts'

// Measured seconds per file (one CI run of the whole suite, from the file's first line to the next file's), the
// weights of the split. A file missing here counts as DEFAULT_SECONDS.
const FILE_SECONDS: Record<string, number> = {
  'tests/cli.test.ts': 50,
  'tests/first-deploy.test.ts': 35,
  'tests/zero-downtime.test.ts': 33,
  'tests/crash.test.ts': 25,
  'tests/shutdown.test.ts': 21,
  'tests/rollout-failure.test.ts': 20,
  'tests/services.test.ts': 19,
  'tests/telemetry.test.ts': 11,
  'tests/compose-set.test.ts': 20,
  'tests/push.test.ts': 7,
  'tests/deploy.test.ts': 6,
  'tests/socket.test.ts': 1,
}
const DEFAULT_SECONDS = 10
// zero-downtime.test.ts measures dropped requests against the default drain window, so its stack keeps the default.
const DEFAULT_DRAIN_FILE = 'tests/zero-downtime.test.ts'
// That stack drains slower, so it takes the files that lose little by it: no or few successful rollouts. The others
// fill the faster stack first.
const DEFAULT_DRAIN_STACK = new Set([
  DEFAULT_DRAIN_FILE,
  'tests/crash.test.ts',
  'tests/rollout-failure.test.ts',
  'tests/shutdown.test.ts',
  'tests/socket.test.ts',
  'tests/telemetry.test.ts',
])
// The stack without it drains in this time: the old containers stop sooner, each rollout is 4 s shorter.
const FAST_DRAIN_MS = 1000
// The timeout of every test and hook (bun test's default is 5 s; a rollout takes longer).
const TEST_TIMEOUT_MS = 120_000
export function splitFiles(files: string[], stackCount: number): string[][] {
  const groups: { files: string[]; seconds: number }[] = Array.from({ length: stackCount }, () => ({
    files: [],
    seconds: 0,
  }))
  const seconds = (file: string): number => FILE_SECONDS[file] ?? DEFAULT_SECONDS
  // The pinned files first, so the split of the others sees their weight.
  const pinned = (file: string): number => Number(DEFAULT_DRAIN_STACK.has(file))
  const sorted = [...files].sort(
    (a, b) => pinned(b) - pinned(a) || seconds(b) - seconds(a) || a.localeCompare(b),
  )
  for (const file of sorted) {
    const group = DEFAULT_DRAIN_STACK.has(file)
      ? groups[0]!
      : groups.reduce((min, g) => (g.seconds < min.seconds ? g : min))
    group.files.push(file)
    group.seconds += seconds(file)
  }
  return groups.map((g) => g.files.sort())
}

function prefixLines(
  prefix: string,
  stream: NodeJS.ReadableStream,
  sink: NodeJS.WriteStream,
): void {
  let rest = ''
  stream.on('data', (chunk: Buffer) => {
    const parts = (rest + chunk.toString()).split('\n')
    rest = parts.pop() ?? ''
    for (const line of parts) sink.write(`${prefix}${line}\n`)
  })
  stream.on('end', () => {
    if (rest) sink.write(`${prefix}${rest}\n`)
  })
}

function runBunTest(
  stack: StackConfig,
  pushToken: string,
  label: string,
  files: string[],
): Promise<number> {
  const junitDir = process.env.FACTORY_JUNIT_DIR
  const junit = junitDir
    ? ['--reporter=junit', `--reporter-outfile=${join(junitDir, `e2e-${label}.xml`)}`]
    : []
  return new Promise((resolve) => {
    const child = spawn('bun', ['test', `--timeout=${TEST_TIMEOUT_MS}`, ...files, ...junit], {
      cwd: E2E_DIR,
      env: { ...process.env, E2E_STACK_CONFIG: JSON.stringify(stack), E2E_PUSH_TOKEN: pushToken },
      stdio: ['ignore', 'pipe', 'pipe'],
    })
    children.push(child)
    prefixLines(`[${label}] `, child.stdout, process.stdout)
    prefixLines(`[${label}] `, child.stderr, process.stderr)
    child.on('close', (code) => resolve(code ?? 1))
  })
}

// One stack from start to end: its infrastructure, the tests of its files in one bun test process, then its teardown.
async function runStack(stack: StackConfig, label: string, files: string[]): Promise<number> {
  try {
    const pushToken = await setup(stack)
    return await runBunTest(stack, pushToken, label, files)
  } catch (err) {
    console.error(`[${label}] ${String(err)}`)
    return 1
  } finally {
    await teardown(stack).catch((err) =>
      console.error(`[${label}] teardown failed: ${String(err)}`),
    )
  }
}

const children: ReturnType<typeof spawn>[] = []
const run = randomBytes(3).toString('hex')
const serverImage = `${SERVER_IMAGE_REPO}:${run}`
let ids: string[] = []

function cleanup(): void {
  for (const id of ids) removeStack(id)
  docker(['rmi', serverImage], { ignoreErrors: true })
}

async function main(): Promise<number> {
  const started = Date.now()
  const named = process.argv.slice(2).filter((arg) => !arg.startsWith('-'))
  const all = readdirSync(join(E2E_DIR, 'tests'))
    .filter((f) => f.endsWith('.test.ts'))
    .map((f) => `tests/${f}`)
    .sort()
  const files = named.length > 0 ? named.map((f) => relative(E2E_DIR, join(process.cwd(), f))) : all
  const single = named.length > 0 || process.env.EXPORT_DEMO === '1'
  const groups = single ? [files] : splitFiles(files, 2)
  const letters = ['a', 'b']
  ids = groups.map((_, i) => `${run}${letters[i]}`)

  const swept = sweepStale()
  if (swept.length > 0) console.warn(`Removed stale E2E stacks: ${swept.join(', ')}`)

  buildServerImage(serverImage)
  assertCheckoutVisibleToDocker()
  await buildHelloImages(ids)

  // One call for every stack: freePorts closes its probes when it returns, so a call per stack could give two stacks
  // the same host port (PR 236 run 51803754525: "Bind for 0.0.0.0:28265 failed").
  const ports = await freePorts(4 * ids.length)
  const stacks: StackConfig[] = []
  for (const [i, id] of ids.entries()) {
    const [rollhookPort, traefikPort, oidcPort, sinkPort] = ports.slice(4 * i, 4 * i + 4)
    stacks.push({
      id,
      serverImage,
      rollhookPort: rollhookPort!,
      traefikPort: traefikPort!,
      oidcPort: oidcPort!,
      sinkPort: sinkPort!,
      drainDelayMs: groups[i]!.includes(DEFAULT_DRAIN_FILE) || single ? null : FAST_DRAIN_MS,
    })
  }
  console.log(
    stacks.map((s, i) => `[${letters[i]}] stack ${s.id}: ${groups[i]!.join(' ')}`).join('\n'),
  )
  console.log(`Images ready in ${Math.round((Date.now() - started) / 1000)} s`)

  const codes = await Promise.all(stacks.map((s, i) => runStack(s, letters[i]!, groups[i]!)))
  console.log(`E2E finished in ${Math.round((Date.now() - started) / 1000)} s`)
  return codes.find((c) => c !== 0) ?? 0
}

for (const signal of ['SIGINT', 'SIGTERM'] as const) {
  process.on(signal, () => {
    for (const child of children) child.kill(signal)
    cleanup()
    process.exit(130)
  })
}

let code = 1
try {
  code = await main()
} catch (err) {
  console.error(err)
} finally {
  cleanup()
}
process.exit(code)
