// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// One request held to a time, a size and its caller's own cancel (issue #7307).
// It opens no network itself: the egress files hand it their `fetch` call, so
// `src/boundary.test.js` still names every file a byte can leave from.

export const HTTP_CODES = Object.freeze({
  /** The request could not be made, or its answer could not be read. */
  NETWORK: 'network',
  /** No whole answer came in time. */
  TIMEOUT: 'timeout',
  /** The caller's signal was aborted. */
  CANCELLED: 'cancelled',
  /** The answer is over the bound. */
  BAD_RESPONSE: 'bad-response',
});

const TIMEOUT_MS = 15_000;

/** Every answer read here is a few tokens in JSON; a caller that reads more says how much. */
export const MAX_ANSWER_BYTES = 64 << 10;

function refuse(code) {
  return Object.freeze({ ok: false, code, field: code === HTTP_CODES.BAD_RESPONSE ? 'response' : 'network' });
}

/** The body's text, or null once it passes the bound: `voice-switch/hop.js`'s rule. */
async function readText(response, maxBytes) {
  const claimed = Number(response.headers?.get?.('content-length'));
  if (claimed > maxBytes) return null;
  const reader = response.body?.getReader?.();
  if (reader === undefined) {
    // React Native's own `fetch` has no readable body, so this one is counted after.
    const text = await response.text();
    return text.length > maxBytes ? null : text;
  }
  const decoder = new TextDecoder();
  let size = 0;
  let text = '';
  for (;;) {
    const { done, value } = await reader.read();
    if (done) return text + decoder.decode();
    size += value.byteLength;
    if (size > maxBytes) return null;
    text += decoder.decode(value, { stream: true });
  }
}

/**
 * Run `open(signal)`, a `fetch` call, and read its answer: `{ ok, status, body }`,
 * or a refusal. What the platform threw is never carried: it may quote the request.
 */
export async function bounded(open, { timeoutMs = TIMEOUT_MS, maxBytes = MAX_ANSWER_BYTES, signal } = {}) {
  if (signal?.aborted) return refuse(HTTP_CODES.CANCELLED);
  const controller = new AbortController();
  let settle;
  const stopped = new Promise((resolve) => {
    settle = resolve;
  });
  const stop = (code) => {
    // Resolved before the abort, so the rejection it causes cannot win the race.
    settle(refuse(code));
    controller.abort();
  };
  const cancel = () => stop(HTTP_CODES.CANCELLED);
  const timer = setTimeout(() => stop(HTTP_CODES.TIMEOUT), timeoutMs);
  signal?.addEventListener('abort', cancel);
  const answered = (async () => {
    try {
      const response = await open(controller.signal);
      const body = await readText(response, maxBytes);
      if (body !== null) return { ok: true, status: response.status, body };
    } catch {
      return refuse(HTTP_CODES.NETWORK);
    }
    // Aborted, so the rest of the body is not downloaded.
    controller.abort();
    return refuse(HTTP_CODES.BAD_RESPONSE);
  })();
  try {
    return await Promise.race([answered, stopped]);
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener('abort', cancel);
  }
}
