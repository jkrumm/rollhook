/** The ways to ship: what a person, a workflow, a hook, a script and an agent each hand to RollHook. */
import type { Row } from './code'
import { DOCS } from './words'

export type Way = {
  readonly id: string
  readonly label: string
  /** Where the lines live: a terminal, a file, a chat. */
  readonly place: string
  readonly rows: readonly Row[]
  readonly copy: string
  readonly note: string
  readonly href: string
}

const lines = (rows: readonly Row[]) => rows.map(([text]) => text).join('\n')

const COMMAND: readonly Row[] = [
  ['$ rollhook ship my-api'],
  ['[ship] building my-api:9f2c1ab for linux/arm64', 'quiet'],
  ['[ship] pushing my-api:9f2c1ab', 'quiet'],
  ['[executor] Deployment successful: my-api', 'quiet'],
]
const STEP: readonly Row[] = [
  ['- uses: jkrumm/rollhook-action@v1'],
  ['  with:', 'quiet'],
  ['    url: ${{ vars.ROLLHOOK_URL }}'],
  ['    image_name: my-api'],
]
const GIT: readonly Row[] = [
  ["git config alias.ship '!git diff --stat --exit-code HEAD && git push && rollhook ship my-api'"],
  ['git ship'],
]
const API: readonly Row[] = [
  ['docker push "$IMAGE"'],
  ['curl "$ROLLHOOK_URL/deploy" \\'],
  ['  -H "Authorization: Bearer $ROLLHOOK_TOKEN" \\', 'quiet'],
  ['  --json "{\\"image_tag\\": \\"$IMAGE\\"}"'],
]
const AGENT: readonly Row[] = [
  ['Ship my-api with the rollhook CLI.'],
  ['If the deploy fails, find out why and fix it.'],
]

export const WAYS: readonly Way[] = [
  {
    id: 'command',
    label: 'Command',
    place: 'Terminal',
    rows: COMMAND,
    copy: 'rollhook ship my-api',
    note: 'Checks, builds, pushes, deploys and follows the log.',
    href: DOCS.ship,
  },
  {
    id: 'actions',
    label: 'GitHub',
    place: '.github/workflows/deploy.yml',
    rows: STEP,
    copy: lines(STEP),
    note: 'No deploy secret: GitHub signs the job in.',
    href: DOCS.actions,
  },
  {
    id: 'git',
    label: 'Git',
    place: 'Terminal',
    rows: GIT,
    copy: lines(GIT),
    note: 'Pushes what you committed, then ships it.',
    href: `${DOCS.ship}#with-git-push`,
  },
  {
    id: 'api',
    label: 'API',
    place: 'Any script',
    rows: API,
    copy: lines(API),
    note: 'One request deploys an image you pushed.',
    href: DOCS.api,
  },
  {
    id: 'agent',
    label: 'Agent',
    place: 'Prompt',
    rows: AGENT,
    copy: lines(AGENT),
    note: 'It reads JSON, exit codes and the next command to run.',
    href: DOCS.agents,
  },
]
