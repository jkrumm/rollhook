import { QueryClientProvider } from '@tanstack/react-query'
import { IntlScope } from 'basalt-ui'
import { createQueryClient } from 'basalt-ui/data'
import { ToastHost } from 'basalt-ui/page'
import { createRoot } from 'react-dom/client'
import { App } from './App'
import { takeFragmentToken, tokenStore } from './lib/token'
import './index.css'

// `vite build --mode demo` answers the page from src/demo/data.json. Any other mode drops this branch and the data.
if (import.meta.env.MODE === 'demo') {
  const { startDemo } = await import('./demo/server')
  startDemo()
} else {
  const fragmentToken = takeFragmentToken(window.location, window.history)
  if (fragmentToken) tokenStore.set(fragmentToken)
}

// Times read on the visitor's clock (without a zone the formatter prints UTC), in the 24 hours of the log.
const { timeZone } = new Intl.DateTimeFormat().resolvedOptions()

createRoot(document.getElementById('root')!).render(
  <QueryClientProvider client={createQueryClient()}>
    <IntlScope locale="en-GB" timeZone={timeZone}>
      <App />
      <ToastHost />
    </IntlScope>
  </QueryClientProvider>,
)
