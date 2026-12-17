// The E2E driver (`bun run test`): builds the images once, starts two stacks and runs half of the test files in each,
// one vitest process per stack. A file of one stack runs after the other (they share the hello-world app); the two
// stacks share nothing (setup/stack.ts), so they run side by side, and so do two runs on one Docker host.
//
//   bun run test                       every file, two stacks
//   bun run test tests/auth.test.ts    the named files, one stack
//   EXPORT_DEMO=1 bun run test         one stack: the demo export reads the jobs of the whole suite from one server
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { readdirSync } from 'node:fs'
import { join, relative } from 'node:path'
import process from 'node:process'
import {
  docker,
  E2E_DIR,
  freePorts,
  removeStack,
  ROOT,
  sweepStale,
  type StackConfig,
} from './setup/stack.ts'

// Measured seconds per file (a run on the dev host with the default drain delay), the weights of the split.
// A file missing here counts as DEFAULT_SECONDS.
const FILE_SECONDS: Record<string, number> = {
  'tests/zero-downtime.test.ts': 40,
  'tests/queue.test.ts': 23,
  'tests/rollout-failure.test.ts': 21,
  'tests/push.test.ts': 40,
  'tests/shutdown.test.ts': 30,
  'tests/deploy.test.ts': 12,
  'tests/first-deploy.test.ts': 30,
  'tests/services.test.ts': 30,
  'tests/cli.test.ts': 65,
  'tests/jobs.test.ts': 12,
  'tests/auth.test.ts': 1,
  'tests/oidc.test.ts': 1,
  'tests/failure.test.ts': 1,
  'tests/health.test.ts': 1,
  'tests/telemetry.test.ts': 15,
}
const DEFAULT_SECONDS = 10
// zero-downtime.test.ts measures dropped requests against the default drain window, so its stack keeps the default.
const DEFAULT_DRAIN_FILE = 'tests/zero-downtime.test.ts'
// The stack without it drains in this time: the old containers stop sooner, each rollout is 4 s shorter.
const FAST_DRAIN_MS = 1000
const SERVER_IMAGE_REPO = 'rollhook-e2e-server'
const HELLO_DIR = join(E2E_DIR, 'hello-world')

export function splitFiles(files: string[], stackCount: number): string[][] {
  const groups: { files: string[]; seconds: number }[] = Array.from({ length: stackCount }, () => ({
    files: [],
    seconds: 0,
  }))
  const seconds = (file: string): number => FILE_SECONDS[file] ?? DEFAULT_SECONDS
  const sorted = [...files].sort((a, b) => seconds(b) - seconds(a) || a.localeCompare(b))
  for (const file of sorted) {
    const group =
      file === DEFAULT_DRAIN_FILE
        ? groups[0]!
        : groups.reduce((min, g) => (g.seconds < min.seconds ? g : min))
    group.files.push(file)
    group.seconds += seconds(file)
  }
  return groups.map((g) => g.files.sort())
}

function imageExists(image: string): boolean {
  try {
    docker(['image', 'inspect', image])
    return true
  } catch {
    return false
  }
}

function buildServerImage(image: string): void {
  // CI builds the image with BuildKit's GitHub cache before the suite. Anywhere else an existing tag may come
  // from an older checkout, so build; the layer cache keeps it cheap. GITHUB_ACTIONS rather than CI, which local
  // tools and agent shells set too.
  if (process.env.GITHUB_ACTIONS === 'true' && imageExists(`${SERVER_IMAGE_REPO}:latest`)) {
    docker(['tag', `${SERVER_IMAGE_REPO}:latest`, image])
    return
  }
  execFileSync('docker', ['build', '-t', image, '-f', join(ROOT, 'Dockerfile'), ROOT], {
    stdio: 'inherit',
  })
}

// A daemon in a VM (Colima, Docker Desktop) mounts a path it does not share as an empty directory instead of
// failing, so the stack's containers would start without their files.
function assertCheckoutVisibleToDocker(image: string): void {
  try {
    execFileSync(
      'docker',
      [
        'run',
        '--rm',
        '-v',
        `${E2E_DIR}:/probe:ro`,
        '--entrypoint',
        'test',
        image,
        '-f',
        '/probe/compose.e2e.yml',
      ],
      { stdio: ['ignore', 'ignore', 'pipe'] },
    )
  } catch (err) {
    // `test` exits 1 for a missing file; anything else is docker itself failing.
    if ((err as { status?: number }).status !== 1) throw err
    throw new Error(
      `The Docker daemon cannot see this checkout: a bind mount of ${E2E_DIR} is empty in the container. Share ${ROOT} (or a parent) with the Docker VM (Colima: \`mounts\` in colima.yaml, then restart Colima; Docker Desktop: file sharing) and re-run.`,
      { cause: err },
    )
  }
}

// Group that owns the Docker socket as seen from inside a container. Asking a container (instead of stat-ing the
// host path) gives the right answer on Linux and on Docker Desktop. Returns an env that runs RollHook as its non-root
// user with that group, or root when the gid cannot be resolved.
function resolveSocketEnv(image: string): Record<string, string> {
  try {
    const gid = docker([
      'run',
      '--rm',
      '--entrypoint',
      'stat',
      '-v',
      '/var/run/docker.sock:/var/run/docker.sock',
      image,
      '-c',
      '%g',
      '/var/run/docker.sock',
    ]).trim()
    if (/^\d+$/.test(gid)) return { DOCKER_GID: gid }
  } catch {}
  console.warn('Could not resolve the Docker socket gid; running RollHook as root in E2E')
  return { E2E_USER: 'root' }
}

// The three hello-world images are built once, under the first stack's repository name and tagged for the others:
// v1 and v2 differ by BUILD_VERSION, v-unhealthy starts on port 3000 but answers /health with 503
// (rollout-failure.test.ts uses it to exercise the health-check failure and the rollback).
async function buildHelloImages(ids: string[]): Promise<void> {
  const variants = [
    { tag: 'v1', args: ['--build-arg', 'BUILD_VERSION=v1'] },
    { tag: 'v2', args: ['--build-arg', 'BUILD_VERSION=v2'] },
    { tag: 'v-unhealthy', args: ['-f', join(HELLO_DIR, 'Dockerfile.unhealthy')] },
  ]
  await Promise.all(
    variants.map(
      ({ tag, args }) =>
        new Promise<void>((resolve, reject) => {
          const child = spawn(
            'docker',
            ['build', '-t', `rollhook-e2e-hello-${ids[0]}:${tag}`, ...args, HELLO_DIR],
            {
              stdio: ['ignore', 'pipe', 'pipe'],
            },
          )
          let output = ''
          child.stdout.on('data', (chunk) => (output += chunk))
          child.stderr.on('data', (chunk) => (output += chunk))
          child.on('close', (code) =>
            code === 0 ? resolve() : reject(new Error(`docker build ${tag} failed:\n${output}`)),
          )
        }),
    ),
  )
  for (const id of ids.slice(1)) {
    for (const { tag } of variants)
      docker(['tag', `rollhook-e2e-hello-${ids[0]}:${tag}`, `rollhook-e2e-hello-${id}:${tag}`])
  }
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

function runVitest(
  stack: StackConfig,
  label: string,
  files: string[],
  env: Record<string, string>,
): Promise<number> {
  const junitDir = process.env.FACTORY_JUNIT_DIR
  const junit = junitDir
    ? [
        '--reporter=default',
        '--reporter=junit',
        `--outputFile.junit=${join(junitDir, `e2e-${label}.xml`)}`,
      ]
    : []
  return new Promise((resolve) => {
    const child = spawn('bun', ['run', 'vitest', 'run', ...files, ...junit], {
      cwd: E2E_DIR,
      env: { ...process.env, ...env, E2E_STACK_CONFIG: JSON.stringify(stack) },
      stdio: ['ignore', 'pipe', 'pipe'],
    })
    children.push(child)
    prefixLines(`[${label}] `, child.stdout, process.stdout)
    prefixLines(`[${label}] `, child.stderr, process.stderr)
    child.on('close', (code) => resolve(code ?? 1))
  })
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
  assertCheckoutVisibleToDocker(serverImage)
  const socketEnv = resolveSocketEnv(serverImage)
  await buildHelloImages(ids)

  const stacks: StackConfig[] = []
  for (const [i, id] of ids.entries()) {
    const [rollhookPort, traefikPort, oidcPort, sinkPort] = await freePorts(4)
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

  const codes = await Promise.all(
    stacks.map((s, i) => runVitest(s, letters[i]!, groups[i]!, socketEnv)),
  )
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
