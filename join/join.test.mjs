import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'

import { ASSERTION_URL, LIST_URL, accountPageEntry, associationFiles, build, computerPageEntry } from './build.mjs'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')
const HTML = read('site/index.html')
const CSS = read('site/style.css')
const { hosting } = JSON.parse(read('firebase.json'))

const PRINT = Array(32).fill('AB').join(':')
const ENV = {
  FUGARO_APPLE_TEAM_ID: 'EXAMPLE123',
  FUGARO_ANDROID_CERT_SHA256: PRINT,
  // Built, so that no key-shaped text is committed.
  EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY: `AI${'za'}${'x'.repeat(35)}`,
}

test('the page has no script, so nothing can read the invitation', () => {
  assert.doesNotMatch(HTML, /<script|\son\w+\s*=|javascript:|http-equiv/i)
  assert.doesNotMatch(HTML, /<(form|iframe|object|embed|base|meta[^>]+refresh)\b/i)
  assert.deepEqual(readdirSync(new URL('site', import.meta.url)).sort(), ['computer', 'delete-account', 'index.html', 'style.css'])
})

test('the page loads only its own files, and its one link carries nothing', () => {
  const urls = [...HTML.matchAll(/\b(?:href|src|srcset|action|ping|poster|data)\s*=\s*"([^"]*)"/gi)].map((m) => m[1])
  // An in-page "#" link would replace the invitation in the address bar.
  assert.deepEqual(urls, ['/icon.png', '/style.css', '/icon.png', 'fugaro://'])
  assert.doesNotMatch(HTML, /https?:|=\s*"\/\//i)
  assert.doesNotMatch(CSS, /url\(|@import|image-set/i)
})

test('the page says what it is and what to do', () => {
  for (const words of [
    'This is a Fugaro invitation',
    'Open the Fugaro app',
    'Install the Fugaro app',
    'open the same link again',
    'Open this link on your phone instead',
  ]) {
    assert.ok(HTML.includes(words), words)
  }
  assert.match(HTML, /<html lang="en">/)
  assert.match(CSS, /prefers-color-scheme: dark/)
})

test('every response carries the strict headers', () => {
  const [all, account, computer, wellKnown, ...rest] = hosting.headers
  assert.deepEqual(rest, [])
  // The glob "**" skips dot directories, so the link files would go out without them.
  assert.equal(all.regex, '.*')
  const headers = Object.fromEntries(all.headers.map(({ key, value }) => [key, value]))
  assert.deepEqual(headers['Content-Security-Policy'].split('; '), [
    "default-src 'none'",
    "style-src 'self'",
    "img-src 'self'",
    "base-uri 'none'",
    "form-action 'none'",
    "frame-ancestors 'none'",
    'upgrade-insecure-requests',
  ])
  assert.equal(headers['Referrer-Policy'], 'no-referrer')
  assert.equal(headers['X-Content-Type-Options'], 'nosniff')
  assert.equal(headers['X-Frame-Options'], 'DENY')
  assert.equal(headers['Strict-Transport-Security'], 'max-age=31536000')
  // A page's own policy reaches its own paths alone, so the invitation page keeps the one above.
  for (const [rule, name, service] of [[account, 'delete-account', LIST_URL], [computer, 'computer', ASSERTION_URL]]) {
    const own = new RegExp(rule.regex)
    for (const path of [`/${name}`, `/${name}/`, `/${name}/main.js`]) assert.match(path, own)
    for (const path of ['/', '/index.html', '/style.css', '/delete', `/${name}s/`, `/x/${name}/`, '/.well-known/assetlinks.json']) assert.doesNotMatch(path, own)
    assert.deepEqual(rule.headers.map(({ key }) => key), ['Content-Security-Policy'], 'every other header stays the shared one')
    assert.deepEqual(rule.headers[0].value.split('; '), [
      "default-src 'none'",
      "script-src 'self'",
      "style-src 'self'",
      "img-src 'self'",
      `connect-src https://identitytoolkit.googleapis.com/v1/ ${service}`,
      "base-uri 'none'",
      "form-action 'none'",
      "frame-ancestors 'none'",
      // It upgrades no navigation to another host, so the computer page still reaches http://127.0.0.1.
      'upgrade-insecure-requests',
    ])
  }
  assert.deepEqual(wellKnown, {
    source: '/.well-known/*',
    headers: [{ key: 'Content-Type', value: 'application/json' }],
  })
})

// Google signs nobody in on a site that another project than the accounts' hosts.
test('a deploy goes to this page’s own site, in the identity project', () => {
  assert.equal(hosting.site, 'fugaro-identity-join')
})

test('hosting serves the link files as built, with no redirect', () => {
  assert.deepEqual(hosting.ignore, [], 'the usual "**/.*" would drop .well-known from the deploy')
  assert.equal(hosting.appAssociation, 'NONE', 'Firebase must not generate its own link files')
  for (const key of ['redirects', 'rewrites', 'cleanUrls', 'trailingSlash']) assert.equal(key in hosting, false, key)
  assert.equal(hosting.predeploy, 'node --test && node build.mjs', 'a deploy always builds, so a bad value stops it')
})

test('a build writes the page and both link files', () => {
  const out = mkdtempSync(join(tmpdir(), 'fugaro-join-'))
  try {
    build({ ...ENV, FUGARO_ANDROID_CERT_SHA256: `${PRINT},${PRINT}` }, out)
    const json = (path) => JSON.parse(readFileSync(join(out, path), 'utf8'))
    assert.deepEqual(json('.well-known/apple-app-site-association'), {
      applinks: { details: [{ appIDs: ['EXAMPLE123.dev.fugaro.app'], components: [{ '/': '/' }] }] },
    })
    assert.deepEqual(json('.well-known/assetlinks.json'), [
      {
        relation: ['delegate_permission/common.handle_all_urls'],
        target: {
          namespace: 'android_app',
          package_name: 'dev.fugaro.app',
          sha256_cert_fingerprints: [PRINT, PRINT],
        },
      },
    ])
    assert.equal(readFileSync(join(out, 'index.html'), 'utf8'), HTML)
    assert.ok(existsSync(join(out, 'icon.png')))
    assert.equal(readFileSync(join(out, 'delete-account/main.js'), 'utf8'), accountPageEntry(ENV))
    assert.equal(readFileSync(join(out, 'computer/main.js'), 'utf8'), computerPageEntry(ENV))
  } finally {
    rmSync(out, { recursive: true, force: true })
  }
})

test('a missing or malformed value is refused by name and never echoed', () => {
  const bad = {
    FUGARO_APPLE_TEAM_ID: ['short', 'example123', 'EXAMPLE1234', 'EXAMPLE123\n'],
    FUGARO_IOS_BUNDLE_ID: ['sample', 'com.example.*', 'com.example_sample'],
    FUGARO_ANDROID_PACKAGE: ['sample', 'com.example-sample', 'com.1example'],
    FUGARO_ANDROID_CERT_SHA256: [PRINT.toLowerCase(), PRINT.slice(3), `${PRINT},`, `${PRINT}, ${PRINT}`, PRINT.replaceAll(':', '')],
    EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY: ['short', `${ENV.EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY}x`, `${ENV.EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY}"`],
  }
  for (const [name, values] of Object.entries(bad)) {
    // The store names and the API key have a committed default.
    const unset = name in ENV && name !== 'EXPO_PUBLIC_FUGARO_IDENTITY_API_KEY' ? [undefined, ''] : []
    for (const value of [...unset, ...values]) {
      assert.throws(
        () => [associationFiles, accountPageEntry, computerPageEntry].map((make) => make({ ...ENV, [name]: value })),
        (error) => error.message.startsWith(`${name} is `) && (!value || !error.message.includes(value)),
        `${name}=${JSON.stringify(value)}`,
      )
    }
  }
})

test('the build command fails when a value is missing, so the deploy stops', () => {
  const script = fileURLToPath(new URL('build.mjs', import.meta.url))
  const run = spawnSync(process.execPath, [script], { env: {}, encoding: 'utf8' })
  assert.equal(run.status, 1)
  assert.match(run.stderr, /^join: FUGARO_APPLE_TEAM_ID is not set/)
})
