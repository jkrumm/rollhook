// Runs the commands of the guides (apps/marketing/src/guides) as written, each guide in its own throwaway Docker daemon
// (docker:29-dind), so a guide's `docker swarm init` never touches this machine's daemon. Run through `make guides-verify`.
// A fenced block with a title is written to that file; a bash block is run, in one shell; one marked `probe` runs beside
// the block after it, as in a second terminal.
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'

const GUIDES = join(import.meta.dirname, '../../apps/marketing/src/guides')
// The second guide starts from the first one's app, so it takes these files from it.
const PAGES: Record<string, string[]> = {
  'zero-downtime-docker-compose': [],
  'docker-compose-rolling-update-without-swarm': ['server.ts', 'Dockerfile', 'compose.yml'],
}
const FIRST = 'zero-downtime-docker-compose'

interface Block {
  lang: string
  title: string | undefined
  probe: boolean
  body: string
}

function blocks(page: string): Block[] {
  const source = readFileSync(join(GUIDES, `${page}.mdx`), 'utf8')
  return [...source.matchAll(/^```(\w+)([^\n]*)\n([\s\S]*?)^```$/gm)].map((m) => ({
    lang: m[1]!,
    title: /title="([^"]+)"/.exec(m[2]!)?.[1],
    probe: /\bprobe\b/.test(m[2]!),
    body: m[3]!,
  }))
}

// Not on the page: the hand script must keep the old container when the new image never gets healthy.
const BROKEN = `printf 'FROM my-api:v1\\nCMD ["sleep", "600"]\\n' | docker build -q -t my-api:broken -
before=$(docker compose ps -q my-api)
if ./deploy.sh my-api:broken; then echo 'deploy.sh accepted a broken image'; exit 1; fi
[ "$(docker compose ps -aq my-api)" = "$before" ]
curl -fsS http://localhost:8080/
`

// What the pages say of a probe: every request answers 200, except beside a plain up -d.
const PLAIN_UP = /^IMAGE_TAG=\S+ docker compose up -d\s*$/
const ALL_OK = `awk '$2 != 200 || $1 != 300 { bad = 1 } END { exit bad || NR != 1 }' /tmp/probe`
const DROPS = `awk '$2 != 200 { bad = 1 } END { exit !bad }' /tmp/probe`

const writeFile = (b: Block) => `cat > ${b.title} <<'GUIDE_EOF'\n${b.body}GUIDE_EOF\n`

function script(page: string, shared: string[]): string {
  let out = 'set -euo pipefail\nmkdir -p /guide\ncd /guide\n'
  for (const b of blocks(FIRST)) if (b.title && shared.includes(b.title)) out += writeFile(b)
  let probe = 0
  let waiting = false
  for (const b of blocks(page)) {
    if (b.title) out += writeFile(b)
    else if (b.lang !== 'bash') continue
    else if (b.probe) {
      out += `echo '--- probe ${++probe}'\n(\n${b.body}) > /tmp/probe 2>&1 &\nsleep 2\n`
      waiting = true
    } else {
      out += `set -x\n${b.body}set +x\n`
      if (b.body.startsWith('./deploy.sh')) out += BROKEN
      if (waiting) out += `wait\ncat /tmp/probe\n${PLAIN_UP.test(b.body) ? DROPS : ALL_OK}\n`
      waiting = false
    }
  }
  return out
}

const docker = (args: string[], input?: string) =>
  execFileSync('docker', args, {
    input,
    encoding: 'utf8',
    maxBuffer: 2 ** 26,
    stdio: ['pipe', 'pipe', 'inherit'],
  })

const only = process.argv[2]
for (const [page, shared] of Object.entries(PAGES)) {
  if (only && page !== only) continue
  const name = `rollhook-guides-${process.pid}`
  console.log(`=== ${page}`)
  docker([
    'run',
    '-d',
    '--privileged',
    '--name',
    name,
    '-e',
    'DOCKER_TLS_CERTDIR=',
    'docker:29-dind',
  ])
  try {
    docker([
      'exec',
      name,
      'sh',
      '-c',
      'apk add -q bash curl openssl && timeout 60 sh -c "until docker info >/dev/null 2>&1; do sleep 1; done"',
    ])
    docker(['exec', '-i', name, 'sh', '-c', 'cat > /run.sh'], script(page, shared))
    // Detached and polled: an attached `docker exec` can lose its stream in a quiet stretch and still report success.
    docker(['exec', '-d', name, 'sh', '-c', 'bash /run.sh > /run.log 2>&1; echo $? > /run.rc'])
    // Short execs from here, for the same reason. `cat` of a file not there yet exits 0 with nothing.
    const rc = () => docker(['exec', name, 'sh', '-c', 'cat /run.rc 2>/dev/null || true']).trim()
    for (const end = Date.now() + 900_000; rc() === '' && Date.now() < end;) Bun.sleepSync(2000)
    console.log(docker(['exec', name, 'cat', '/run.log']))
    if (rc() !== '0') process.exitCode = 1
  } finally {
    docker(['rm', '-f', '-v', name])
  }
}
