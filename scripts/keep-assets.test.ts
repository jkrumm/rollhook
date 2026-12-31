import { afterAll, beforeAll, expect, test } from 'bun:test'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { HISTORY, keepAssets, nextHistory } from '../apps/marketing/integrations/keep-assets.ts'

const now = new Date('2027-01-10T00:00:00.000Z')

test('keeps a file for a week after the last deploy that built it', () => {
  const previous = {
    '_astro/current.css': null,
    '_astro/recent.css': '2027-01-04T00:00:00.000Z',
    '_astro/old.css': '2027-01-02T00:00:00.000Z',
    '_astro/back.css': '2027-01-09T00:00:00.000Z',
  }
  expect(nextHistory(previous, ['_astro/new.css', '_astro/back.css'], now)).toEqual({
    '_astro/current.css': now.toISOString(),
    '_astro/recent.css': '2027-01-04T00:00:00.000Z',
    '_astro/back.css': null,
    '_astro/new.css': null,
  })
})

let root: string
let live: Record<string, string> = {}
let status = 404
const server = Bun.serve({
  port: 0,
  fetch(req) {
    const body = live[new URL(req.url).pathname]
    return body === undefined ? new Response('page', { status }) : new Response(body)
  },
})

beforeAll(async () => {
  root = await mkdtemp(join(tmpdir(), 'keep-assets-'))
  await mkdir(join(root, '_astro/fonts'), { recursive: true })
  await mkdir(join(root, 'demo/assets'), { recursive: true })
  await writeFile(join(root, '_astro/fonts/a.woff2'), 'font')
  await writeFile(join(root, 'demo/assets/new.js'), 'new')
})

afterAll(async () => {
  await server.stop(true)
  await rm(root, { recursive: true, force: true })
})

const written = async () => JSON.parse(await readFile(join(root, HISTORY), 'utf8')).files

test('a site without a history adds nothing and starts one', async () => {
  expect(await keepAssets(root, server.url.href, now)).toBe(0)
  expect(await written()).toEqual({ '_astro/fonts/a.woff2': null, 'demo/assets/new.js': null })
})

test('adds the earlier files to the build, and forgets one the site no longer has', async () => {
  live = {
    [`/${HISTORY}`]: JSON.stringify({
      files: { '_astro/index.old.css': null, '_astro/gone.css': null, '_astro/../x': null },
    }),
    '/_astro/index.old.css': 'body{}',
  }
  expect(await keepAssets(root, server.url.href, now)).toBe(1)
  expect(await readFile(join(root, '_astro/index.old.css'), 'utf8')).toBe('body{}')
  expect((await written())['_astro/index.old.css']).toBe(now.toISOString())
  expect(Object.keys(await written())).not.toContain('_astro/gone.css')
  expect(Object.keys(await written())).not.toContain('_astro/../x')
})

test('fails when the site cannot say what it serves', async () => {
  live = { [`/${HISTORY}`]: '{}' }
  await expect(keepAssets(root, server.url.href, now)).rejects.toThrow('no list')
  live = {}
  status = 503
  await expect(keepAssets(root, server.url.href, now)).rejects.toThrow('503')
})
