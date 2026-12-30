// The images of a run, built from the checkout on the host daemon: run.ts and bench/compose-gap.ts.
import { execFileSync, spawn } from 'node:child_process'
import { join } from 'node:path'
import process from 'node:process'
import { docker, E2E_DIR, ROOT } from './stack.ts'

export const SERVER_IMAGE_REPO = 'rollhook-e2e-server'
const HELLO_DIR = join(E2E_DIR, 'hello-world')

function imageExists(image: string): boolean {
  try {
    docker(['image', 'inspect', image])
    return true
  } catch {
    return false
  }
}

export function buildServerImage(image: string): void {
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
// The server image holds no shell and no coreutils, so the probe below runs in a small throw-away image.
const PROBE_IMAGE = 'alpine:3.25'

export function assertCheckoutVisibleToDocker(): void {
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
        PROBE_IMAGE,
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

// The three hello-world images are built once, under the first stack's repository name and tagged for the others:
// v1 and v2 differ by BUILD_VERSION, v-unhealthy starts on port 3000 but answers /health with 503
// (rollout-failure.test.ts uses it to exercise the health-check failure and the rollback).
export async function buildHelloImages(ids: string[]): Promise<void> {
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
