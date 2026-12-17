import { persisted } from 'basalt-ui'

export const tokenStore = persisted('token', { version: 1, initial: '' })

// The server prints the dashboard link as <url>/#token=<token>. Taking the token also removes
// the fragment from the address bar, so it never stays in the history or a copied link.
export function takeFragmentToken(
  loc: Pick<Location, 'hash' | 'pathname' | 'search'>,
  history: Pick<History, 'replaceState'>,
): string {
  const token = new URLSearchParams(loc.hash.slice(1)).get('token')?.trim() ?? ''
  if (token) history.replaceState(null, '', loc.pathname + loc.search)
  return token
}
