// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
//
// clip is the one way a drawn cell holds a long value without an inner
// scroller (D3707): it writes the text, adds the stylesheet's one-line
// ellipsis class, and puts the whole value in the title, so a cut cell can
// still be read on hover. New cells use it; `.notice-title` and the graph's
// `cutTitle` keep their existing cut.

import type { ElementLike } from './app'

/** CLIP_CLASS is the stylesheet hook that cuts a cell to one line, ellipsis. */
export const CLIP_CLASS = 'clip'

/**
 * clip writes `text` into `element`, keeps any class the element already
 * carries and adds `CLIP_CLASS`, and sets `title` to the whole `text` so the
 * cut value stays readable. The text is written as text, never as markup.
 */
export function clip(element: ElementLike, text: string): void {
  element.textContent = text
  const existing = element.getAttribute('class')
  element.setAttribute('class', existing === null || existing === '' ? CLIP_CLASS : `${existing} ${CLIP_CLASS}`)
  element.setAttribute('title', text)
}
