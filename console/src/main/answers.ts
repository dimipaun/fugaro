// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
//
// The queue of answers one confirmation window delivers to the flow that opened
// it (the settings-edit plan's SU1; the console-fixes-late-nov plan's ED3). It
// lives on its own because three flows drive one window apiece and each needs
// the same small thing: the settings editor (`settingsedit.ts`), and the two
// Manage writes (`modelsadd.ts`, `imageadd.ts`).

import type { SettingsEditorAnswer } from './settingsedit'

/** Answers is one edit's queue of window answers, and it exists because a
 * window answers **twice**: the entry form's submit and the diff's confirmation
 * are delivered by the same `decide`, and the two can arrive in either order
 * relative to the flow's own awaits -- a `close(id)` from an installation that
 * moved delivers a decline while the flow is still running the dry run. The
 * queue holds one until the flow asks for it, so no answer is dropped and none
 * is delivered twice. */
export interface Answers {
  next(): Promise<SettingsEditorAnswer>
  deliver(answer: SettingsEditorAnswer): void
}

/** answerQueue builds one window's queue. */
export function answerQueue(): Answers {
  const queued: SettingsEditorAnswer[] = []
  const waiting: ((answer: SettingsEditorAnswer) => void)[] = []
  return {
    next(): Promise<SettingsEditorAnswer> {
      return new Promise<SettingsEditorAnswer>((resolve) => {
        const held = queued.shift()
        if (held === undefined) waiting.push(resolve)
        else resolve(held)
      })
    },
    deliver(answer: SettingsEditorAnswer): void {
      const waiter = waiting.shift()
      if (waiter === undefined) queued.push(answer)
      else waiter(answer)
    },
  }
}
