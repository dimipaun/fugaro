// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// The share-sheet target's receive half: what a share from another app does to
// X2's composer (mobile identity and pairing plan, Task X3; D2788; M0's U7).
//
// **What it does, and the whole of it.** A text or a file shared into Fugaro is
// loaded into the composer as one unsent draft, prefixed with
// `/fugaro:spec-to-pr` -- the spec's "preselected" skill, which F21 spells as a
// prompt prefix because a phone cannot preselect a skill the way the CLI does.
// A shared spec therefore arrives ready to start the spec-to-PR flow, and the
// owner still reads it before sending. `expo-share-intent` -- the package M0
// names and the owner approved (2026-12-01) -- hands this module the payload at
// runtime; this module is the part with no device in it, so `receive.test.js`
// can drive it with a fake payload. `mobile/index.js` is where the plugin's
// `useShareIntent` hook is wired to it, over the composer the text screen
// (`src/text/`) draws.
//
// **It never sends.** The composer is X2's store and holds the draft; the send
// is `src/mailbox`'s client (the app's one write path, D113), and this module
// holds no client, no mailbox and no transport: `receive` calls
// `composer.change` and nothing else. The shared bytes are the owner's to send,
// and a share that sent itself would spend the owner's session on a spec they
// never read -- the one behaviour the task's acceptance forbids, and the
// first test in `receive.test.js` is written around it.
//
// **Why the prefix is editable text and not an injected command.** Z0 (Check
// 732, `docs/mobile-identity-pairing/context-spike.md`) found that a slash
// command injected while the session is idle is **queued** -- honoured at the
// next turn rather than run at once -- and never refused. So the prefix is
// loaded as plain editable text in the composer: the owner may edit or drop it,
// and nothing reaches the session until they press send.
//
// **A shared file has no readable bytes here, and the draft says so.** The
// plugin hands a shared file as a path, not as content, and this module reads
// no file system -- the approved package list adds no reader. So the file route
// loads the prefix and one line naming each shared file. That the session
// cannot open a phone path is a limitation of the mobile text route, named
// here and in the task's pull request rather than hidden.

/** The prompt prefix a shared item is loaded under, as F21 settled it. */
export const SHARE_PREFIX = '/fugaro:spec-to-pr';

/** The kinds of share this route recognises. */
export const SHARE_KINDS = Object.freeze({
  /** A selection or a URL: the text is the share. */
  TEXT: 'text',
  /** One or more files, whose content this route cannot read (see the header). */
  FILE: 'file',
  /** Nothing arrived, or nothing this route understands. */
  NONE: 'none',
});

/** The refusal codes this module answers with. One fault, one code. */
export const SHARE_CODES = Object.freeze({
  /** The payload handed to `receive` is not a share object. */
  BAD_SHARE: 'bad-share',
  /** The composer refused the draft: the receiver's one write did not land. */
  COMPOSER_REFUSED: 'composer-refused',
});

/** A value that is a string and not empty: what a payload field must be to count. */
function isNonEmptyString(value) {
  return typeof value === 'string' && value !== '';
}

/** A value that is an object this module can read fields off. */
function isObject(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

/** The text a payload carries: `text` first, and a shared URL's `webUrl` as the other spelling. */
function sharedText(raw) {
  if (isNonEmptyString(raw?.text)) return raw.text;
  if (isNonEmptyString(raw?.webUrl)) return raw.webUrl;
  return '';
}

/** The files a payload carries, as the plugin's own list; anything else is none. */
function sharedFiles(raw) {
  return Array.isArray(raw?.files) ? raw.files : [];
}

/** The name of one shared file: its `fileName`, else its `path`, else null. */
function fileName(file) {
  if (isNonEmptyString(file?.fileName)) return file.fileName;
  if (isNonEmptyString(file?.path)) return file.path;
  return null;
}

/**
 * Read one plugin payload into the shape a draft is built from: the kind, the
 * text, and the files. Text wins over files when a share carries both, because
 * the text is what the operator can read and send; a file-only share is the
 * route the header names.
 *
 * @param {unknown} raw the payload `expo-share-intent` handed over
 * @returns {{kind: string, text: string, files: object[]}}
 */
export function readShare(raw) {
  if (!isObject(raw)) return Object.freeze({ kind: SHARE_KINDS.NONE, text: '', files: [] });
  const text = sharedText(raw);
  if (text !== '') return Object.freeze({ kind: SHARE_KINDS.TEXT, text, files: sharedFiles(raw) });
  const files = sharedFiles(raw);
  if (files.length > 0) return Object.freeze({ kind: SHARE_KINDS.FILE, text: '', files });
  return Object.freeze({ kind: SHARE_KINDS.NONE, text: '', files: [] });
}

/**
 * The draft a share loads into the composer: the prefix, then the shared text
 * (or one line per file, since a file's bytes are not readable here). `''` for
 * a payload that carries nothing -- the composer is then left exactly as it was.
 *
 * @param {unknown} raw the payload `expo-share-intent` handed over
 * @param {string} prefix the prompt prefix
 * @returns {string}
 */
export function shareDraft(raw, prefix = SHARE_PREFIX) {
  const read = readShare(raw);
  if (read.kind === SHARE_KINDS.TEXT) return `${prefix}\n\n${read.text}`;
  if (read.kind === SHARE_KINDS.FILE) {
    const named = read.files.map(fileName).filter((name) => name !== null);
    const body = named.length > 0
      ? named.map((name) => `Shared file: ${name}`).join('\n')
      : 'A file was shared, but the phone did not name it.';
    return `${prefix}\n\n${body}`;
  }
  return '';
}

/**
 * Build the receiver a screen hands a share to.
 *
 * `composer` is X2's store (`src/text/composer.js`); `prefix` overrides
 * `SHARE_PREFIX` only for a test that wants a distinct one. Nothing else is an
 * argument, and that is the point: with no client, no transport and no mailbox
 * in its closure, `receive` has no way to send the draft it loads.
 *
 * @param {{composer: object, prefix?: string}} options
 * @returns {{receive: (raw: unknown) => object}} the receiver, with `receive`
 *   as its only door
 * @throws {TypeError} for a composer that is not X2's, or a prefix that is not one
 */
export function createShareReceiver({ composer, prefix = SHARE_PREFIX } = {}) {
  if (!isObject(composer) || typeof composer.change !== 'function') {
    throw new TypeError("createShareReceiver: X2's composer is required");
  }
  if (!isNonEmptyString(prefix)) throw new TypeError('createShareReceiver: a prefix is required');

  /**
   * Load one share into the composer, and answer what was loaded. The only
   * write is `composer.change`; a payload that carries nothing writes nothing.
   *
   * @param {unknown} raw
   * @returns {{ok: true, kind: string, loaded: boolean, length: number}
   *   | {ok: false, code: string, field: string|null}}
   */
  function receive(raw) {
    if (raw !== null && raw !== undefined && !isObject(raw)) {
      return Object.freeze({ ok: false, code: SHARE_CODES.BAD_SHARE, field: null });
    }
    const read = readShare(raw);
    if (read.kind === SHARE_KINDS.NONE) {
      return Object.freeze({ ok: true, kind: read.kind, loaded: false, length: 0 });
    }
    const draft = shareDraft(raw, prefix);
    const changed = composer.change(draft);
    if (changed?.ok !== true) {
      return Object.freeze({ ok: false, code: SHARE_CODES.COMPOSER_REFUSED, field: 'composer' });
    }
    return Object.freeze({ ok: true, kind: read.kind, loaded: true, length: draft.length });
  }

  return Object.freeze({ receive });
}
