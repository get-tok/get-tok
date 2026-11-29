import type { CentralSession } from '@/api/centralAuth'
import type { CentralTransport } from '@/api/authenticationContext'

// centralSessionPolicy.ts defines the central browser session admission,
// continuity, and legacy fallback decisions independently of Pinia, timers,
// storage, and requests. The owning store still fences asynchronous results
// and is solely responsible for publishing or withdrawing credentials.

// centralSessionDeadline validates a server-confirmed session before adoption.
// The server owns the absolute deadline; the browser cannot extend it.
export function centralSessionDeadline(response: CentralSession, now: number): number {
  const expiresAt = Date.parse(response.expires_at)
  if (
    response.auth_mode !== 'central' ||
    !Number.isFinite(expiresAt) ||
    expiresAt <= now ||
    !response.csrf_token ||
    response.csrf_token.length > 512 ||
    !response.user?.id
  ) {
    throw new Error('Invalid central session response')
  }
  return expiresAt
}

// matchesCentralSession allows profile refresh only for the same identity,
// CSRF proof and original deadline. A missing transport cannot authorize it.
export function matchesCentralSession(
  response: CentralSession,
  userID: number | undefined,
  current: Readonly<CentralTransport> | null,
): boolean {
  return (
    response.user.id === userID &&
    response.csrf_token === current?.csrfToken &&
    Date.parse(response.expires_at) === current?.expiresAt
  )
}

// permitsLegacyRestore distinguishes an absent or disabled central session
// from authority outages and proof failures. Only the explicitly allowed
// absence responses may enter the store's existing legacy restore path.
export function permitsLegacyRestore(error: unknown): boolean {
  if (typeof error !== 'object' || error === null) return false
  const { status, code } = error as { status?: number; code?: string }
  return status === 401 || status === 404 || (status === 503 && code === 'CENTRAL_DISABLED')
}
