import { defineConfig } from 'orval'

export default defineConfig({
  rollhook: {
    input: {
      // Static spec committed alongside generated output.
      // Regenerate with: go run ./cmd/gendocs > apps/dashboard/openapi.json
      target: './openapi.json',
    },
    output: {
      mode: 'tags-split',
      target: 'src/api/generated',
      schemas: 'src/api/generated/models',
      client: 'fetch',
      override: {
        // The job logs are an SSE stream the dashboard reads through createChannel (src/lib/job-log.ts);
        // orval's own SSE client reads the body by hand, which the basalt data rules refuse.
        contentType: { exclude: ['text/event-stream'] },
        mutator: {
          path: 'src/api/client.ts',
          name: 'customInstance',
        },
      },
    },
  },
})
