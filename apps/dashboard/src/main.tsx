import { QueryClientProvider } from '@tanstack/react-query'
import { createQueryClient } from 'basalt-ui/data'
import { ToastHost } from 'basalt-ui/page'
import { createRoot } from 'react-dom/client'
import { App } from './App'
import { takeFragmentToken, tokenStore } from './lib/token'
import './index.css'

const fragmentToken = takeFragmentToken(window.location, window.history)
if (fragmentToken) tokenStore.set(fragmentToken)

createRoot(document.getElementById('root')!).render(
  <QueryClientProvider client={createQueryClient()}>
    <App />
    <ToastHost />
  </QueryClientProvider>,
)
