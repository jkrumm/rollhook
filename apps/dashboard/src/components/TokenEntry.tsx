import { useMutation } from '@tanstack/react-query'
import { Page, PageBar } from 'basalt-ui/page'
import { Button } from 'basalt-ui/ui/button'
import { Card, CardBand, Inset } from 'basalt-ui/ui/card'
import { Field } from 'basalt-ui/ui/field'
import { PasswordInput } from 'basalt-ui/ui/password-input'
import { ApiError } from '../api/client'
import { HOST } from '../lib/host'
import { tokenStore } from '../lib/token'
import { checkToken } from '../queries/token'
import { Command } from './Command'

const MINT = 'docker compose exec rollhook rollhook token create --scope read'

function refusal(error: Error | null): string | undefined {
  if (!error) return undefined
  if (!(error instanceof ApiError)) return 'The server does not answer. Try again.'
  if (error.status === 401 || error.status === 403)
    return 'The server refused this token. Mint a new one.'
  return error.message
}

export function TokenEntry() {
  const check = useMutation({ mutationFn: checkToken, onSuccess: (token) => tokenStore.set(token) })

  function submit(e: React.SubmitEvent<HTMLFormElement>) {
    e.preventDefault()
    const token = new FormData(e.currentTarget).get('token')
    if (typeof token === 'string' && token.trim()) check.mutate(token.trim())
  }

  return (
    <Page landmark>
      <PageBar title="RollHook" identity={{ subtitle: HOST }} />
      <div className="flex justify-center">
        <div className="flex w-full max-w-xl min-w-0 flex-col gap-4" data-shot="token">
          <p className="text-lg">
            RollHook rolls new images out to the Docker Compose apps of this server. This page shows
            what runs, what was deployed and why a deploy failed.
          </p>
          <Card flush>
            <CardBand title="Your token" />
            <Inset>
              <form onSubmit={submit} className="flex flex-col gap-4">
                <Field label="Read token" error={refusal(check.error)}>
                  <PasswordInput
                    name="token"
                    autoComplete="current-password"
                    placeholder="rha_"
                    required
                  />
                </Field>
                <Button type="submit" variant="primary" loading={check.isPending}>
                  Open dashboard
                </Button>
              </form>
            </Inset>
          </Card>
          <Card flush>
            <CardBand title="No token yet" />
            <Inset>
              <div className="flex flex-col items-start gap-3">
                <p className="text-sm">
                  Run this on the server, beside the compose.yml of RollHook. It also prints a link
                  that opens this page with the token.
                </p>
                <Command>{MINT}</Command>
              </div>
            </Inset>
          </Card>
        </div>
      </div>
    </Page>
  )
}
