// Builds join.fugaro.dev into dist/: the invitation page, the two files that let
// the iPhone and Android apps open its links, and the page that deletes an
// account. The app's identifiers and the identity project's API key are never
// committed, so they come from the environment and a bad one stops the build.
import { cpSync, mkdirSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

import { API_KEY_PATTERN, IDENTITY_API_KEY_VARIABLE, ID_VARIABLES, isIdentifier } from '../mobile/app.config.js'
import { IDENTITY_SERVICE } from '../mobile/src/identity/config.js'

const TEAM_ID = /^[A-Z0-9]{10}$/
const FINGERPRINT = /^[0-9A-F]{2}(:[0-9A-F]{2}){31}$/

// The value is not echoed: a mistyped variable may hold something private.
function read(env, name, valid, shape) {
  if (!env[name]) throw new Error(`${name} is not set: it must be ${shape}`)
  if (!valid(env[name])) throw new Error(`${name} is malformed: it must be ${shape}`)
  return env[name]
}

/** The two association files, by the path each is served at. */
export function associationFiles(env) {
  const team = read(env, 'FUGARO_APPLE_TEAM_ID', (v) => TEAM_ID.test(v), 'the 10-character Apple team id')
  const bundle = read(env, ID_VARIABLES.ios, (v) => isIdentifier(v, 'ios'), 'the iOS bundle identifier')
  const pkg = read(env, ID_VARIABLES.android, (v) => isIdentifier(v, 'android'), 'the Android package name')
  const fingerprints = read(
    env,
    'FUGARO_ANDROID_CERT_SHA256',
    (v) => v.split(',').every((f) => FINGERPRINT.test(f)),
    'SHA-256 signing fingerprints, uppercase and colon-separated, with a comma between two',
  ).split(',')
  return {
    '.well-known/apple-app-site-association': {
      applinks: { details: [{ appIDs: [`${team}.${bundle}`], components: [{ '/': '/' }] }] },
    },
    '.well-known/assetlinks.json': [
      {
        relation: ['delegate_permission/common.handle_all_urls'],
        target: { namespace: 'android_app', package_name: pkg, sha256_cert_fingerprints: fingerprints },
      },
    ],
  }
}

/** Where the account page may send anything. `firebase.json` allows its script no other address. */
export const LIST_URL = `${IDENTITY_SERVICE.url}/paired-list`

/** The account page's entry, which carries the API key. The key is public: the app ships it too. */
export function accountPageEntry(env) {
  const apiKey = read(env, IDENTITY_API_KEY_VARIABLE, (v) => API_KEY_PATTERN.test(v), "the identity project's web API key")
  const options = `{ apiKey: ${JSON.stringify(apiKey)}, listUrl: ${JSON.stringify(LIST_URL)}, fetch: window.fetch.bind(window) }`
  return `import { start } from './page.js'\n\nstart(document, ${options})\n`
}

export function build(env, out) {
  const files = associationFiles(env)
  const entry = accountPageEntry(env)
  const at = (path) => fileURLToPath(new URL(path, import.meta.url))
  rmSync(out, { recursive: true, force: true })
  cpSync(at('site'), out, { recursive: true })
  cpSync(at('../website/public/apple-touch-icon.png'), `${out}/icon.png`)
  writeFileSync(`${out}/delete-account/main.js`, entry)
  mkdirSync(`${out}/.well-known`)
  for (const [path, body] of Object.entries(files)) writeFileSync(`${out}/${path}`, `${JSON.stringify(body, null, 2)}\n`)
}

if (realpathSync(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    build(process.env, fileURLToPath(new URL('dist', import.meta.url)))
  } catch (error) {
    console.error(`join: ${error.message}`)
    process.exit(1)
  }
}
