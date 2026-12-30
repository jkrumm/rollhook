/**
 * How the line is lit, once for the hero and for every stretch below it: widths in px, and how much of its light a stroke
 * gives. Many faint strokes on top of each other make each falloff, so no blur has to be drawn again on each frame.
 */
type Stroke = { readonly width: number; readonly opacity: number }

const round = (value: number) => Math.round(value * 1000) / 1000
const strokes = (count: number, of: (at: number) => Stroke): readonly Stroke[] =>
  Array.from({ length: count }, (_, i) => {
    const { width, opacity } = of(i)
    return { width: round(width), opacity: round(opacity) }
  })

/**
 * A light that falls off from its middle to `rim`, as rings from the outside in: each covers what the falloff gains there. The
 * rings are strong and their group is faint (line.module.css): faint rings of their own would lose the hue to rounding.
 */
function falloff({ rim, step, spread }: { rim: number; step: number; spread: number }) {
  const light = (distance: number) => Math.exp(-((distance / spread) ** 2))
  return strokes(Math.floor(rim / step), (ring) => {
    const distance = rim - ring * step
    const before = ring === 0 ? 0 : light(distance + step)
    return { width: distance * 2, opacity: 1 - (1 - light(distance)) / (1 - before) }
  })
}

/** The halo along the line. */
export const HALO = falloff({ rim: 39, step: 1.5, spread: 19 })
/** The halo where the line is a mark in a chart and must not cover it. */
export const FINE_HALO = falloff({ rim: 12, step: 1.5, spread: 6 })
/** A request's head, and the light around it. */
export const HEAD = 5.5
export const GLOW = falloff({ rim: 15, step: 1.5, spread: 8 })

/** A request's tail: every stroke starts at the head, the first runs the whole length and the last a twelfth of it. */
export const TAIL = strokes(12, (part) => ({
  width: 1 + part * 0.36,
  opacity: 0.08 + part * 0.025,
}))

/** How much of the tail's length a part of it covers. */
export const shareOf = (part: number) => round(1 - part / TAIL.length)
