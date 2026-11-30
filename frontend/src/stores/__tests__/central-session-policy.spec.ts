import { describe, expect, it } from 'vitest'
import type { CentralSession } from '@/api/centralAuth'
import type { User } from '@/api/identity.types'
import {
  centralSessionDeadline,
  matchesCentralSession,
  permitsLegacyRestore,
} from '../centralSessionPolicy'

// central-session-policy.spec.ts exercises pure central session decisions.
// Store tests separately cover timers, replacement, storage, and transport races.

const now = Date.parse('2026-11-29T12:00:00Z')
const session: CentralSession = {
  user: { id: 42 } as User,
  csrf_token: 'proof',
  expires_at: '2026-11-29T12:05:00Z',
  auth_mode: 'central',
}

describe('central session policy', () => {
  it('adopts only a valid session with a live absolute deadline', () => {
    expect(centralSessionDeadline(session, now)).toBe(now + 300_000)
    for (const candidate of [
      { ...session, expires_at: 'invalid' },
      { ...session, expires_at: new Date(now).toISOString() },
      { ...session, csrf_token: '' },
      { ...session, csrf_token: 'a'.repeat(513) },
      { ...session, user: { ...session.user, id: 0 } },
    ]) {
      expect(() => centralSessionDeadline(candidate, now)).toThrow(
        'Invalid central session response',
      )
    }
  })

  it('rejects changed profile identity, proof, deadline, and missing transport', () => {
    const transport = { csrfToken: session.csrf_token, expiresAt: now + 300_000 }
    expect(matchesCentralSession(session, 42, transport)).toBe(true)
    expect(matchesCentralSession(session, 43, transport)).toBe(false)
    expect(matchesCentralSession(session, 42, null)).toBe(false)
    expect(matchesCentralSession({ ...session, csrf_token: 'new' }, 42, transport)).toBe(false)
    expect(
      matchesCentralSession({ ...session, expires_at: new Date(now).toISOString() }, 42, transport),
    ).toBe(false)
  })

  it('does not treat authority outages or proof failure as permission to restore legacy', () => {
    expect(permitsLegacyRestore({ status: 401 })).toBe(true)
    expect(permitsLegacyRestore({ status: 404 })).toBe(true)
    expect(permitsLegacyRestore({ status: 503, code: 'CENTRAL_DISABLED' })).toBe(true)
    for (const error of [
      { status: 503, code: 'CENTRAL_UNAVAILABLE' },
      { status: 403, code: 'CENTRAL_PROOF_REQUIRED' },
      { status: 500 },
      new Error('network'),
      null,
    ]) {
      expect(permitsLegacyRestore(error)).toBe(false)
    }
  })
})
