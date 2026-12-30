// The app's series colors, authored once. Import-free: `basalt-ui tokens:css --extra` reads this file
// and writes `--basalt-<group>-<key>` for each pair (and the typed keys), so a chart takes the pair and
// an HTML mark takes `groupTokens('<group>', tokens.series.<group>).<key>`. This is the one file that
// writes raw color; a pair is `{ light, dark }` (lighter on dark, deeper on light).
//
//   export default {
//     series: {
//       app: {
//         sessions: { light: '#2871c7', dark: '#5190f7' },
//       },
//     },
//   } as const
//
// `fonts` re-points the three faces (a full font-family stack each; the app declares its own @font-face):
//
//   fonts: { sans: "'Instrument Sans Variable', ui-sans-serif, sans-serif" },
export default {
  series: {
    // The six steps of a deploy in "Where the time goes"; no red or amber, those are status.
    step: {
      queue: { light: '#a1a1aa', dark: '#71717a' },
      check: { light: '#52525b', dark: '#d4d4d8' },
      image: { light: '#50918c', dark: '#76b7b2' },
      start: { light: '#4374a6', dark: '#7ba9de' },
      health: { light: '#6650a8', dark: '#9981de' },
      drain: { light: '#509846', dark: '#6b9c64' },
    },
  },
} as const
