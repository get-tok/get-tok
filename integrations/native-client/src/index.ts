/**
 * index.ts provides the private native GetTok client used by Desktop main.
 * Callers own credentials, rotation and durable operation identities; the client
 * never automatically retries a mutation or follows a credential-bearing redirect.
 * Bounded response reads preserve failures instead of inventing empty analytics.
 */

import { validateNativeResponse } from './validate.js';

import type { components } from './generated/api.js';

/** NativeConnection is generated from the native owner's reviewed REST contract. */
export type NativeConnection = components['schemas']['NativeConnection'];
/** NativeTokenResult is generated from the native owner's reviewed REST contract. */
export type NativeTokenResult = components['schemas']['NativeTokenResult'];
/** NativeWindow is generated from the native owner's reviewed REST contract. */
export type NativeWindow = components['schemas']['NativeWindow'];
/** NativeStatus is generated from the native owner's reviewed REST contract. */
export type NativeStatus = components['schemas']['NativeStatus'];
/** NativeModel is generated from the native owner's reviewed REST contract. */
export type NativeModel = components['schemas']['NativeModel'];
/** NativeModels is generated from the native owner's reviewed REST contract. */
export type NativeModels = components['schemas']['NativeModels'];
/** NativeRecipientInput is generated from the native owner's reviewed REST contract. */
export type NativeRecipientInput = components['schemas']['NativeRecipientInput'];
/** NativeRecipientResult is generated from the native owner's reviewed REST contract. */
export type NativeRecipientResult = components['schemas']['NativeRecipientResult'];
/** NativeUsage is generated from the native owner's reviewed REST contract. */
export type NativeUsage = components['schemas']['NativeUsage'];
/** NativeAuthorizeInput is generated from the native owner's reviewed REST contract. */
export type NativeAuthorizeInput = components['schemas']['NativeAuthorizeInput'];
/** NativeAuthorizationResult is generated from the native owner's reviewed REST contract. */
export type NativeAuthorizationResult = components['schemas']['NativeAuthorizationResult'];
/** NativeExchangeInput is generated from the native owner's reviewed REST contract. */
export type NativeExchangeInput = components['schemas']['NativeExchangeInput'];
/** NativeRevokeInput is generated from the native owner's reviewed REST contract. */
export type NativeRevokeInput = components['schemas']['NativeRevokeInput'];
/** NativeRevocation is generated from the native owner's reviewed REST contract. */
export type NativeRevocation = components['schemas']['NativeRevocation'];

/** NativeClientError retains machine categories without server payloads or credentials. */
export class NativeClientError extends Error {
  readonly reason: string; // stable safe error category
  readonly status: number; // original HTTP response status
  /** constructor retains a safe stable reason and its HTTP response status. */
  constructor(reason: string, status: number) {
    super(`GetTok request failed: ${reason}`);
    this.name = 'NativeClientError';
    this.reason = reason;
    this.status = status;
  }
}
/** NativeClientOptions injects transport while keeping credential ownership with Desktop. */
export interface NativeClientOptions {
  baseUrl: string; // canonical GetTok service origin
  transport?: typeof fetch; // optional controlled test transport
}
/** record validates object boundaries before reading protocol response envelope fields. */
function record(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/** createNativeClient binds one origin and exposes bounded native owner operations.
 * Each request combines caller cancellation with a finite deadline and caps
 * bytes before parsing. Mutations preserve the original operation identity.
 * Desktop owns its connection generation and rejects stale results before
 * storing credentials or changing the source of a later launch.
 */
export function createNativeClient(options: NativeClientOptions) {
  const origin = new URL(options.baseUrl);
  if (origin.username || origin.password || origin.search || origin.hash || origin.pathname !== '/' || options.baseUrl !== origin.origin ||
    (origin.protocol !== 'https:' && !(origin.protocol === 'http:' && origin.hostname === '127.0.0.1'))) {
    throw new NativeClientError('NATIVE_INVALID_ORIGIN', 0);
  }
  const transport = options.transport ?? fetch;
  const base = `${origin.origin}/api/v1/native`;
  const identity = { clientId: 'agent-teams-desktop', resource: origin.origin };

  /** request bounds transport and validates the existing response envelope.
   * Body reads share its deadline; errors omit credentials and server payloads.
   * Local cancellation does not assert rollback of a remote mutation whose
   * result became unavailable before the client received its durable receipt.
   */
  async function request<T>(method: string, path: string, token?: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    const deadline = AbortSignal.timeout(15_000);
    const combined = signal ? AbortSignal.any([deadline, signal]) : deadline;
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (token) headers.Authorization = `Bearer ${token}`;
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const response = await transport(`${base}${path}`, {
      method, headers, body: body === undefined ? undefined : JSON.stringify(body),
      credentials: 'omit', cache: 'no-store', redirect: 'error', signal: combined,
    });
    const reader = response.body?.getReader();
    if (!reader) throw new NativeClientError('NATIVE_INVALID_RESPONSE', response.status);
    const chunks: Uint8Array[] = [];
    let length = 0;
    try {
      for (;;) {
        const chunk = await reader.read();
        if (chunk.done) break;
        length += chunk.value.byteLength;
        if (length > 1_048_576) throw new NativeClientError('NATIVE_RESPONSE_TOO_LARGE', response.status);
        chunks.push(chunk.value);
      }
    } finally {
      // Close an unfinished body when parsing never starts, preventing rejected
      // responses from retaining a transport resource beyond the request lifetime.
      await reader.cancel().catch(() => undefined);
      reader.releaseLock();
    }
    const bytes = new Uint8Array(length);
    let offset = 0;
    for (const chunk of chunks) { bytes.set(chunk, offset); offset += chunk.byteLength; }
    let envelope: unknown;
    try { envelope = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes)); }
    catch { throw new NativeClientError('NATIVE_INVALID_RESPONSE', response.status); }
    if (!record(envelope)) throw new NativeClientError('NATIVE_INVALID_RESPONSE', response.status);
    if (!response.ok || envelope.code !== 0) {
      const reason = typeof envelope.reason === 'string' && /^[A-Z0-9_]{1,80}$/.test(envelope.reason) ? envelope.reason : 'NATIVE_REQUEST_FAILED';
      throw new NativeClientError(reason, response.status);
    }
    if (!record(envelope.data)) throw new NativeClientError('NATIVE_INVALID_RESPONSE', response.status);
    if ('contractVersion' in envelope.data && envelope.data.contractVersion !== 1) throw new NativeClientError('NATIVE_INCOMPATIBLE_VERSION', response.status);
    if (!validateNativeResponse(envelope.data, path, method, origin.origin)) throw new NativeClientError('NATIVE_INVALID_RESPONSE', response.status);
    return envelope.data as T;
  }

  return {
    /** begin creates an approval attempt before opening the system browser. */
    async begin(input: NativeAuthorizeInput, signal?: AbortSignal): Promise<NativeAuthorizationResult> {
      const result = await request<NativeAuthorizationResult>('POST', '/authorize', undefined, { ...identity, ...input }, signal);
      const target = new URL(result.authorizationUrl);
      if (target.origin !== origin.origin || target.pathname !== '/native/authorize') throw new NativeClientError('NATIVE_INVALID_RESPONSE', 0);
      return result;
    },
    /** exchange redeems one browser code under the original proof key. */
    exchange(input: NativeExchangeInput, signal?: AbortSignal) {
      return request<NativeTokenResult>('POST', '/token', undefined, { ...identity, grantType: 'authorization_code', ...input }, signal);
    },
    /** refresh consumes one credential; lost responses require fresh browser authorization. */
    refresh(refreshToken: string, signal?: AbortSignal) {
      return request<NativeTokenResult>('POST', '/token', undefined, { ...identity, grantType: 'refresh_token', refreshToken }, signal);
    },
    /** connection reads approved authority without disclosing managed inference credentials. */
    connection(token: string, signal?: AbortSignal) { return request<NativeConnection>('GET', '/connection', token, undefined, signal); },
    /** status remains readable when subscription allowance cannot fund new inference. */
    status(token: string, signal?: AbortSignal) { return request<NativeStatus>('GET', '/status', token, undefined, signal); },
    /** models reads qualified combinations under current native account authorization. */
    models(token: string, signal?: AbortSignal) { return request<NativeModels>('GET', '/models', token, undefined, signal); },
    /** ensureRecipient replays retained operations without inventing another mutation identity. */
    ensureRecipient(token: string, bindingId: string, input: NativeRecipientInput, signal?: AbortSignal) {
      return request<NativeRecipientResult>('PUT', `/recipients/${encodeURIComponent(bindingId)}`, token, input, signal);
    },
    /** revokeRecipient retires an owned binding while preserving its historical usage. */
    revokeRecipient(token: string, bindingId: string, input: NativeRevokeInput, signal?: AbortSignal) {
      return request<NativeRevocation>('DELETE', `/recipients/${encodeURIComponent(bindingId)}`, token, input, signal);
    },
    /** revoke removes application authority and retains unfinished native cleanup work. */
    revoke(token: string, signal?: AbortSignal) { return request<NativeRevocation>('POST', '/revoke', token, {}, signal); },
    /** usage reads retained history independently of current inference credential availability. */
    usage(token: string, bindingId: string, dates: { startDate: string; endDate: string; keyId?: string }, signal?: AbortSignal) {
      const query = new URLSearchParams({ start_date: dates.startDate, end_date: dates.endDate, timezone: 'UTC' });
      if (dates.keyId !== undefined) query.set('key_id', dates.keyId);
      return request<NativeUsage>('GET', `/recipients/${encodeURIComponent(bindingId)}/usage?${query}`, token, undefined, signal);
    },
  };
}
