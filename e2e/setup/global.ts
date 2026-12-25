// Per-stack lifecycle, run by run.ts around the bun test process of each stack: setup starts the stack's
// infrastructure (Traefik, mock OIDC server, RollHook with its push receiver), pushes the hello-world images run.ts
// built from a second Docker daemon (the pusher) and starts the app at v1, which the push put into the deploying
// daemon; teardown removes all of it. The stack's config comes from run.ts; setup/stack.ts derives everything else.
import { execSync } from 'node:child_process'
import { copyFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import {
  composeEnv,
  docker,
  E2E_DIR,
  mintAccessToken,
  pushImage,
  removePusher,
  removeStack,
  stackNames,
  startPusher,
  type StackConfig,
  withDockerConfigLock,
} from './stack.ts'

const HELLO_WORLD_DIR = join(E2E_DIR, 'hello-world')
const TAGS = ['v1', 'v2', 'v-unhealthy']

function composeE2E(stack: StackConfig, args: string): void {
  const names = stackNames(stack)
  execSync(
    `docker compose -f ${E2E_DIR}/compose.e2e.yml --project-name ${names.infraProject} ${args}`,
    {
      stdio: 'inherit',
      env: { ...process.env, ...composeEnv(stack) },
    },
  )
}

// The hello-world app runs from a copy of its compose file in the stack's own directory: RollHook writes nothing there,
// but compose reads the .env beside the file, which carries the stack's id, network and registry host. The directory sits
// in the checkout because RollHook's container sees the checkout at the same path.
function composeHello(stack: StackConfig, args: string): void {
  const names = stackNames(stack)
  execSync(
    `docker compose --project-directory ${names.dir} --project-name ${names.helloProject} ${args}`,
    {
      stdio: 'inherit',
      env: {
        ...process.env,
        // Pass IMAGE_TAG explicitly: a stale .env must not override the stack's default.
        IMAGE_TAG: `${names.registryHost}/${names.helloImage}:v1`,
      },
    },
  )
}

function writeHelloProject(stack: StackConfig): void {
  const names = stackNames(stack)
  mkdirSync(names.dir, { recursive: true })
  copyFileSync(join(HELLO_WORLD_DIR, 'compose.yml'), join(names.dir, 'compose.yml'))
  writeFileSync(
    join(names.dir, '.env'),
    [
      `E2E_STACK=${stack.id}`,
      `E2E_NETWORK=${names.network}`,
      `E2E_REGISTRY=${names.registryHost}`,
      '',
    ].join('\n'),
  )
}

function printStackLogs(stack: StackConfig): void {
  console.error('E2E stack failed to start. Container states and logs:')
  for (const args of ['ps -a', 'logs --no-color --tail 50']) {
    try {
      composeE2E(stack, args)
    } catch (err) {
      console.error(`docker compose ${args} failed:`, err)
    }
  }
}

// Starts the stack and returns the push token every push and most requests of the suite use.
export async function setup(stack: StackConfig): Promise<string> {
  const names = stackNames(stack)
  const started = Date.now()
  const lap = (what: string): void =>
    console.log(`stack ${stack.id}: ${what} after ${((Date.now() - started) / 1000).toFixed(1)} s`)
  writeHelloProject(stack)

  // Start infrastructure (Traefik) and the RollHook container
  try {
    composeE2E(stack, 'up -d')

    // Wait for RollHook to be ready; the receiver is part of the same HTTP server
    await waitForUrl(`http://localhost:${stack.rollhookPort}/health`, 30_000)
  } catch (err) {
    // Compose only reports "container exited (1)"; the cause is in the container's log, which
    // teardown removes together with the container, so print it here.
    printStackLogs(stack)
    throw err
  }

  lap('RollHook up')

  // The push token every push and most requests of the suite use.
  const pushToken = mintAccessToken(stack, 'push', 'e2e-push')
  // Authenticate with the push receiver
  await withDockerConfigLock(() =>
    execSync(`docker login ${names.registryHost} --username rollhook --password-stdin`, {
      input: pushToken,
      stdio: ['pipe', 'inherit', 'inherit'],
    }),
  )

  // Push the images to RollHook from the pusher: the host daemon holds only what the receiver loaded into it.
  await startPusher(stack, pushToken)
  lap('pusher up')
  const push = (tag: string): Promise<void> =>
    pushImage(
      stack,
      `${names.helloImage}:${tag}`,
      `${names.registryHost}/${names.helloImage}:${tag}`,
    )
  // v1 first: the others share its layers, so pushed together they upload the same blobs again. The app starts at v1
  // while v2 and v-unhealthy go up.
  await push('v1')
  const rest = Promise.all(TAGS.slice(1).map(push))
  // Handled from the start: a push that fails before `await rest` must not end the run before its teardown.
  rest.catch(() => {})
  lap('v1 pushed')

  // Start hello-world app at v1, which the push of v1 loaded into the host daemon. --pull never: its compose file says
  // pull_policy: always, and RollHook serves no images.
  composeHello(stack, 'up -d --no-deps --pull never hello-world')

  // Wait for hello-world to be routable through Traefik before starting any tests.
  // Traefik discovers container labels within ~100ms but needs its healthcheck to pass
  // before routing. Without this wait, zero-downtime "v1 is running" assertion can fail.
  await waitForUrl(`http://localhost:${stack.traefikPort}/version`, 30_000)

  await rest
  // run.ts built the images on this daemon: drop its copies of the stack's tags, so the daemon holds nothing RollHook
  // did not deliver.
  docker(['rmi', ...TAGS.map((tag) => `${names.helloImage}:${tag}`)])
  lap('ready')
  return pushToken
}

export async function teardown(stack: StackConfig): Promise<void> {
  const names = stackNames(stack)
  const started = Date.now()
  // Rewrites the committed apps/dashboard/src/demo/data.json, so it is opt-in.
  if (process.env.EXPORT_DEMO === '1') {
    try {
      execSync(`bun ${E2E_DIR}/export-demo.ts`, {
        stdio: 'inherit',
        cwd: join(E2E_DIR, '..'),
        env: {
          ...process.env,
          ROLLHOOK_TOKEN: mintAccessToken(stack, 'read', 'e2e-export'),
          E2E_BASE_URL: `http://localhost:${stack.rollhookPort}`,
        },
      })
    } catch (err) {
      console.warn('demo export failed (non-fatal):', err)
    }
  }
  try {
    composeHello(stack, 'down -v -t 1')
  } finally {
    composeE2E(stack, 'down -v -t 1')
    removePusher(stack)
    removeStack(stack.id)
    await withDockerConfigLock(() =>
      execSync(`docker logout ${names.registryHost}`, { stdio: 'ignore' }),
    ).catch(() => {})
    console.log(`stack ${stack.id}: torn down in ${((Date.now() - started) / 1000).toFixed(1)} s`)
  }
}

async function waitForUrl(url: string, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url)
      if (res.ok) return
    } catch {}
    await new Promise((resolve) => setTimeout(resolve, 500))
  }
  throw new Error(`Service did not become ready within ${timeoutMs}ms: ${url}`)
}
