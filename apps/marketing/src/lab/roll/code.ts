/** The code the page shows and the text its copy buttons hold. The full files are the docs' own, read at build time. */
import actions from '../../docs/github-actions.mdx?raw'
import agents from '../../docs/agents.mdx?raw'
import quickstart from '../../docs/quickstart.mdx?raw'

function fence(page: string, title: string): string {
  const lines = page.split('\n')
  const open = lines.findIndex(
    (line) => line.trimStart().startsWith('```') && line.includes(`title="${title}"`),
  )
  const close = lines.findIndex((line, at) => at > open && line.trim() === '```')
  if (open < 0 || close < 0) throw new Error(`the docs have no code block titled ${title}`)
  const body = lines.slice(open + 1, close)
  const indent = Math.min(
    ...body.filter((line) => line.trim() !== '').map((line) => line.search(/\S/)),
  )
  return body.map((line) => line.slice(indent)).join('\n')
}

export const PROMPT = fence(agents, 'Prompt')
/** The prompt without the docs' line breaks inside a sentence, for a box of any width. */
export const PROMPT_FLOW = PROMPT.replace(/([^.\n])\n/g, '$1 ')
export const COMPOSE_FILE = fence(quickstart, 'compose.yml')
export const WORKFLOW_FILE = fence(actions, '.github/workflows/deploy.yml')

/** `quiet` is what the file has anyway, `joint` the row that ties the two files together. */
export type Row = readonly [text: string, weight?: 'quiet' | 'joint']

export const WORKFLOW: readonly Row[] = [
  ['permissions:', 'quiet'],
  ['  id-token: write'],
  ['  contents: read', 'quiet'],
  ['steps:', 'quiet'],
  ['  - uses: actions/checkout@v4', 'quiet'],
  ['  - uses: jkrumm/rollhook-action@v1'],
  ['    with:'],
  ['      url: ${{ vars.ROLLHOOK_URL }}'],
  ['      image_name: my-api', 'joint'],
]

export const COMPOSE: readonly Row[] = [
  ['services:', 'quiet'],
  ['  my-api:', 'quiet'],
  ['    image: rollhook.example.com/my-api:latest', 'joint'],
  ['    healthcheck:'],
  ['      test: [CMD, curl, -f, http://localhost:3000/health]'],
  ['    labels:'],
  ['      - rollhook.allowed_repos=myorg/my-api'],
  ['    networks: [proxy]', 'quiet'],
]
