import type { JobResult } from './setup/fixtures'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

const DIR = fileURLToPath(new URL('.', import.meta.url))
const ROOT = join(DIR, '..')
const OUTPUT = join(ROOT, 'apps/dashboard/src/demo/data.json')

const BASE_URL = process.env.E2E_BASE_URL ?? 'http://localhost:7700'
const TOKEN = process.env.ROLLHOOK_TOKEN
if (!TOKEN)
  throw new Error('set ROLLHOOK_TOKEN to a read token: rollhook token create --scope read')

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

async function fetchJson<T>(path: string): Promise<T> {
  const res = await fetch(`${BASE_URL}${path}`, { headers: { Authorization: `Bearer ${TOKEN}` } })
  if (!res.ok) throw new Error(`Failed to fetch ${path}: ${res.status}`)
  return (await res.json()) as T
}

// The saved output of a failed rollout; undefined when the job has none (404).
async function fetchContainerLog(jobId: string): Promise<string | undefined> {
  const res = await fetch(`${BASE_URL}/jobs/${jobId}/container-logs`, {
    headers: { Authorization: `Bearer ${TOKEN}` },
  })
  return res.ok ? res.text() : undefined
}

// Writes what this server answers in the shape src/demo/server.ts plays back (its DemoData). It replaces the
// written example set of the dashboard, which is the picture on the website: export only to look at real data.
async function main() {
  const allJobs = await fetchJson<JobResult[]>('/jobs?limit=30')
  const services = await fetchJson<unknown[]>('/services')
  // Exclude non-terminal jobs — queued/running at teardown time are interrupted artifacts
  // that would be marked failed on next startup. They add noise to demo data.
  const jobs = allJobs.filter((j) => j.status === 'success' || j.status === 'failed')

  const logs: Record<string, string[]> = {}
  const containerLogs: Record<string, string> = {}
  for (const job of jobs) {
    logs[job.id] = await fetchLogs(job.id)
    const output = job.failure?.container && (await fetchContainerLog(job.id))
    if (output) containerLogs[job.id] = output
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
    services,
    jobs: sanitizedJobs,
    logs: sanitizedLogs,
    container_logs: containerLogs,
  }
  writeFileSync(OUTPUT, `${JSON.stringify(data, null, 2)}\n`)
  console.warn(`Exported ${jobs.length} jobs to ${OUTPUT}`)
}

main().catch((err) => {
  console.error('demo export failed:', err)
  process.exit(1)
})
