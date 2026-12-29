import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import test from 'node:test'

import { DELETE_ACCOUNT_PAGE } from '../mobile/src/pairing/index.js'
import { LIST_URL } from './build.mjs'
import { NOTICES, start } from './site/delete-account/page.js'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')
const HTML = read('site/delete-account/index.html')
const SCRIPT = read('site/delete-account/page.js')

const EMAIL = 'dana@example.test'
const WORD = 'synthetic-word'
const tokenOf = (claims) => `x.${Buffer.from(JSON.stringify(claims)).toString('base64url')}.synthetic`
const TOKEN = tokenOf({ email: EMAIL, email_verified: true })

/** The page over a fake document. `answers` maps `signInWithPassword`, `sendOobCode`, `delete` and `list` to `[status, body]`, or to null for no answer. */
function open(answers = {}) {
  const parts = {}
  const at = (id) => {
    assert.ok(HTML.includes(`id="${id}"`), `the page has no #${id}`)
    parts[id] ??= { value: '', textContent: '', hidden: false, focus() {}, addEventListener: (event, act) => { parts[id][event] = act } }
    return parts[id]
  }
  const calls = []
  const reply = { signInWithPassword: [200, { idToken: TOKEN }], sendOobCode: [200, {}], delete: [200, {}], list: [200, { entries: [] }], ...answers }
  const fetch = async (url, init) => {
    const name = url === LIST_URL ? 'list' : /^https:\/\/identitytoolkit\.googleapis\.com\/v1\/accounts:(\w+)\?key=synthetic-key$/.exec(url)?.[1]
    calls.push({ name, url, init })
    if (reply[name] === null) throw new Error('offline')
    const [status, body] = reply[name]
    return { status, json: async () => body }
  }
  const view = {}
  start({ getElementById: at, defaultView: { addEventListener: (event, act) => { view[event] = act } } }, { apiKey: 'synthetic-key', listUrl: LIST_URL, fetch })
  return {
    at,
    parts,
    leave: () => view.pagehide(),
    calls,
    reply,
    names: () => calls.map(({ name }) => name),
    said: () => parts.notice.textContent,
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

test('the page loads only its own files, and its form could put nothing in an address', () => {
  assert.deepEqual([...HTML.matchAll(/\b(?:href|src|action)="([^"]*)"/g)].map((m) => m[1]), ['/icon.png', '/style.css', '/delete-account/main.js', '/icon.png'])
  assert.doesNotMatch(HTML, /https?:|\son\w+\s*=|\bstyle=|\bname="(?!viewport|color-scheme)/i)
  assert.match(HTML, /<form [^>]*method="post"/)
  assert.deepEqual(readdirSync(new URL('site/delete-account', import.meta.url)).sort(), ['index.html', 'page.js'])
  assert.doesNotMatch(SCRIPT, /cookie|localStorage|sessionStorage|indexedDB|innerHTML|console\.|location|history/)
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
