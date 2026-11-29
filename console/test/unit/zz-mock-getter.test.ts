import { describe, expect, it, vi } from 'vitest'

const box = vi.hoisted(() => ({ value: 'first' as string }))

vi.mock('../src/shared/version', async (importOriginal) => {
  const real = await importOriginal<typeof import('../src/shared/version')>()
  return {
    ...real,
    get CONSOLE_CLI_UPGRADE_COMMAND() {
      return box.value
    },
  }
})

import { CONSOLE_CLI_UPGRADE_COMMAND } from '../src/shared/version'

describe('getter mock', () => {
  it('is live', () => {
    expect(CONSOLE_CLI_UPGRADE_COMMAND).toBe('first')
    box.value = 'second'
    expect(CONSOLE_CLI_UPGRADE_COMMAND).toBe('second')
  })
})
