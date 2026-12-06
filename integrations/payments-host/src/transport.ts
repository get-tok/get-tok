import { timingSafeEqual } from 'node:crypto';
import { canonicalJson, digest, sameScope } from '@agent-teams/payments-core';
import type { EvidenceMessage, PaymentScope } from '@agent-teams/payments-core';
import type { PaymentDeliveryReceipt } from '@agent-teams/payments-postgres';

// transport.ts carries SDK evidence across the private GetTok callback without
// changing the SDK's financial identity. SDK digests cover its canonical body
// before the bodyDigest field is added. Sending those exact bytes and a detached
// digest lets Go verify the published representation without implementing a
// competing JSON canonicalizer or converting exact monetary strings to numbers.
//
// A successful HTTP response only acknowledges delivery when it repeats the
// original message identity and digest. GetTok owns the durable receipt and
// native effect or held obligation. A timeout, redirect, malformed receipt or
// mismatched identity leaves the SDK delivery pending for its existing worker.

/** These bounds constrain private JSON exchanges independently of provider SDK admission limits. */
export const contractVersion = '1';
export const evidenceBodyLimit = 2 * 1024 * 1024;
export const commandBodyLimit = 16 * 1024;
const receiptBodyLimit = 2 * 1024;

/** DeliveryTarget supplies the independently authenticated native consumer and its bounded transport. */
export type DeliveryTarget = Readonly<{
  url: string; // Native evidence callback URL.
  secret: string; // Private callback bearer secret.
  scope: PaymentScope; // Configured financial owner namespace.
  producerNamespace: string; // Stable SDK producer identity.
  timeoutMs?: number; // Milliseconds until transport cancellation.
  purchaseKey?: string; // Original native order request key.
}>;

/** PaymentTransportError preserves an HTTP refusal without retaining sensitive request or response bodies. */
export class PaymentTransportError extends Error {
  readonly status: number; // Safe HTTP response status.

  /** PaymentTransportError records a bounded failure code for callers and transport tests. */
  constructor(status: number, message: string) {
    super(message);
    this.name = 'PaymentTransportError';
    this.status = status;
  }
}

/** validSecret reports whether a service credential meets the private endpoint's configuration floor. */
export function validSecret(value: string): boolean {
  return value.length >= 32 && value.length <= 1024 && !/[\x00-\x20\x7f]/u.test(value);
}

/** authenticated compares the entire supplied bearer value without early content-dependent byte comparison. */
export function authenticated(header: string | null, expected: string): boolean {
  const actual = Buffer.from(header ?? '');
  const wanted = Buffer.from(`Bearer ${expected}`);
  return actual.length === wanted.length && timingSafeEqual(actual, wanted);
}

/** privateEndpoint validates a configured service destination before any credential can leave this process.
 * HTTPS is required outside loopback. Query strings, fragments and embedded credentials are rejected so
 * transport redirects and URL parsing cannot silently change the intended authenticated boundary.
 */
export function privateEndpoint(value: string): URL {
  const parsed = new URL(value);
  const loopback = ['127.0.0.1', 'localhost', '[::1]'].includes(parsed.hostname);
  if ((parsed.protocol !== 'https:' && !(parsed.protocol === 'http:' && loopback)) ||
      parsed.username !== '' || parsed.password !== '' || parsed.search !== '' || parsed.hash !== '') {
    throw new TypeError('Private payment endpoint requires HTTPS or loopback HTTP');
  }
  return parsed;
}

/** readBoundedBody reads complete bytes while rejecting streams that exceed their declared boundary.
 * It cancels an oversized stream before returning a typed refusal. Empty bodies remain empty so the
 * caller's parser can distinguish missing input from a successfully decoded object.
 */
export async function readBoundedBody(response: Request | Response, maximum: number): Promise<Uint8Array> {
  const reader = response.body?.getReader();
  if (reader === undefined) return new Uint8Array();
  const chunks: Uint8Array[] = [];
  let size = 0;
  try {
    for (;;) {
      const next = await reader.read();
      if (next.done) break;
      size += next.value.byteLength;
      if (size > maximum) {
        // Cancel unread bytes because the peer may otherwise continue allocating memory after this exchange has already failed.
        await reader.cancel();
        throw new PaymentTransportError(413, 'Payment response exceeds its byte limit');
      }
      chunks.push(next.value);
    }
  } finally {
    reader.releaseLock();
  }
  return Buffer.concat(chunks);
}

/** evidenceBytes validates an SDK-owned message and preserves its exact canonical digest input.
 * The SDK computes identity from producer, scope, aggregate and revision, then hashes the canonical
 * message without bodyDigest. Both checks occur before sending any evidence to the native owner.
 * Go hashes the returned bytes directly, avoiding lossy number conversion or a second canonicalization
 * rule. Removing one field changes only the transport representation; every financial field and the
 * SDK message identity remain part of the bytes protected by the original published digest.
 */
export function evidenceBytes(message: EvidenceMessage, target: DeliveryTarget): string {
  const { bodyDigest, ...body } = message;
  if (message.envelopeVersion !== 1 || message.schemaVersion !== 1 ||
      !sameScope(message.scope, target.scope) || message.producerNamespace !== target.producerNamespace ||
      !Number.isSafeInteger(message.revision) || message.revision < 1 ||
      message.messageId !== digest([message.producerNamespace, message.scope, message.aggregate, message.revision]) ||
      digest(body) !== bodyDigest) {
    throw new TypeError('Payment evidence identity or digest mismatch');
  }
  const bytes = canonicalJson(body);
  if (Buffer.byteLength(bytes) > evidenceBodyLimit) throw new RangeError('Payment evidence is too large');
  return bytes;
}

/** deliverEvidence waits for the native consumer's exact durable receipt before resolving its SDK callback.
 * Transport cancellation and lost responses do not authorize another payment or another evidence identity.
 * The SDK retains delivery responsibility and can replay this same message after a failed attempt.
 */
export async function deliverEvidence(message: EvidenceMessage, target: DeliveryTarget): Promise<PaymentDeliveryReceipt> {
  const endpoint = privateEndpoint(target.url);
  if (!validSecret(target.secret)) throw new TypeError('Invalid evidence callback credential');
  const timeoutMs = target.timeoutMs ?? 10_000;
  if (!Number.isSafeInteger(timeoutMs) || timeoutMs < 1 || timeoutMs > 60_000) {
    throw new RangeError('Invalid evidence callback timeout');
  }
  const body = evidenceBytes(message, target);
  const response = await fetch(endpoint, {
    method: 'POST',
    redirect: 'error',
    signal: AbortSignal.timeout(timeoutMs),
    headers: {
      authorization: `Bearer ${target.secret}`,
      'content-type': 'application/json',
      'x-payments-contract': contractVersion,
      'x-payments-body-digest': message.bodyDigest,
      ...(target.purchaseKey === undefined ? {} : { 'x-gettok-purchase-key': Buffer.from(target.purchaseKey, 'utf8').toString('base64url') }),
    },
    body,
  });
  if (response.status !== 200 || response.headers.get('x-payments-contract') !== contractVersion) {
    // Drain a bounded error response for resource cleanup without retaining provider or customer data in an exception.
    await readBoundedBody(response, receiptBodyLimit);
    throw new PaymentTransportError(response.status, 'Native payment evidence receipt unavailable');
  }
  const receipt: unknown = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(await readBoundedBody(response, receiptBodyLimit)));
  if (receipt === null || typeof receipt !== 'object' || Array.isArray(receipt) ||
      !('messageId' in receipt) || !('bodyDigest' in receipt) ||
      receipt.messageId !== message.messageId || receipt.bodyDigest !== message.bodyDigest) {
    throw new PaymentTransportError(502, 'Native payment receipt identity mismatch');
  }
  return { messageId: message.messageId, bodyDigest: message.bodyDigest };
}
