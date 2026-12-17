import { Button } from 'basalt-ui/ui/button'
import { Field } from 'basalt-ui/ui/field'
import { PasswordInput } from 'basalt-ui/ui/password-input'
import { CodeBlock } from 'basalt-ui/content'
import { Page, PageBar } from 'basalt-ui/page'
import { tokenStore } from '../lib/token'

const MINT = 'docker exec rollhook rollhook token create --scope read'

export function TokenEntry() {
  function submit(e: React.SubmitEvent<HTMLFormElement>) {
    e.preventDefault()
    const token = new FormData(e.currentTarget).get('token')
    if (typeof token === 'string' && token.trim()) tokenStore.set(token.trim())
  }

  return (
    <Page landmark>
      <PageBar title="RollHook" />
      <form onSubmit={submit} className="flex max-w-xl flex-col gap-4">
        <Field label="Read token" description="Mint one on the server with:">
          <PasswordInput name="token" autoComplete="current-password" required />
        </Field>
        <CodeBlock lang="bash" code={MINT} />
        <Button type="submit" variant="primary">
          Continue
        </Button>
      </form>
    </Page>
  )
}
