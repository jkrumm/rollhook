import type { JobResult } from './setup/fixtures'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

const DIR = fileURLToPath(new URL('.', import.meta.url))
const ROOT = join(DIR, '..')
const OUTPUT = join(ROOT, 'apps/dashboard/src/demo/data.json')

const BASE_URL = process.env.E2E_BASE_URL ?? 'http://localhost:7700'
const TOKEN = process.env.ROLLHOOK_SECRET ?? 'e2e-secret-token'

async function fetchLogs(jobId: string): Promise<string[]> {
  const res = await fetch(`${BASE_URL}/jobs/${jobId}/logs`, {
    headers: { Authorization: `Bearer ${TOKEN}` },
  })
  if (!res.ok || !res.body) return []
  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  const lines: string[] = []
  let buffer = ''
  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    buffer += decoder.decode(value, { stream: true })
    const parts = buffer.split('\n\n')
    buffer = parts.pop() ?? ''
    for (const part of parts) {
      if (!part.startsWith('data:')) continue // SSE comments, such as the keep-alive
      const line = part.replace(/^data: /, '').trim()
      if (line && line !== '[DONE]') lines.push(line)
    }
  }
  // Flush decoder and emit any trailing buffered event not terminated by \n\n
  buffer += decoder.decode()
  const tail = buffer.startsWith('data:') ? buffer.replace(/^data: /, '').trim() : ''
  if (tail && tail !== '[DONE]') lines.push(tail)
  return lines
}

async function main() {
  const res = await fetch(`${BASE_URL}/jobs?limit=50`, {
    headers: { Authorization: `Bearer ${TOKEN}` },
  })
  if (!res.ok) throw new Error(`Failed to fetch jobs: ${res.status}`)
  const allJobs = (await res.json()) as JobResult[]
  // Exclude non-terminal jobs — queued/running at teardown time are interrupted artifacts
  // that would be marked failed on next startup. They add noise to demo data.
  const jobs = allJobs.filter((j) => j.status === 'success' || j.status === 'failed')

  const logs: Record<string, string[]> = {}
  for (const job of jobs) {
    if (job.status === 'success' || job.status === 'failed') {
      logs[job.id] = await fetchLogs(job.id)
    }
  }

  // Redact machine-specific paths before committing demo data.
  const sanitize = (s: string) => s.replaceAll(ROOT, '/workspace/rollhook')
  const sanitizedJobs = jobs.map((j) => ({
    ...j,
    compose_path: j.compose_path ? sanitize(j.compose_path) : j.compose_path,
  }))
  const sanitizedLogs: Record<string, string[]> = {}
  for (const [id, lines] of Object.entries(logs)) sanitizedLogs[id] = lines.map(sanitize)

  const data = {
    generated: new Date().toISOString(),
    jobs: sanitizedJobs,
    logs: sanitizedLogs,
  }
  writeFileSync(OUTPUT, `${JSON.stringify(data, null, 2)}\n`)
  console.warn(`Exported ${jobs.length} jobs to ${OUTPUT}`)
}

main().catch((err) => {
  console.error('demo export failed:', err)
  process.exit(1)
})
