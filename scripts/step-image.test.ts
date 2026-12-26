import { describe, expect, test } from 'bun:test'
import { readFileSync } from 'node:fs'

// The step image pins its tools as literals (its downloads are checked by sha256): they must equal the versions the gate names.
const read = (path: string): string => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8')
const dockerfile = read('tools/step-image/Dockerfile')

describe('tools/step-image/Dockerfile', () => {
  test('Go is the toolchain of go.mod', () => {
    const toolchain = read('go.mod').match(/^toolchain go(\S+)$/m)?.[1]
    expect(toolchain).toBeDefined()
    expect(dockerfile).toContain(`go${toolchain}.linux-`)
  })

  test('golangci-lint is the Makefile LINT_VERSION', () => {
    const version = read('Makefile').match(/^LINT_VERSION := v(\S+)$/m)?.[1]
    expect(version).toBeDefined()
    expect(dockerfile).toContain(
      `golangci-lint/releases/download/v${version}/golangci-lint-${version}-linux-`,
    )
  })

  test('gotestsum is the Makefile GOTESTSUM_VERSION', () => {
    const version = read('Makefile').match(/^GOTESTSUM_VERSION := v(\S+)$/m)?.[1]
    expect(version).toBeDefined()
    expect(dockerfile).toContain(
      `gotestsum/releases/download/v${version}/gotestsum_${version}_linux_`,
    )
  })

  test('every download is checked, and bun comes in as BUN', () => {
    expect(dockerfile).toContain('ARG BUN')
    expect(dockerfile.match(/sha256sum -c/g)?.length).toBeGreaterThanOrEqual(2)
    // a new download fails here until it comes with its check
    expect(dockerfile.match(/curl -/g)).toHaveLength(3)
  })
})
