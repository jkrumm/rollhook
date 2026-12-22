import { useState } from 'react'

type Query = { data?: unknown; error: unknown; isError: boolean; isPending: boolean }

// A refetch turns a query that never loaded back to pending, so a live page would show its skeletons for as long as
// the server is down. The last error stands until data arrives.
export function holdError<Q extends Query>(query: Q, last: unknown): Q {
  if (query.data !== undefined || query.isError || !last) return query
  return { ...query, error: last, isError: true, isPending: false }
}

export function useHeldError<Q extends Query>(query: Q): Q {
  const [last, setLast] = useState<unknown>(null)
  if (query.error && query.error !== last) setLast(query.error)
  return holdError(query, last)
}
