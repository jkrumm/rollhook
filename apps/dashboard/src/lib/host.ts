// The address the page names; the demo is served from anywhere and names the example host.
export const HOST =
  import.meta.env.MODE === 'demo' ? 'rollhook.example.com' : globalThis.location?.host
