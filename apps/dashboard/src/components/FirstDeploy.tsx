import { Button } from 'basalt-ui/ui/button'
import { Card, CardBand, Inset } from 'basalt-ui/ui/card'
import type { Service } from '../api/generated/models/service'
import { HOST } from '../lib/host'
import { Command } from './Command'

// The guide of a server that has deployed nothing: the two commands that end in the first live service.
export function FirstDeploy({ service }: { service: Service | undefined }) {
  const image = `${service?.image ?? `${HOST}/my-api`}:v1`
  return (
    <Card flush data-shot="first-deploy">
      <CardBand title="First deploy" />
      <Inset>
        <div className="flex flex-col items-start gap-3">
          <p className="text-sm">
            Push an image, then deploy it. The service comes from its compose file in the apps
            directory of the server.
          </p>
          <Command>{`docker push ${image}`}</Command>
          <Command>{`rollhook deploy ${image} --wait`}</Command>
          <Button
            variant="link"
            size="sm"
            nativeButton={false}
            render={<a href="https://github.com/jkrumm/rollhook#quickstart">Quickstart</a>}
          >
            Quickstart
          </Button>
        </div>
      </Inset>
    </Card>
  )
}
