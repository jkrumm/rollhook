import { getWhoami } from '../api/generated/auth/auth'

// Asks the server who a token is before it is stored; throws the server's own refusal.
export async function checkToken(token: string): Promise<string> {
  await getWhoami({ headers: { Authorization: `Bearer ${token}` } })
  return token
}
