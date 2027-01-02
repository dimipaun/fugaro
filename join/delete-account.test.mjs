import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import test from 'node:test'

import { DELETE_ACCOUNT_PAGE } from '../mobile/src/pairing/index.js'
import { LIST_URL } from './build.mjs'
import { NOTICES, refusedFor, start } from './site/delete-account/page.js'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')
const HTML = read('site/delete-account/index.html')
const SCRIPT = read('site/delete-account/page.js')

const EMAIL = 'dana@example.test'
const WORD = 'synthetic-word'
const tokenOf = (claims) => `x.${Buffer.from(JSON.stringify(claims)).toString('base64url')}.synthetic`
const TOKEN = tokenOf({ email: EMAIL, email_verified: true })
const PAGE = 'https://join.fugaro.dev/delete-account/'
const AUTH = 'https://accounts.google.com/o/oauth2/auth?client_id=synthetic'
const BACK = `${PAGE}?state=google-state&code=synthetic%2Fcode&scope=email`

/** The page over a fake document. `answers` maps a Firebase method or `list` to `[status, body]`, or to null for no answer. `store` is the tab's storage. */
function open(answers = {}, { address = PAGE, store = new Map() } = {}) {
  const parts = {}
  const at = (id) => {
    assert.ok(HTML.includes(`id="${id}"`), `the page has no #${id}`)
    parts[id] ??= { value: '', textContent: '', hidden: HTML.includes(`id="${id}" method="post" hidden`), focus() { parts.focused = id }, scrollIntoView() { parts.inView = [id, parts[id].textContent] }, addEventListener: (event, act) => { parts[id][event] = act } }
    return parts[id]
  }
  const calls = []
  const reply = {
    createAuthUri: [200, { authUri: AUTH, sessionId: 'synthetic-session' }],
    signInWithIdp: [200, { idToken: TOKEN, email: EMAIL }],
    signInWithPassword: [200, { idToken: TOKEN }], sendOobCode: [200, {}], delete: [200, {}], list: [200, { entries: [] }],
    ...answers,
  }
  const fetch = async (url, init) => {
    const name = url === LIST_URL ? 'list' : /^https:\/\/identitytoolkit\.googleapis\.com\/v1\/accounts:(\w+)\?key=synthetic-key$/.exec(url)?.[1]
    calls.push({ name, url, init })
    if (reply[name] === null) throw new Error('offline')
    const [status, body] = reply[name]
    return { status, json: async () => body }
  }
  const view = {}
  const went = []
  const url = new URL(address)
  const defaultView = {
    addEventListener: (event, act) => { view[event] = act },
    location: { href: url.href, origin: url.origin, assign: (to) => went.push(['assign', to]) },
    history: { replaceState: (_, __, to) => went.push(['strip', to, calls.length]) },
    sessionStorage: { getItem: (key) => store.get(key) ?? null, setItem: (key, value) => store.set(key, value), removeItem: (key) => store.delete(key) },
  }
  const opened = start({ getElementById: at, defaultView }, { apiKey: 'synthetic-key', listUrl: LIST_URL, fetch })
  return {
    at,
    parts,
    opened,
    store,
    went,
    leave: () => view.pagehide(),
    restore: () => view.pageshow({ persisted: true }),
    calls,
    reply,
    names: () => calls.map(({ name }) => name),
    said: () => parts.notice?.textContent ?? '',
    asks: () => parts.question?.hidden === false,
    async signIn() {
      at('email').value = ` ${EMAIL} `
      at('password').value = WORD
      let prevented = false
      await parts['sign-in'].submit({ preventDefault: () => { prevented = true } })
      assert.ok(prevented, 'the browser never submits the form itself')
    },
  }
}
const refused = (message, status = 400) => [status, { error: { message } }]

/** A whole trip: the page, the button, and the page again at the address Google sends back. */
async function throughGoogle(answers = {}, back = BACK, first = open(answers)) {
  await first.parts.google.click()
  assert.deepEqual(first.went.at(-1), ['assign', AUTH])
  const second = open(answers, { address: back, store: first.store })
  await second.opened
  return second
}

test('the page loads only its own files, and its form could put nothing in an address', () => {
  assert.deepEqual([...HTML.matchAll(/\b(?:href|src|action)="([^"]*)"/g)].map((m) => m[1]), ['/icon.png', '/style.css', '/delete-account/main.js', '/icon.png'])
  assert.doesNotMatch(HTML, /https?:|\son\w+\s*=|\bstyle=|\bname="(?!viewport|color-scheme)/i)
  assert.match(HTML, /<form [^>]*method="post"/)
  assert.deepEqual(readdirSync(new URL('site/delete-account', import.meta.url)).sort(), ['index.html', 'page.js'])
  assert.doesNotMatch(SCRIPT, /cookie|localStorage|indexedDB|innerHTML|console\./)
})

test('it is at the address the app names, and says what goes and what stays', () => {
  assert.equal(DELETE_ACCOUNT_PAGE, 'https://join.fugaro.dev/delete-account/')
  for (const words of ['and its saved project list', 'Your projects and everything in them', 'until its admin removes you']) assert.ok(HTML.includes(words), words)
})

test('signing in deletes nothing: the question comes first, and Cancel forgets the session', async () => {
  const page = open()
  await page.signIn()
  assert.deepEqual(page.names(), ['signInWithPassword'])
  assert.deepEqual([page.parts.question.hidden, page.parts['sign-in'].hidden, page.parts.who.textContent], [false, true, EMAIL])
  assert.equal(page.parts.password.value, '')
  await page.parts.cancel.click()
  assert.equal(page.parts['sign-in'].hidden, false)
  await page.parts.delete.click()
  assert.deepEqual(page.names(), ['signInWithPassword'])
})

test('a Google sign-in that ends with a sentence shows only that, and a way back to the form', async () => {
  const page = await throughGoogle({ signInWithIdp: refused('USER_NOT_FOUND') })
  const hidden = () => ['about', 'sign-in', 'question', 'again'].map((id) => page.at(id).hidden)
  assert.deepEqual(hidden(), [true, true, true, false])
  assert.deepEqual(page.parts.inView, ['notice', NOTICES.NO_ACCOUNT])
  await page.parts.again.click()
  assert.deepEqual([hidden(), page.said(), page.parts.focused], [[false, false, true, true], '', 'google'])
  assert.match(read('site/style.css'), /^\[hidden\] \{ display: none !important; \}$/m, 'a hidden button stays hidden')
})

test('leaving the page forgets the session and the form, for whoever presses Back', async () => {
  const page = open()
  await page.signIn()
  page.parts.password.value = WORD
  page.leave()
  assert.deepEqual([page.parts.email.value, page.parts.password.value, page.parts.who.textContent, page.said()], ['', '', '', ''])
  assert.deepEqual([page.parts.question.hidden, page.parts['sign-in'].hidden], [true, false])
  await page.parts.delete.click()
  assert.deepEqual(page.names(), ['signInWithPassword'])

  const signing = page.signIn()
  page.leave()
  await signing
  await page.parts.delete.click()
  assert.deepEqual(page.names(), ['signInWithPassword', 'signInWithPassword'], 'an answer that comes after signs nobody in')
})

test('it deletes the list, then the account, and sends the password once, in a body', async () => {
  const page = open()
  await page.signIn()
  await page.parts.delete.click()
  assert.deepEqual(page.names(), ['signInWithPassword', 'list', 'delete'])
  assert.equal(page.said(), NOTICES.DELETED)
  assert.deepEqual([page.parts.question.hidden, page.parts['sign-in'].hidden], [true, true])
  const [, list, gone] = page.calls
  assert.deepEqual([list.init.method, list.init.body, list.init.headers.Authorization], ['PUT', '{"entries":[]}', `Bearer ${TOKEN}`])
  assert.deepEqual(JSON.parse(gone.init.body), { idToken: TOKEN })
  assert.deepEqual(page.calls.filter(({ url, init }) => `${url}${init.body}`.includes(WORD)).map(({ name, url }) => [name, url.includes(WORD)]), [['signInWithPassword', false]])
  for (const { init } of page.calls) assert.deepEqual([init.credentials, init.redirect, init.cache], ['omit', 'error', 'no-store'])
})

test('no sentence tells whether an address has an account', async () => {
  const told = new Set()
  for (const reason of ['EMAIL_NOT_FOUND', 'INVALID_PASSWORD', 'INVALID_LOGIN_CREDENTIALS', 'USER_DISABLED', 'TOO_MANY_ATTEMPTS_TRY_LATER : Access was disabled.', 'PASSWORD_DOES_NOT_MEET_REQUIREMENTS']) {
    const page = open({ signInWithPassword: refused(reason) })
    await page.signIn()
    told.add(page.said())
  }
  assert.deepEqual([...told], [NOTICES.NOT_SIGNED_IN])

  const down = open({ signInWithPassword: [503, null] })
  await down.signIn()
  assert.equal(down.said(), NOTICES.OFFLINE)

  told.clear()
  for (const answer of [[200, {}], refused('EMAIL_NOT_FOUND'), refused('USER_DISABLED'), refused('RESET_PASSWORD_EXCEED_LIMIT')]) {
    const page = open({ sendOobCode: answer })
    page.at('email').value = EMAIL
    await page.parts.reset.click()
    told.add(page.said())
  }
  assert.deepEqual([...told], [NOTICES.RESET_SENT])
})

test('a list that stays keeps the account', async () => {
  for (const list of [null, [503, null], [401, null]]) {
    const page = open({ list })
    await page.signIn()
    await page.parts.delete.click()
    assert.equal(page.said(), NOTICES.LIST_LEFT)
    assert.equal(page.names().includes('delete'), false)
  }
})

test('“deleted” is said only once it is, and a lost answer can be tried again', async () => {
  const page = open({ delete: null })
  await page.signIn()
  await page.parts.delete.click()
  assert.equal(page.said(), NOTICES.ACCOUNT_LEFT)
  page.reply.delete = refused('USER_NOT_FOUND')
  await page.parts.delete.click()
  assert.equal(page.said(), NOTICES.DELETED)
})

test('a sign-in that got too old is asked for again', async () => {
  const page = open({ delete: refused('CREDENTIAL_TOO_OLD_LOGIN_AGAIN') })
  await page.signIn()
  await page.parts.delete.click()
  assert.equal(page.said(), NOTICES.SIGN_IN_AGAIN)
  assert.equal(page.parts['sign-in'].hidden, false)
})

test('an address that was never confirmed can be deleted, and has no list to delete', async () => {
  const page = open({ signInWithPassword: [200, { idToken: tokenOf({ email_verified: false }) }] })
  await page.signIn()
  await page.parts.delete.click()
  assert.deepEqual(page.names(), ['signInWithPassword', 'delete'])
  assert.equal(page.said(), NOTICES.DELETED)
})

test('Google signs a person in, and still nothing is deleted before they press Delete', async () => {
  const first = open()
  assert.deepEqual([first.calls.length, first.store.size, first.parts['sign-in'].hidden], [0, 0, false], 'nothing happens before the click')
  await first.parts.google.click()
  assert.deepEqual(JSON.parse(first.calls[0].init.body), { providerId: 'google.com', continueUri: PAGE, authFlowType: 'CODE_FLOW', customParameter: { prompt: 'select_account' } })
  assert.deepEqual(first.went, [['assign', AUTH]])
  assert.deepEqual([...first.store.values()], ['synthetic-session'])

  const page = open({}, { address: BACK, store: first.store })
  assert.equal(page.store.size, 0)
  await page.opened
  assert.deepEqual(page.went, [['strip', '/delete-account/', 0]], 'Google’s answer leaves the address before anything is sent')
  assert.deepEqual(page.names(), ['signInWithIdp'])
  assert.deepEqual(JSON.parse(page.calls[0].init.body), { requestUri: BACK, sessionId: 'synthetic-session', returnSecureToken: true, autoCreate: false })
  assert.deepEqual([page.asks(), page.parts['sign-in'].hidden, page.parts.who.textContent, page.said(), page.parts.focused], [true, true, EMAIL, '', 'question'])

  await page.parts.delete.click()
  assert.deepEqual(page.names(), ['signInWithIdp', 'list', 'delete'])
  assert.deepEqual(JSON.parse(page.calls[2].init.body), { idToken: TOKEN })
  assert.equal(page.said(), NOTICES.DELETED)
  for (const { init } of [...first.calls, ...page.calls]) assert.deepEqual([init.credentials, init.redirect, init.cache], ['omit', 'error', 'no-store'])
})

test('the question names the account’s own address when Google’s is another', async () => {
  const page = await throughGoogle({ signInWithIdp: [200, { idToken: TOKEN, email: 'other@example.test', originalEmail: EMAIL }] })
  assert.equal(page.parts.who.textContent, EMAIL)
})

test('a Google sign-in that cannot start stays on the page and keeps nothing', async () => {
  const cases = [
    [null, 'OFFLINE'],
    [[503, null], 'OFFLINE'],
    [[200, null], 'OFFLINE'],
    [refused('OPERATION_NOT_ALLOWED'), 'GOOGLE_REFUSED', 'OPERATION_NOT_ALLOWED'],
    [refused('INVALID_CONTINUE_URI : The domain is elsewhere.'), 'GOOGLE_REFUSED', 'INVALID_CONTINUE_URI'],
    [refused('<b>'), 'GOOGLE_REFUSED'],
    [refused('API key not valid. Please pass a valid API key.'), 'GOOGLE_REFUSED'],
    [[200, { authUri: AUTH }], 'GOOGLE_REFUSED'],
    [[200, { authUri: 'https://accounts.google.com.evil.example/', sessionId: 's' }], 'GOOGLE_REFUSED'],
    [[200, { authUri: 'javascript:alert(1)', sessionId: 's' }], 'GOOGLE_REFUSED'],
  ]
  for (const [createAuthUri, name, reason] of cases) {
    const page = open({ createAuthUri })
    await page.parts.google.click()
    assert.equal(page.said(), reason ? refusedFor(reason) : NOTICES[name], JSON.stringify(createAuthUri))
    assert.deepEqual([page.went.length, page.store.size, page.parts['sign-in'].hidden], [0, 0, false])
  }
  assert.equal(refusedFor('INVALID_CONTINUE_URI'), 'The Google sign-in didn’t work (INVALID_CONTINUE_URI). Try again.')
  const blocked = open({}, { store: { get: () => null, delete() {}, set() { throw new Error('blocked') } } })
  await blocked.parts.google.click()
  assert.deepEqual([blocked.said(), blocked.went.length], [NOTICES.GOOGLE_REFUSED, 0])
})

test('every other end of a Google sign-in says one sentence and leaves no session', async () => {
  const cases = [
    [{}, 'CANCELLED', `${PAGE}?error=access_denied&state=google-state`],
    [{}, 'GOOGLE_REFUSED', `${PAGE}?error=server_error&state=google-state`, 'server_error'],
    [{}, 'GOOGLE_REFUSED', `${PAGE}?error=call+this+number&state=google-state`],
    [{}, 'ENDED', PAGE],
    [{ signInWithIdp: null }, 'OFFLINE'],
    [{ signInWithIdp: [502, null] }, 'OFFLINE'],
    [{ signInWithIdp: [200, null] }, 'OFFLINE'],
    [{ signInWithIdp: refused('TOO_MANY_ATTEMPTS_TRY_LATER', 429) }, 'OFFLINE'],
    [{ signInWithIdp: refused('INVALID_IDP_RESPONSE : synthetic') }, 'GOOGLE_REFUSED', undefined, 'INVALID_IDP_RESPONSE'],
    [{ signInWithIdp: refused('USER_DISABLED') }, 'GOOGLE_REFUSED', undefined, 'USER_DISABLED'],
    [{ signInWithIdp: [200, {}] }, 'GOOGLE_REFUSED'],
    [{ signInWithIdp: [200, { idToken: TOKEN }] }, 'GOOGLE_REFUSED'],
    [{ signInWithIdp: [200, { needConfirmation: true, email: EMAIL }] }, 'OTHER_SIGN_IN'],
    [{ signInWithIdp: refused('USER_NOT_FOUND') }, 'NO_ACCOUNT'],
    [{ signInWithIdp: refused('EMAIL_NOT_FOUND') }, 'NO_ACCOUNT'],
  ]
  for (const [answers, name, back, reason] of cases) {
    const page = await throughGoogle(answers, back)
    assert.equal(page.said(), reason ? refusedFor(reason) : NOTICES[name], JSON.stringify(answers))
    assert.deepEqual([page.asks(), page.parts.again.hidden, page.store.size], [false, false, 0])
    await page.parts.delete.click()
    assert.ok(page.names().every((called) => called === 'signInWithIdp'), 'there is no session to delete with')
  }
})

test('an account the sign-in itself made is deleted at once', async () => {
  const signInWithIdp = [200, { idToken: TOKEN, email: EMAIL, isNewUser: true }]
  for (const [gone, name] of [[[200, {}], 'NO_ACCOUNT'], [refused('USER_NOT_FOUND'), 'NO_ACCOUNT'], [null, 'NEW_ACCOUNT_LEFT'], [[503, null], 'NEW_ACCOUNT_LEFT']]) {
    const page = await throughGoogle({ signInWithIdp, delete: gone })
    assert.deepEqual(page.names(), ['signInWithIdp', 'delete'])
    assert.deepEqual([page.said(), page.asks()], [NOTICES[name], false])
  }
})

test('an answer this tab did not ask for, or one used before, sends nothing', async () => {
  const foreign = open({}, { address: BACK })
  assert.deepEqual([foreign.said(), foreign.calls.length, foreign.went], [NOTICES.ENDED, 0, [['strip', '/delete-account/', 0]]])
  const { store } = await throughGoogle()
  assert.equal(open({}, { address: BACK, store }).said(), NOTICES.ENDED)
  assert.equal(open({}, { address: `${PAGE}?from=store` }).said(), '', 'another query is no answer')
})

test('Back from Google, and a page the browser kept, end the sign-in', async () => {
  const first = open()
  await first.parts.google.click()
  first.leave()
  first.restore()
  assert.deepEqual([first.said(), first.store.size, first.parts.again.hidden], [NOTICES.ENDED, 0, false])

  const page = await throughGoogle()
  page.leave()
  page.restore()
  assert.deepEqual([page.said(), page.asks(), page.parts.who.textContent], [NOTICES.ENDED, false, ''])
  await page.parts.delete.click()
  assert.deepEqual(page.names(), ['signInWithIdp'])

  const idle = open()
  idle.leave()
  idle.restore()
  assert.equal(idle.said(), '')
})

test('a page left while Google is asked goes nowhere and signs nobody in', async () => {
  const going = open()
  const click = going.parts.google.click()
  going.leave()
  going.restore()
  await click
  assert.deepEqual([going.went.length, going.store.size, going.said()], [0, 0, NOTICES.ENDED])

  const back = open({}, { address: BACK, store: new Map([['fugaro-delete-account', 'synthetic-session']]) })
  back.leave()
  await back.opened
  assert.deepEqual([back.asks(), back.parts['sign-in'].hidden], [false, false])
})

test('after “sign in again”, Google works again', async () => {
  const old = await throughGoogle({ delete: refused('CREDENTIAL_TOO_OLD_LOGIN_AGAIN') })
  await old.parts.delete.click()
  assert.deepEqual([old.said(), old.parts['sign-in'].hidden], [NOTICES.SIGN_IN_AGAIN, false])
  const page = await throughGoogle({}, BACK, old)
  await page.parts.delete.click()
  assert.equal(page.said(), NOTICES.DELETED)
})
