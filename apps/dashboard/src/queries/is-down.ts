import { type QueryStateLike, phaseTag } from 'basalt-ui/cards'

// The server could not be read and nothing loaded yet. basalt-ui keeps the error of a query that never loaded while
// it refetches (phaseTag reads 'error', not 'loading'), so the page stays down until data arrives.
export const isDown = (query: QueryStateLike): boolean => phaseTag(query) === 'error'
