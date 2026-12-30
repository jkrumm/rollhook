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

const guides = defineCollection({
  loader: glob({ pattern: '**/*.mdx', base: './src/guides' }),
  schema: z.object({
    title: z.string(),
    description: z.string(),
    /** The day the commands and the sources on the page were last checked. */
    date: z.coerce.date(),
    order: z.number(),
  }),
})

export const collections = { docs, guides }
