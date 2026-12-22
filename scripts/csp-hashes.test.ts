import { expect, test } from 'bun:test'
import { scriptHashes, withHashes } from '../apps/marketing/integrations/csp-hashes.ts'

test('hashes the inline scripts a browser runs, and no other', () => {
  const html =
    '<script>alert(1)</script><script src="/a.js"></script><script type="application/ld+json">{}</script><script type="module">x()</script>'
  expect(scriptHashes(html)).toEqual([
    "'sha256-bhHHL3z2vDgxUt0W3dWQOrprscmda2Y5pLsLg4GF+pI='",
    `'sha256-${new Bun.CryptoHasher('sha256').update('x()').digest('base64')}'`,
  ])
})

test('puts the hashes into the policy, not into a comment that names the placeholder', () => {
  const headers =
    "# 'inline-hashes' is a placeholder\n/*\n  Content-Security-Policy: script-src 'self' 'inline-hashes'; img-src 'self'\n"
  expect(withHashes(headers, ["'sha256-b'", "'sha256-a'", "'sha256-b'"])).toBe(
    "# 'inline-hashes' is a placeholder\n/*\n  Content-Security-Policy: script-src 'self' 'sha256-a' 'sha256-b'; img-src 'self'\n",
  )
})

test('refuses a policy without the placeholder and a line Cloudflare drops', () => {
  expect(() => withHashes('/*\n', [])).toThrow('inline-hashes')
  const headers = "/*\n  Content-Security-Policy: script-src 'inline-hashes'\n"
  expect(() => withHashes(headers, [`'sha256-${'x'.repeat(2_000)}'`])).toThrow('2000')
})
