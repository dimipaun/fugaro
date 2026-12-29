// Deletes a person's sign-in account and its saved project list, with their own
// password. The session lives in one variable and is gone with the page.

const ACCOUNTS = 'https://identitytoolkit.googleapis.com/v1/accounts'

export const NOTICES = {
  // One sentence for every refusal: which one it was would say whether the address has an account.
  NOT_SIGNED_IN: 'That didn’t work. Check the email address and password, or reset the password. After several tries, wait a few minutes.',
  RESET_SENT: 'If that address has an account, a reset mail is on its way. Choose a new password, then sign in here.',
  NO_EMAIL: 'Enter your full email address first.',
  OFFLINE: 'The sign-in service isn’t answering. Try again in a few minutes.',
  WORKING: 'Working…',
  DELETED: 'Your account and its saved project list are deleted.',
  LIST_LEFT: 'Your account and its saved project list may not be deleted yet. Try again.',
  ACCOUNT_LEFT: 'Your saved project list is deleted, but your account may not be. Try again.',
  SIGN_IN_AGAIN: 'Your saved project list is deleted, but your account isn’t yet. Sign in again to finish.',
}

/** What Firebase answers a reset with when only the address is why. None of them is told apart. */
const ABOUT_THE_ADDRESS = ['EMAIL_NOT_FOUND', 'USER_DISABLED', 'RESET_PASSWORD_EXCEED_LIMIT', 'TOO_MANY_ATTEMPTS_TRY_LATER']

const OVER = ['INVALID_ID_TOKEN', 'TOKEN_EXPIRED', 'CREDENTIAL_TOO_OLD_LOGIN_AGAIN', 'USER_DISABLED']

/** Whether the address is confirmed. The list is kept for no other account, and its service refuses one. */
function isConfirmed(idToken) {
  try {
    return JSON.parse(atob(idToken.split('.')[1].replaceAll('-', '+').replaceAll('_', '/'))).email_verified !== false
  } catch {
    return true
  }
}

export function start(document, { apiKey, listUrl, fetch }) {
  const at = (id) => document.getElementById(id)
  let idToken = null
  let busy = false
  /** Moves on when the page is left, so that an answer that comes later signs nobody in. */
  let visit = 0

  /** `{ status, body, reason }`, or null when no answer came. */
  async function send(url, init) {
    try {
      const response = await fetch(url, {
        ...init,
        headers: { ...init.headers, 'Content-Type': 'application/json' },
        cache: 'no-store',
        credentials: 'omit',
        redirect: 'error',
        referrerPolicy: 'no-referrer',
        signal: AbortSignal.timeout(15_000),
      })
      const body = await response.json().catch(() => null)
      // Firebase may add a sentence after its reason: "TOO_MANY_ATTEMPTS_TRY_LATER : ...".
      return { status: response.status, body, reason: String(body?.error?.message ?? '').split(' ')[0] }
    } catch {
      return null
    }
  }

  const ask = (method, fields) => send(`${ACCOUNTS}:${method}?key=${encodeURIComponent(apiKey)}`, { method: 'POST', body: JSON.stringify(fields) })

  function show(id) {
    at('sign-in').hidden = id !== 'sign-in'
    at('question').hidden = id !== 'question'
  }

  function forget() {
    idToken = null
    at('who').textContent = ''
    show('sign-in')
  }

  /** Do one thing at a time, and say how it ended. */
  async function run(step) {
    if (busy) return
    busy = true
    at('notice').textContent = NOTICES.WORKING
    try {
      at('notice').textContent = (await step()) ?? ''
    } finally {
      busy = false
    }
  }

  // Accounts from Google, Microsoft or Apple are to get their own way to an
  // `idToken` here, once the app has them; what follows is the same for all.
  async function signIn() {
    const mine = visit
    const email = at('email').value.trim()
    const password = at('password').value
    at('password').value = ''
    const answer = await ask('signInWithPassword', { email, password, returnSecureToken: true })
    if (mine !== visit) return null
    if (answer?.status !== 200 && answer?.status !== 400) return NOTICES.OFFLINE
    if (typeof answer.body?.idToken !== 'string') return NOTICES.NOT_SIGNED_IN
    idToken = answer.body.idToken
    at('who').textContent = email
    show('question')
    at('question').focus()
    return null
  }

  async function reset() {
    const email = at('email').value.trim()
    if (!/^[^\s@]+@[^\s@]+$/.test(email)) return NOTICES.NO_EMAIL
    const answer = await ask('sendOobCode', { requestType: 'PASSWORD_RESET', email })
    return answer?.status === 200 || ABOUT_THE_ADDRESS.includes(answer?.reason) ? NOTICES.RESET_SENT : NOTICES.OFFLINE
  }

  async function erase() {
    if (idToken === null) return null
    const token = idToken
    // First: only the account can have its list deleted.
    if (isConfirmed(token)) {
      const emptied = await send(listUrl, { method: 'PUT', headers: { Authorization: `Bearer ${token}` }, body: '{"entries":[]}' })
      if (emptied?.status !== 200) {
        if (emptied?.status === 401) forget()
        return NOTICES.LIST_LEFT
      }
    }
    const gone = await ask('delete', { idToken: token })
    // No such account: the answer of an earlier try was lost.
    if (gone?.status === 200 || gone?.reason === 'USER_NOT_FOUND') {
      forget()
      show(null)
      at('email').value = ''
      return NOTICES.DELETED
    }
    if (!OVER.includes(gone?.reason)) return NOTICES.ACCOUNT_LEFT
    forget()
    return NOTICES.SIGN_IN_AGAIN
  }

  at('sign-in').addEventListener('submit', (event) => {
    event.preventDefault()
    return run(signIn)
  })
  at('reset').addEventListener('click', () => run(reset))
  at('delete').addEventListener('click', () => run(erase))
  at('cancel').addEventListener('click', () => run(async () => forget()))
  // The browser may keep the page as it is, and show it again on Back.
  document.defaultView.addEventListener('pagehide', () => {
    visit += 1
    forget()
    at('email').value = ''
    at('password').value = ''
    at('notice').textContent = ''
  })
  show('sign-in')
}
