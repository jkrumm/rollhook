import { useControl } from 'basalt-ui'
import { Dashboard } from './components/Dashboard'
import { TokenEntry } from './components/TokenEntry'
import { tokenStore } from './lib/token'

export function App() {
  const [token] = useControl(tokenStore)
  return token ? <Dashboard /> : <TokenEntry />
}
