import { createChannel } from 'basalt-ui/data'
import { useEffect, useState } from 'react'
import { tokenStore } from './token'

const DONE = '[DONE]'

// The log of one job as it arrives: the server replays the file, then follows it until the job ends.
// A caller shows another job under a new key, so the state starts empty.
export function useJobLog(id: string): { lines: string[] } {
  const [state, setState] = useState<{ lines: string[] }>({ lines: [] })

  useEffect(() => {
    const channel = createChannel({
      url: `/jobs/${id}/logs`,
      headers: () => ({ Authorization: `Bearer ${tokenStore.get()}` }),
      end: ({ data }) => data === DONE,
    })
    const stop = channel.subscribe((d) => {
      if (d.kind === 'reset') return setState({ lines: [] })
      if (!d.ok) return
      const line = typeof d.value.data === 'string' ? d.value.data : JSON.stringify(d.value.data)
      setState((s) => ({ lines: [...s.lines, line] }))
    })
    return stop
  }, [id])

  return state
}
