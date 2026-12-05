// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.

import { describe, expect, it } from 'vitest'

import { CLIP_CLASS, clip } from '../../src/renderer/clip'
import { FakeDocument } from '../support/fakeDom'

describe('clip', () => {
  it('writes the text, the clip class and the full title', () => {
    const document = new FakeDocument()
    const cell = document.createElement('td')

    clip(cell, 'api, web +2')

    expect(cell.textContent).toBe('api, web +2')
    expect(cell.getAttribute('class')).toBe(CLIP_CLASS)
    expect(cell.getAttribute('title')).toBe('api, web +2')
  })

  it('keeps a class the element already carries', () => {
    const document = new FakeDocument()
    const cell = document.createElement('td')
    cell.setAttribute('class', 'live-repos')

    clip(cell, 'api, web +2')

    expect(cell.getAttribute('class')).toBe(`live-repos ${CLIP_CLASS}`)
  })

  it('never writes text as markup', () => {
    const document = new FakeDocument()
    const cell = document.createElement('td')

    clip(cell, '<b>not markup</b>')

    expect(cell.textContent).toBe('<b>not markup</b>')
  })
})
