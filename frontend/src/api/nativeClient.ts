import { apiClient } from './client'

// nativeClient.ts keeps browser approval on the existing authenticated HTTP
// client, including its ordinary login and CSRF behavior. Native bearer and
// inference credentials never enter this browser API. The returned review binds
// a short-lived request to the authenticated browser session before a decision.
//
// Callers cancel reads when the visible account or attempt changes. Decisions
// carry only the explicit approval choice; the server preserves callback and
// application identity from the original attempt. Navigation belongs to the
// view after it checks that a response still belongs to the active review.

// NativeBrowserReview describes the fixed first-party authorization request.
export interface NativeBrowserReview {
  attemptId: string // Opaque server-owned browser attempt.
  applicationName: string // Reviewed application display name.
  clientId: string // Fixed public application identity.
  resource: string // Canonical GetTok service origin.
  redirectUri: string // Original loopback callback without credentials.
  expiresAt: string // Exclusive approval deadline.
  capabilities: string[] // Fixed scoped application permissions.
  accountId: string // Decimal authenticated native account.
}

// reviewNativeClient claims one attempt for the existing authenticated browser.
export async function reviewNativeClient(
  attempt: string,
  signal: AbortSignal,
): Promise<NativeBrowserReview> {
  const { data } = await apiClient.get<NativeBrowserReview>(
    `/native/authorization/${encodeURIComponent(attempt)}`,
    { signal },
  )
  return data
}

// decideNativeClient submits one explicit decision under the original session.
export async function decideNativeClient(
  attempt: string,
  allow: boolean,
  signal: AbortSignal,
): Promise<string> {
  const { data } = await apiClient.post<{ redirectUri: string }>(
    `/native/authorization/${encodeURIComponent(attempt)}/approve`,
    { allow },
    { signal },
  )
  return data.redirectUri
}
