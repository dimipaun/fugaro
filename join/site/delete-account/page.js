// Deletes a person's sign-in account and its saved project list, once they sign in
// with their password or with Google. The session lives in one variable and is gone
// with the page. Only a trip to Google keeps anything: the id that ties its answer to this tab.

const ACCOUNTS = 'https://identitytoolkit.googleapis.com/v1/accounts'
const GOOGLE = 'https://accounts.google.com'
const KEPT = 'fugaro-delete-account'

export const NOTICES = {
  // One sentence for every refusal: which one it was would say whether the address has an account.
  NOT_SIGNED_IN: 'That didn’t work. Check the email address and password, or reset the password. After several tries, wait a few minutes.',
  RESET_SENT: 'If that address has an account, a reset mail is on its way. Choose a new password, then sign in here.',
  NO_EMAIL: 'Enter your full email address first.',
  CANCELLED: 'The Google sign-in was cancelled.',
  GOOGLE_REFUSED: 'The Google sign-in didn’t work. Try again.',
  ENDED: 'That sign-in has ended. Sign in again.',
  OTHER_SIGN_IN: 'This address signs in with a password. Go back and enter it, or reset it.',
  // Google may answer this for an address whose account has only a password.
  NO_ACCOUNT: 'No Fugaro account uses that Google sign-in. If you chose a password in the app, go back and sign in with it.',
  NEW_ACCOUNT_LEFT: 'You had no account with that Google sign-in, but one was just made. Sign in with Google again to delete it.',
  OFFLINE: 'The sign-in service isn’t answering. Try again in a few minutes.',
  WORKING: 'Working…',
  DELETED: 'Your account and its saved project list are deleted.',
  LIST_LEFT: 'Your account and its saved project list may not be deleted yet. Try again.',
  ACCOUNT_LEFT: 'Your saved project list is deleted, but your account may not be. Try again.',
  SIGN_IN_AGAIN: 'Your saved project list is deleted, but your account isn’t yet. Sign in again to finish.',
}

/** `GOOGLE_REFUSED` with the reason given for it. An address can carry one too, so only a bare code is shown. */
export const refusedFor = (reason) => (/^[A-Za-z_]{3,60}$/.test(reason) ? NOTICES.GOOGLE_REFUSED.replace('.', ` (${reason}).`) : NOTICES.GOOGLE_REFUSED)

/** What Firebase answers a reset with when only the address is why. None of them is told apart. */
const ABOUT_THE_ADDRESS = ['EMAIL_NOT_FOUND', 'USER_DISABLED', 'RESET_PASSWORD_EXCEED_LIMIT', 'TOO_MANY_ATTEMPTS_TRY_LATER']

/** What Firebase answers a Google sign-in with when nobody has that account. */
const NOBODY = ['EMAIL_NOT_FOUND', 'USER_NOT_FOUND']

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
  const view = document.defaultView
  let idToken = null
  let busy = false
  /** Moves on when the page is left, so that an answer that comes later signs nobody in. */
  let visit = 0
  /** Whether leaving the page ended a sign-in. */
  let ended = false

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
      return { status: response.status, body, reason: String(body?.error?.message ?? '').split(' : ')[0] }
    } catch {
      return null
    }
  }

  const ask = (method, fields) => send(`${ACCOUNTS}:${method}?key=${encodeURIComponent(apiKey)}`, { method: 'POST', body: JSON.stringify(fields) })

  /** Say `text`, and bring it into view: under the form it is off the bottom of most screens. */
  function say(text) {
    at('notice').textContent = text
    if (text) at('notice').scrollIntoView({ block: 'nearest' })
  }

  /** One screen at a time: the form with what it is about, the question, a result with its way back, or none. */
  function show(id) {
    at('about').hidden = id !== 'sign-in'
    at('sign-in').hidden = id !== 'sign-in'
    at('question').hidden = id !== 'question'
    at('again').hidden = id !== 'again'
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
    const mine = visit
    at('notice').textContent = NOTICES.WORKING
    try {
      const notice = await step()
      // With nothing to say, what leaving the page put there stays.
      if (notice !== null || mine === visit) say(notice ?? '')
    } finally {
      busy = false
    }
  }

  function question(token, email) {
    idToken = token
    at('who').textContent = email
    show('question')
    at('question').focus()
  }

  /** The session id kept for a trip to Google, which every opening ends, or null. */
  function takeKept() {
    try {
      const kept = view.sessionStorage.getItem(KEPT)
      view.sessionStorage.removeItem(KEPT)
      return kept
    } catch {
      // A browser that refuses storage kept nothing.
      return null
    }
  }

  /** The notice for an answer that is no sign-in, or null. */
  function googleFailure(answer) {
    if (!answer || answer.status === 429 || answer.status >= 500) return NOTICES.OFFLINE
    if (answer.status === 200) return answer.body ? null : NOTICES.OFFLINE
    return NOBODY.includes(answer.reason) ? NOTICES.NO_ACCOUNT : refusedFor(answer.reason)
  }

  async function goToGoogle() {
    const mine = visit
    const answer = await ask('createAuthUri', {
      providerId: 'google.com',
      continueUri: `${view.location.origin}/delete-account/`,
      // The answer is then a code in the query, good once and only with this tab's `sessionId`, and never a token.
      authFlowType: 'CODE_FLOW',
      customParameter: { prompt: 'select_account' },
    })
    if (mine !== visit) return null
    const failure = googleFailure(answer)
    if (failure) return failure
    const { authUri, sessionId } = answer.body
    if (typeof sessionId !== 'string' || !sessionId || !URL.canParse(authUri) || new URL(authUri).origin !== GOOGLE) return NOTICES.GOOGLE_REFUSED
    try {
      view.sessionStorage.setItem(KEPT, sessionId)
    } catch {
      return NOTICES.GOOGLE_REFUSED
    }
    show(null)
    view.location.assign(authUri)
    return NOTICES.WORKING
  }

  async function comeBack(sessionId, returned) {
    const mine = visit
    const error = new URL(returned).searchParams.get('error')
    if (error) return error === 'access_denied' ? NOTICES.CANCELLED : refusedFor(error)
    // `autoCreate` is described only in the reference of this method's v3: it refuses a person with no account.
    const answer = await ask('signInWithIdp', { requestUri: returned, sessionId, returnSecureToken: true, autoCreate: false })
    const failure = googleFailure(answer)
    if (failure) return failure
    const { idToken: token, isNewUser, needConfirmation, originalEmail, email } = answer.body
    if (needConfirmation === true) return NOTICES.OTHER_SIGN_IN
    if (typeof token !== 'string' || !token) return NOTICES.GOOGLE_REFUSED
    // Made by this very sign-in all the same: it goes, even if the page was left meanwhile.
    if (isNewUser === true) {
      const gone = await ask('delete', { idToken: token })
      return gone?.status === 200 || gone?.reason === 'USER_NOT_FOUND' ? NOTICES.NO_ACCOUNT : NOTICES.NEW_ACCOUNT_LEFT
    }
    if (mine !== visit) return null
    // The account's own address, when Google's is another.
    const account = originalEmail || email
    if (typeof account !== 'string' || !account) return NOTICES.GOOGLE_REFUSED
    question(token, account)
    return null
  }

  // Accounts from Microsoft or Apple are to get their own way to `question` here,
  // once the app has them; what follows is the same for all.
  async function signIn() {
    const mine = visit
    const email = at('email').value.trim()
    const password = at('password').value
    at('password').value = ''
    const answer = await ask('signInWithPassword', { email, password, returnSecureToken: true })
    if (mine !== visit) return null
    if (answer?.status !== 200 && answer?.status !== 400) return NOTICES.OFFLINE
    if (typeof answer.body?.idToken !== 'string') return NOTICES.NOT_SIGNED_IN
    question(answer.body.idToken, email)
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
  at('google').addEventListener('click', () => run(goToGoogle))
  at('reset').addEventListener('click', () => run(reset))
  at('delete').addEventListener('click', () => run(erase))
  at('cancel').addEventListener('click', () => run(async () => forget()))
  at('again').addEventListener('click', () => run(async () => {
    show('sign-in')
    at('google').focus()
    return null
  }))
  // The browser may keep the page as it is, and show it again on Back.
  view.addEventListener('pagehide', () => {
    ended = busy || idToken !== null
    visit += 1
    forget()
    at('email').value = ''
    at('password').value = ''
    at('notice').textContent = ''
  })
  view.addEventListener('pageshow', (event) => {
    if (!event.persisted) return
    const kept = takeKept()
    if (!kept && !ended) return
    show('again')
    say(NOTICES.ENDED)
  })

  const kept = takeKept()
  const returned = view.location.href
  const query = new URL(returned).searchParams
  const isAnswer = query.has('code') || query.has('error')
  if (isAnswer) view.history.replaceState(null, '', '/delete-account/')
  if (isAnswer && kept) {
    show(null)
    return run(async () => {
      const notice = await comeBack(kept, returned)
      if (notice !== null) show('again')
      else if (idToken === null) show('sign-in')
      return notice
    })
  }
  show(isAnswer || kept ? 'again' : 'sign-in')
  if (isAnswer || kept) say(NOTICES.ENDED)
}
