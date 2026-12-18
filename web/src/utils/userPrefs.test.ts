// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from 'vitest'
import { loadUserPrefs, saveUserPrefs } from './userPrefs'

describe('completion sound preference', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  it('defaults to enabled and persists an explicit opt-out per user', () => {
    expect(loadUserPrefs('notice-test').completionSound).toBeUndefined()
    expect(loadUserPrefs('notice-test').completionNotifications).toBeUndefined()
    saveUserPrefs('notice-test', { completionSound: false })
    expect(loadUserPrefs('notice-test').completionSound).toBe(false)
    expect(loadUserPrefs('notice-other').completionSound).toBeUndefined()
  })
})
