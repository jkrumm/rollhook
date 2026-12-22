import { createHash } from 'node:crypto'
import { mkdir, readdir, readFile, writeFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import type { AstroIntegration } from 'astro'

// The Agent Skills Discovery draft, v0.2.0 (github.com/cloudflare/agent-skills-discovery-rfc).
const SCHEMA = 'https://schemas.agentskills.io/discovery/0.2.0/schema.json'
const PATH = '.well-known/agent-skills'
const SKILLS = new URL('../../../skills/', import.meta.url)

function field(skill: string, key: string): string {
  const front = /^---\n([\s\S]*?)\n---/.exec(skill)?.[1] ?? ''
  const value = new RegExp(`^${key}: *(.+)$`, 'm').exec(front)?.[1]?.trim()
  if (!value) throw new Error(`SKILL.md has no ${key}`)
  return value
}

/** Publishes the repo's `skills/<name>/SKILL.md` files with their index, so an agent finds them from the domain. */
export function agentSkills(): AstroIntegration {
  return {
    name: 'rollhook:agent-skills',
    hooks: {
      'astro:build:done': async ({ dir }) => {
        const out = fileURLToPath(new URL(`${PATH}/`, dir))
        const skills = []
        for (const name of (await readdir(SKILLS)).toSorted()) {
          const text = await readFile(new URL(`${name}/SKILL.md`, SKILLS), 'utf8')
          if (field(text, 'name') !== name)
            throw new Error(`skills/${name}: the name must be the directory`)
          await mkdir(out + name, { recursive: true })
          await writeFile(`${out}${name}/SKILL.md`, text)
          skills.push({
            name,
            type: 'skill-md',
            description: field(text, 'description'),
            url: `/${PATH}/${name}/SKILL.md`,
            digest: `sha256:${createHash('sha256').update(text).digest('hex')}`,
          })
        }
        await writeFile(
          `${out}index.json`,
          `${JSON.stringify({ $schema: SCHEMA, skills }, null, 2)}\n`,
        )
      },
    },
  }
}
