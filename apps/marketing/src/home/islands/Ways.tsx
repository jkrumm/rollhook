/** The card at the top of the page: one deploy, and every place it can start from. */
import { Button } from 'basalt-ui/ui/button'
import { CopyButton } from 'basalt-ui/ui/copy-button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from 'basalt-ui/ui/tabs'
import { WAYS } from '../ways'
import { STAGE } from '../words'
import s from './ways.module.css'

export function Ways({ onShip }: { onShip: () => void }) {
  return (
    <section className={s.ways} aria-label={STAGE.ways} data-reach="">
      <Tabs defaultValue={WAYS[0]?.id} size="sm">
        <TabsList aria-label={STAGE.ways}>
          {WAYS.map((way) => (
            <TabsTrigger key={way.id} value={way.id}>
              {way.label}
            </TabsTrigger>
          ))}
        </TabsList>
        {WAYS.map((way) => (
          <TabsContent key={way.id} value={way.id}>
            <p className={s.place}>
              <span>{way.place}</span>
              <CopyButton value={way.copy} label={STAGE.copy} />
            </p>
            <pre className={s.rows}>
              {way.rows.map(([text, weight]) => (
                <code key={text} data-weight={weight}>
                  {text}
                </code>
              ))}
            </pre>
            <div className={s.foot} data-density="comfortable">
              <p>
                {way.note} <a href={way.href}>{STAGE.more}</a>
              </p>
              <Button variant="primary" onClick={onShip}>
                {STAGE.ship}
              </Button>
            </div>
          </TabsContent>
        ))}
      </Tabs>
    </section>
  )
}
