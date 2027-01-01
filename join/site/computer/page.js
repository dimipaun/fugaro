// Signs a computer in for `fugaro login`: Google says who the person is, the
// identity service signs that for one project, and the answer goes to the CLI
// waiting on this computer's loopback address.

const ACCOUNTS = 'https://identitytoolkit.googleapis.com/v1/accounts'
const GOOGLE = 'https://accounts.google.com'
const KEPT = 'fugaro-computer-login'

export const NOTICES = {
  BAD_LINK: 'This sign-in link is incomplete or already used. Run fugaro login again.',
  WORKING: 'Working…',
  DONE: 'Signed in. Go back to your terminal. If it is still waiting, run fugaro login again.',
  // The CLI is told the key, in lower case.
  CANCELLED: 'The Google sign-in was cancelled. Run fugaro login again.',
  REFUSED: 'The sign-in was refused. Run fugaro login again.',
  OTHER_SIGN_IN: 'This address already has another sign-in with Fugaro. Ask your admin to invite another Google address, or delete the old account and its saved project list, with its password, at join.fugaro.dev/delete-account/. To pair a phone again with this address, an admin must then remove you and invite you again.',
  UNAVAILABLE: 'The sign-in service isn’t answering. Run fugaro login again in a few minutes.',
}

/** The audience an assertion for this endpoint carries, as `mobilesession.AudienceOf` spells it. */
function audienceOf(endpoint) {
  const url = new URL(endpoint)
  if (url.protocol !== 'https:' || url.username || url.password || /[?#]/.test(endpoint)) throw new Error('not a service')
  return url.origin + url.pathname.replace(/\/$/, '')
}

/** What the CLI asks for, checked, or null. */
export function readRequest(text) {
  try {
    const { endpoint, challenge, port, state } = JSON.parse(text)
    const name = (value) => typeof value === 'string' && /^[\w-]{1,256}$/.test(value)
    if (typeof endpoint !== 'string' || !name(challenge) || !name(state)) return null
    if (!Number.isInteger(port) || port < 1024 || port > 65535) return null
    return { endpoint: audienceOf(endpoint), challenge, port, state }
  } catch {
    return null
  }
}

function readFragment(hash) {
  try {
    return readRequest(atob(hash.slice(1).replaceAll('-', '+').replaceAll('_', '/')))
  } catch {
    return null
  }
}

export async function start(window, { apiKey, assertionUrl }) {
  const { document, history, location } = window
  const at = (id) => document.getElementById(id)
  const say = (notice) => { at('notice').textContent = notice }

  /** The answer's body. It throws the name of the notice for any other end, or `{ reason }` for a refusal. */
  async function post(url, fields, headers = {}) {
    let response
    try {
      response = await window.fetch(url, {
        method: 'POST',
        headers: { ...headers, 'Content-Type': 'application/json' },
        body: JSON.stringify(fields),
        cache: 'no-store',
        credentials: 'omit',
        redirect: 'error',
        referrerPolicy: 'no-referrer',
        signal: AbortSignal.timeout(15_000),
      })
    } catch {
      throw 'UNAVAILABLE'
    }
    if (response.status === 429 || response.status >= 500) throw 'UNAVAILABLE'
    if (response.status !== 200) {
      const body = await response.json().catch(() => null)
      // Firebase may add a sentence after its code; the identity service sends only a sentence.
      throw { reason: String(body?.error?.message ?? '').split(' : ')[0] }
    }
    try {
      return await response.json()
    } catch {
      throw 'UNAVAILABLE'
    }
  }

  const ask = (method, fields) => post(`${ACCOUNTS}:${method}?key=${encodeURIComponent(apiKey)}`, fields)

  /** Do a step, and tell the waiting CLI if it fails. */
  async function run(request, step) {
    say(NOTICES.WORKING)
    try {
      await step()
    } catch (thrown) {
      const name = thrown in NOTICES ? thrown : 'REFUSED'
      try {
        window.sessionStorage.removeItem(KEPT)
      } catch {
        // A browser that refuses storage kept nothing.
      }
      // An address can carry a reason too, so only a bare code goes on, for a person to read.
      const reason = thrown?.reason
      const told = /^[A-Za-z_]{3,60}$/.test(reason ?? '')
      say(told ? NOTICES[name].replace('.', ` (${reason}).`) : NOTICES[name])
      answer(request, { error: name.toLowerCase(), ...(told && { reason }) })
    }
  }

  /** The address is this computer's own, whatever the link said. `replace` keeps this page out of Back. */
  function answer({ port, state }, result) {
    location.replace(`http://127.0.0.1:${port}/done?${new URLSearchParams({ state, ...result })}`)
  }

  async function goToGoogle(request) {
    const { authUri, sessionId } = await ask('createAuthUri', {
      providerId: 'google.com',
      continueUri: `${location.origin}/computer/`,
      // The answer is then a code in the query, good once and only with this tab's `sessionId`, and never a token.
      authFlowType: 'CODE_FLOW',
      customParameter: { prompt: 'select_account' },
    })
    if (typeof sessionId !== 'string' || !sessionId || !URL.canParse(authUri) || new URL(authUri).origin !== GOOGLE) throw 'REFUSED'
    window.sessionStorage.setItem(KEPT, JSON.stringify({ request, sessionId }))
    location.assign(authUri)
  }

  async function comeBack(request, sessionId, returned) {
    const error = new URL(returned).searchParams.get('error')
    if (error) throw error === 'access_denied' ? 'CANCELLED' : { reason: error }
    const { idToken, needConfirmation } = await ask('signInWithIdp', { requestUri: returned, sessionId, returnSecureToken: true })
    // Google has just proved the address is this person's, so they may hear of its account.
    if (typeof idToken !== 'string' || !idToken) throw needConfirmation === true ? 'OTHER_SIGN_IN' : 'REFUSED'
    const { assertion } = await post(
      assertionUrl,
      { audience: request.endpoint, challenge: request.challenge },
      { Authorization: `Bearer ${idToken}` },
    )
    if (typeof assertion !== 'string' || !assertion) throw 'REFUSED'
    say(NOTICES.DONE)
    answer(request, { assertion })
  }

  // A page the browser kept, or one given another link, starts over.
  window.addEventListener('pageshow', (event) => event.persisted && location.reload())
  window.addEventListener('hashchange', () => location.reload())

  // Every opening ends what an earlier one kept, so a sign-in left at Google does not stay.
  let kept = null
  try {
    kept = JSON.parse(window.sessionStorage.getItem(KEPT))
    window.sessionStorage.removeItem(KEPT)
  } catch {
    // Handled as nothing kept.
  }

  if (location.search) {
    const returned = location.href
    history.replaceState(null, '', '/computer/')
    const request = readRequest(JSON.stringify(kept?.request ?? null))
    if (!request) return say(NOTICES.BAD_LINK)
    return run(request, () => comeBack(request, kept.sessionId, returned))
  }

  const request = readFragment(location.hash)
  if (!request) return say(NOTICES.BAD_LINK)
  at('host').textContent = request.endpoint.slice('https://'.length)
  at('ask').hidden = false
  at('google').addEventListener('click', () => {
    at('ask').hidden = true
    return run(request, () => goToGoogle(request))
  })
}
