import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import test from 'node:test'

import { ASSERTION_URL } from './build.mjs'
import { NOTICES, readRequest, start } from './site/computer/page.js'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')
const HTML = read('site/computer/index.html')
const SCRIPT = read('site/computer/page.js')

// The contract with `fugaro login`, whose own test reads the same file.
const VECTORS = JSON.parse(read('../internal/computersession/testdata/page.json'))

const PAGE = 'https://join.fugaro.dev/computer/'
const LINK = { endpoint: 'https://fugaro-mobile-synthetic.a.run.app', challenge: 'synthetic-challenge', port: 51234, state: 'synthetic_state' }
const AUTH = 'https://accounts.google.com/o/oauth2/auth?client_id=synthetic'
const BACK = `${PAGE}?state=google-state&code=synthetic%2Fcode&scope=email`
const encode = (value) => `#${Buffer.from(typeof value === 'string' ? value : JSON.stringify(value)).toString('base64url')}`
const NOT_JSON = Symbol('a page, not JSON')
const refused = (status) => [status, { error: { message: 'the sign-in was refused: try again' } }]

/** A browser tab. `answers` maps `createAuthUri`, `signInWithIdp` and `assertion` to `[status, body]`, or to null for no answer. */
function tab(answers = {}) {
  const store = new Map()
  const calls = []
  const reply = {
    createAuthUri: [200, { authUri: AUTH, sessionId: 'synthetic-session' }],
    signInWithIdp: [200, { idToken: 'synthetic-id' }],
    assertion: [200, { assertion: 'a.b.c' }],
    ...answers,
  }
  const self = { store, calls, reply, names: () => calls.map(({ name }) => name) }
  self.open = async (address) => {
    const parts = {}
    const view = {}
    const url = new URL(address)
    const went = []
    const window = {
      document: {
        getElementById(id) {
          assert.ok(HTML.includes(`id="${id}"`), `the page has no #${id}`)
          return (parts[id] ??= { textContent: '', hidden: HTML.includes(`id="${id}" hidden`), addEventListener: (event, act) => { parts[id][event] = act } })
        },
      },
      location: {
        href: url.href, origin: url.origin, search: url.search, hash: url.hash,
        assign: (to) => went.push(['assign', to]),
        replace: (to) => went.push(['replace', to]),
        reload: () => went.push(['reload']),
      },
      history: { replaceState: (_, __, to) => went.push(['strip', to, calls.length]) },
      sessionStorage: { getItem: (key) => store.get(key) ?? null, setItem: (key, value) => store.set(key, value), removeItem: (key) => store.delete(key) },
      addEventListener: (event, act) => { view[event] = act },
      async fetch(to, init) {
        const name = to === ASSERTION_URL ? 'assertion' : /^https:\/\/identitytoolkit\.googleapis\.com\/v1\/accounts:(\w+)\?key=synthetic-key$/.exec(to)?.[1]
        calls.push({ name, init, body: JSON.parse(init.body) })
        if (reply[name] === null) throw new Error('offline')
        const [status, body] = reply[name]
        return { status, json: async () => (body === NOT_JSON ? JSON.parse('<html>') : body) }
      },
    }
    await start(window, { apiKey: 'synthetic-key', assertionUrl: ASSERTION_URL })
    return { parts, view, went, said: () => parts.notice?.textContent ?? '', asks: () => parts.ask?.hidden === false }
  }
  return self
}

/** The query the CLI's listener gets, and nothing else about the address may vary. */
function told(page) {
  const [how, to] = page.went.at(-1)
  assert.equal(how, 'replace')
  const url = new URL(to)
  assert.equal(`${url.origin}${url.pathname}`, 'http://127.0.0.1:51234/done')
  return Object.fromEntries(url.searchParams)
}

test('the page loads only its own files, and never writes markup or a log', () => {
  assert.deepEqual([...HTML.matchAll(/\b(?:href|src|action)="([^"]*)"/g)].map((m) => m[1]), ['/icon.png', '/style.css', '/computer/main.js', '/icon.png'])
  assert.doesNotMatch(HTML, /https?:|\son\w+\s*=|\bstyle=|<form/i)
  assert.deepEqual(readdirSync(new URL('site/computer', import.meta.url)).sort(), ['index.html', 'page.js'])
  assert.doesNotMatch(SCRIPT, /cookie|localStorage|indexedDB|innerHTML|console\./)
})

test('a sign-in goes to Google and comes back to the CLI with the assertion', async () => {
  const browser = tab()
  const first = await browser.open(PAGE + encode(LINK))
  assert.equal(first.parts.host.textContent, 'fugaro-mobile-synthetic.a.run.app')
  assert.ok(first.asks())
  assert.deepEqual([browser.calls.length, browser.store.size, first.went.length], [0, 0, 0], 'nothing happens before the click')

  await first.parts.google.click()
  assert.deepEqual(browser.calls[0].body, { providerId: 'google.com', continueUri: PAGE, authFlowType: 'CODE_FLOW', customParameter: { prompt: 'select_account' } })
  assert.deepEqual(first.went, [['assign', AUTH]])
  assert.equal(first.asks(), false, 'a second click starts nothing')

  const second = await browser.open(BACK)
  assert.deepEqual(second.went[0], ['strip', '/computer/', 1], 'Google’s answer leaves the address before anything is sent')
  assert.deepEqual(browser.names(), ['createAuthUri', 'signInWithIdp', 'assertion'])
  assert.deepEqual(browser.calls[1].body, { requestUri: BACK, sessionId: 'synthetic-session', returnSecureToken: true })
  assert.deepEqual(browser.calls[2].body, { audience: LINK.endpoint, challenge: LINK.challenge })
  assert.equal(browser.calls[2].init.headers.Authorization, 'Bearer synthetic-id')
  for (const { init } of browser.calls) assert.deepEqual([init.method, init.credentials, init.redirect, init.cache], ['POST', 'omit', 'error', 'no-store'])
  assert.deepEqual(told(second), { state: LINK.state, assertion: 'a.b.c' })
  assert.equal(second.said(), NOTICES.DONE)
  assert.equal(browser.store.size, 0)
})

test('a missing or malformed link shows one sentence and no button', async () => {
  const bad = [
    '', '#', '#%%%', encode('not json'), encode('null'), encode('[]'),
    ...Object.keys(LINK).map((key) => encode({ ...LINK, [key]: undefined })),
    ...[80, 1023, 65536, 51234.5, '51234', '51234@evil.example', -1, null].map((port) => encode({ ...LINK, port })),
    ...['', 'a b', 'x&assertion=y', 'x'.repeat(257), 7].flatMap((value) => [encode({ ...LINK, state: value }), encode({ ...LINK, challenge: value })]),
    ...['', 'x', 'http://service.example', 'javascript:alert(1)', 'https://user@service.example', 'https://service.example/?a', 'https://service.example/#', 7]
      .map((endpoint) => encode({ ...LINK, endpoint })),
  ]
  for (const fragment of bad) {
    const browser = tab()
    const page = await browser.open(PAGE + fragment)
    assert.equal(page.said(), NOTICES.BAD_LINK, fragment)
    assert.deepEqual([page.asks(), browser.calls.length, page.went.length], [false, 0, 0], fragment)
  }
  assert.match(NOTICES.BAD_LINK, /Run fugaro login again\.$/)
})

test('the audience is spelled as the service spells its own, and an unknown key is ignored', () => {
  const audience = (endpoint) => readRequest(JSON.stringify({ ...LINK, endpoint, later: true }))?.endpoint
  assert.equal(audience('https://Service.Example/'), 'https://service.example')
  assert.equal(audience('https://service.example/Path/'), 'https://service.example/Path')
  assert.equal(audience('https://service.example:443/'), 'https://service.example')
})

test('an answer this tab did not ask for signs nobody in', async () => {
  const browser = tab()
  const page = await browser.open(BACK)
  assert.equal(page.said(), NOTICES.BAD_LINK)
  assert.deepEqual([browser.calls.length, page.went.map(([how]) => how)], [0, ['strip']])

  browser.store.set('fugaro-computer-login', JSON.stringify({ request: { ...LINK, port: '1@evil.example' }, sessionId: 's' }))
  assert.equal((await browser.open(BACK)).said(), NOTICES.BAD_LINK, 'what was kept is checked again')
  assert.deepEqual([browser.calls.length, browser.store.size], [0, 0])
})

test('every failure clears the tab, says one sentence and tells the CLI', async () => {
  const cases = [
    [{ createAuthUri: null }, 'UNAVAILABLE'],
    [{ createAuthUri: refused(400) }, 'REFUSED'],
    [{ createAuthUri: [200, { authUri: 'https://accounts.google.com.evil.example/', sessionId: 's' }] }, 'REFUSED'],
    [{ createAuthUri: [200, { authUri: AUTH }] }, 'REFUSED'],
    [{ createAuthUri: [400, { error: { message: 'INVALID_CONTINUE_URI : The domain is elsewhere.' } }] }, 'REFUSED', undefined, 'INVALID_CONTINUE_URI'],
    [{ signInWithIdp: refused(400) }, 'REFUSED'],
    [{ signInWithIdp: refused(429) }, 'UNAVAILABLE'],
    [{ signInWithIdp: [200, { needConfirmation: true }] }, 'OTHER_SIGN_IN'],
    [{ signInWithIdp: [200, {}] }, 'REFUSED'],
    [{ signInWithIdp: [403, NOT_JSON] }, 'REFUSED'],
    [{ signInWithIdp: [502, NOT_JSON] }, 'UNAVAILABLE'],
    [{ signInWithIdp: [200, NOT_JSON] }, 'UNAVAILABLE'],
    [{ assertion: refused(401) }, 'REFUSED'],
    [{ assertion: refused(503) }, 'UNAVAILABLE'],
    [{ assertion: [200, null] }, 'REFUSED'],
    [{}, 'CANCELLED', `${PAGE}?error=access_denied&state=google-state`],
    [{}, 'REFUSED', `${PAGE}?error=server_error&state=google-state`, 'server_error'],
    [{}, 'REFUSED', `${PAGE}?error=call+this+number&state=google-state`],
    [{}, 'REFUSED', `${PAGE}?error=OTHER_SIGN_IN&state=google-state`, 'OTHER_SIGN_IN'],
  ]
  for (const [answers, name, back = BACK, reason] of cases) {
    const browser = tab(answers)
    let page = await browser.open(PAGE + encode(LINK))
    await page.parts.google.click()
    if (page.went.at(-1)[0] === 'assign') page = await browser.open(back)
    assert.equal(page.said(), reason ? `The sign-in was refused (${reason}). Run fugaro login again.` : NOTICES[name], JSON.stringify(answers))
    assert.deepEqual(told(page), { state: LINK.state, error: name.toLowerCase(), ...(reason && { reason }) })
    assert.equal(browser.store.size, 0)
  }
})

test('a sign-in left at Google is forgotten when the page opens again', async () => {
  const browser = tab()
  const first = await browser.open(PAGE + encode(LINK))
  await first.parts.google.click()
  assert.equal(browser.store.size, 1)
  assert.ok((await browser.open(PAGE + encode(LINK))).asks())
  assert.equal(browser.store.size, 0)
})

test('a page kept for Back, or given another link, starts over', async () => {
  const page = await tab().open(PAGE + encode(LINK))
  page.view.pageshow({ persisted: false })
  assert.deepEqual(page.went, [])
  page.view.pageshow({ persisted: true })
  page.view.hashchange()
  assert.deepEqual(page.went, [['reload'], ['reload']])
})

test('the page and fugaro login agree on the request, the endpoint and the answers', async () => {
  const failures = []
  for (const answer of VECTORS.answers) {
    const browser = tab({
      ...(answer.error === 'other_sign_in' && { signInWithIdp: [200, { needConfirmation: true }] }),
      ...(answer.error === 'refused' && { assertion: refused(403) }),
      ...(answer.error === 'unavailable' && { assertion: null }),
    })
    const first = await browser.open(VECTORS.url)
    await first.parts.google.click()
    assert.deepEqual(JSON.parse(browser.store.get('fugaro-computer-login')).request, VECTORS.request)
    const second = await browser.open(answer.error === 'cancelled' ? `${PAGE}?error=access_denied` : BACK)
    const url = new URL(second.went.at(-1)[1])
    assert.equal(`${url.origin}${url.pathname}`, VECTORS.callback)
    assert.deepEqual(Object.fromEntries(url.searchParams), answer)
    if (answer.error) failures.push(answer.error.toUpperCase())
  }
  assert.deepEqual(failures.concat('BAD_LINK', 'DONE', 'WORKING').sort(), Object.keys(NOTICES).sort(), 'a new failure needs a vector')
  for (const endpoint of VECTORS.endpoints) assert.equal(readRequest(JSON.stringify({ ...LINK, endpoint }))?.endpoint, endpoint)
})
