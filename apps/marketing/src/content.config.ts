import { defineCollection } from 'astro:content'
import { glob } from 'astro/loaders'
import { z } from 'astro/zod'

const docs = defineCollection({
  loader: glob({ pattern: '**/*.mdx', base: './src/docs' }),
  schema: z.object({
    title: z.string(),
    description: z.string(),
    /** The sidebar group; the pages of one group are numbered in one run. */
    group: z.string(),
    order: z.number(),
  }),
})

export const collections = { docs }
