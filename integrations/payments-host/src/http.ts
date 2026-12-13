import { createServer } from 'node:http';
import type { IncomingMessage, ServerResponse } from 'node:http';
import { assertIdentifier, canonicalJson } from '@agent-teams/payments-core';
import type { ErrorCode, OfferSnapshot, PaymentsCheckout, PaymentsRead, PaymentsManagement, PaymentsProcessing, PaymentScope, PlanChangeBilling, VerifiedInput } from '@agent-teams/payments-core';
import type { ProviderResult } from '@agent-teams/payments-core/provider';
import { authenticated, commandBodyLimit, contractVersion, evidenceBodyLimit, PaymentTransportError, readBoundedBody, validSecret } from './transport.js';

// http.ts exposes the small private payment command surface and verified Paddle
// webhook custody. GetTok authenticates the payer and saves immutable order terms
// before calling these endpoints. The host binds every command to one configured
// financial namespace and passes stable request identities to the SDK, which owns
// provider mutation admission, uncertainty and deduplication.
//
// A plan change carries no billing from the caller: the host picks it from its
// catalog's plan ranks, so an upgrade is charged now and a downgrade waits for the
// renewal. The SDK applies the same rule again before it calls the provider.
//
// Buyer reads require the buyer identity even when an operation identifier is
// known. Worker, recovery and broad customer-portal authority never appear on
// this HTTP surface. The webhook path delegates signature verification and
// durable intake to the SDK, then acknowledges custody while its existing worker
// continues reduction and native delivery independently of the request.

/** HttpPayments gives the private server only commands, scoped reads and verified custody capabilities. */
export type HttpPayments = PaymentsCheckout & PaymentsRead &
  Pick<PaymentsManagement, 'requestCancellation' | 'openPaymentUpdate' | 'changePlan'> &
  Pick<PaymentsProcessing, 'ingestVerifiedInput' | 'refreshPurchase'>;

/** HttpOptions binds the listener to one owner and an independently verified provider ingress. */
export type HttpOptions = Readonly<{
  payments: HttpPayments; // Borrowed SDK role capabilities.
  scope: PaymentScope; // Fixed merchant application namespace.
  serviceSecret: string; // Private native-service bearer credential.
  resolvePurchaseOffer: (buyerId: string, offerId: string, requestKey: string) => Promise<OfferSnapshot | undefined>; // Original intent or immutable catalog lookup.
  // resolvePlanChangeBilling returns the billing the server chose for one plan change, or the
  // refusal to answer without calling the SDK. Only the recurring scope supplies it; without
  // it the route answers unsupported, because a one-time profile has no plan to change.
  resolvePlanChangeBilling?: (buyerId: string, bindingId: string, requestKey: string, offerId: string) => Promise<PlanChangeBilling | ErrorCode>;
  verifyWebhook: (body: Uint8Array, signature: string) => Promise<ProviderResult<VerifiedInput>> | ProviderResult<VerifiedInput>; // SDK-owned raw webhook verification.
  webhookPath?: '/webhooks/nowpayments'; // Explicit synthetic manual ingress; default is Paddle.
  signatureHeader?: 'x-nowpayments-sig'; // Provider-specific verification header; default is Paddle.
  scheduleWebhookReconciliation?: (input: VerifiedInput) => Promise<void>; // Durable provider-read admission after verified custody; never a buyer capability.
  port?: number; // Listener port; zero selects dynamically.
  hostname?: string; // Listener address; defaults to loopback. Commands still require a loopback peer.
}>;

/** commandFields records the exact authored version-one request shapes accepted by each private route. */
const commandFields: Readonly<Record<string, readonly string[]>> = {
  '/v1/purchases': ['buyerId', 'offerId', 'requestKey', 'expectedOffer'],
  '/v1/operations/read': ['buyerId', 'operationId'],
  '/v1/purchases/read': ['buyerId', 'intentId'],
  '/v1/purchases/refresh': ['buyerId', 'intentId'],
  '/v1/subscriptions/read': ['buyerId', 'bindingId'],
  '/v1/subscriptions/cancel': ['buyerId', 'bindingId', 'requestKey'],
  '/v1/subscriptions/payment-update': ['buyerId', 'bindingId', 'requestKey'],
  '/v1/subscriptions/change-plan': ['buyerId', 'bindingId', 'requestKey', 'offerId'],
};

/** commandRecord accepts only the route's exact identifier fields before entering a buyer capability.
 * Unknown or missing fields are rejected. Values retain their original spelling, so validation cannot
 * silently bind a retried payment command to a different request key, buyer or immutable offer.
 */
function commandRecord(value: unknown, fields: readonly string[]): Record<string, string> {
  if (value === null || typeof value !== 'object' || Array.isArray(value) || Object.keys(value).length !== fields.length) {
    throw new PaymentTransportError(400, 'Invalid payment command');
  }
  const record: Record<string, string> = {};
  for (const field of fields) {
    if (field === 'expectedOffer') continue;
    const item: unknown = Reflect.get(value, field);
    try {
      assertIdentifier(item);
    } catch {
      throw new PaymentTransportError(400, 'Invalid payment command field');
    }
    record[field] = item;
  }
  return record;
}

/** executeCommand delegates one validated request to its explicitly selected buyer-scoped SDK capability. */
async function executeCommand(path: string, fields: Record<string, string>, payments: HttpPayments): Promise<unknown> {
  const buyerId = fields['buyerId']!;
  switch (path) {
    case '/v1/purchases':
      return payments.startPurchase({ buyerId, offerId: fields['offerId']!, requestKey: fields['requestKey']! });
    case '/v1/operations/read': {
      const value = await payments.readOperation({ buyerId, operationId: fields['operationId']! });
      return value === undefined ? { kind: 'rejected', code: 'ownership_mismatch' } : { kind: 'succeeded', value };
    }
    case '/v1/purchases/read': {
      const value = await payments.readPurchase(buyerId, fields['intentId']!);
      return value === undefined ? { kind: 'rejected', code: 'ownership_mismatch' } : { kind: 'succeeded', value };
    }
    case '/v1/purchases/refresh':
      // Authenticated provider reads of the buyer's own transactions recover a lost or delayed
      // notification. Evidence still passes the SDK completion rules and native receipt custody.
      return payments.refreshPurchase(buyerId, fields['intentId']!);
    case '/v1/subscriptions/read': {
      const value = await payments.readObservedSubscription(buyerId, fields['bindingId']!);
      return value === undefined ? { kind: 'rejected', code: 'ownership_mismatch' } : { kind: 'succeeded', value };
    }
    case '/v1/subscriptions/cancel':
      return payments.requestCancellation({ buyerId, bindingId: fields['bindingId']!, requestKey: fields['requestKey']!, timing: 'period_end' });
    case '/v1/subscriptions/payment-update':
      return payments.openPaymentUpdate({ buyerId, bindingId: fields['bindingId']!, requestKey: fields['requestKey']! });
    default:
      throw new PaymentTransportError(404, 'Unknown payment route');
  }
}

/** changePlan sends one buyer plan change with the billing this host chose, never one from the caller.
 * The SDK enforces the same rank rule and refuses the wrong billing with validation, so choosing it
 * here only keeps an upgrade from waiting for the renewal and a downgrade from being charged now.
 * A refusal from the billing choice is returned in the SDK's own rejected shape without a mutation,
 * and a scope without plan changes answers unsupported, as the SDK does for a missing capability.
 */
async function changePlan(fields: Record<string, string>, options: HttpOptions): Promise<unknown> {
  if (options.resolvePlanChangeBilling === undefined) return { kind: 'unsupported', capability: 'plan_change' };
  const command = { buyerId: fields['buyerId']!, bindingId: fields['bindingId']!, requestKey: fields['requestKey']!, offerId: fields['offerId']! };
  const billing = await options.resolvePlanChangeBilling(command.buyerId, command.bindingId, command.requestKey, command.offerId);
  if (billing !== 'prorated_now' && billing !== 'next_renewal') return { kind: 'rejected', code: billing };
  return options.payments.changePlan({ ...command, billing });
}

/** handlePaymentRequest authenticates private commands and admits provider events through durable SDK custody.
 * Scope headers must match the configured application, merchant and environment before parsing commands.
 * Browser authentication is not accepted here. Provider signature verification uses the raw bounded body,
 * and a custody error remains retryable without claiming that a payment or native grant succeeded.
 */
export async function handlePaymentRequest(request: Request, options: HttpOptions): Promise<Response> {
  const path = new URL(request.url).pathname;
  const headers = { 'x-payments-contract': contractVersion, 'cache-control': 'no-store' };
  if (request.method !== 'POST') return new Response(null, { status: 405, headers: { ...headers, allow: 'POST' } });
  const webhook = path === (options.webhookPath ?? '/webhooks/paddle');
  const fields = commandFields[path];
  if (!webhook && fields === undefined) return new Response(null, { status: 404, headers });
  if (!webhook) {
    if (!authenticated(request.headers.get('authorization'), options.serviceSecret)) {
      return new Response(null, { status: 401, headers });
    }
    if (request.headers.get('x-payments-contract') !== contractVersion ||
        request.headers.get('x-payments-application') !== options.scope.applicationId ||
        request.headers.get('x-payments-account') !== options.scope.paymentAccountId ||
        request.headers.get('x-payments-environment') !== options.scope.environment) {
      return new Response(null, { status: 409, headers });
    }
  }
  if (request.headers.get('content-type')?.split(';', 1)[0]?.trim().toLowerCase() !== 'application/json') {
    return new Response(null, { status: 415, headers });
  }
  try {
    const bytes = await readBoundedBody(request, webhook ? evidenceBodyLimit : commandBodyLimit);
    if (webhook) {
      const verified = await options.verifyWebhook(bytes, request.headers.get(options.signatureHeader ?? 'paddle-signature') ?? '');
      if (verified.kind !== 'succeeded') return new Response(null, { status: 401, headers });
      const admitted = await options.payments.ingestVerifiedInput(verified.value);
      // Persist the optional provider-read obligation before acknowledging custody.
      // A failed admission remains retryable; duplicate raw intake keeps its original
      // identity, and no provider read or financial effect runs in this HTTP handler.
      if (admitted.kind === 'succeeded') await options.scheduleWebhookReconciliation?.(verified.value);
      // Only durable SDK intake permits an ACK; native fulfillment remains a separate commit and independently retried delivery.
      return Response.json(admitted, { status: admitted.kind === 'succeeded' ? 200 : 503, headers });
    }
    let body: unknown;
    try {
      body = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes));
    } catch {
      throw new PaymentTransportError(400, 'Invalid payment JSON');
    }
    const command = commandRecord(body, fields!);
    if (path === '/v1/purchases') {
      const selected = await options.resolvePurchaseOffer(command['buyerId']!, command['offerId']!, command['requestKey']!);
      const expected: unknown = Reflect.get(body as object, 'expectedOffer');
      if (selected === undefined || expected === null || typeof expected !== 'object' ||
          canonicalJson(selected) !== canonicalJson(expected)) {
        return Response.json({ kind: 'rejected', code: 'catalog_mismatch' }, { headers });
      }
    }
    if (path === '/v1/subscriptions/change-plan') return Response.json(await changePlan(command, options), { headers });
    return Response.json(await executeCommand(path, command, options.payments), { headers });
  } catch (error) {
    const status = error instanceof PaymentTransportError ? error.status : 503;
    return new Response(null, { status, headers });
  }
}

/** nodeRequest translates a bounded Node stream into a Fetch request for the shared HTTP boundary.
 * The request deadline belongs to the listener. Bytes remain unchanged for Paddle verification, and
 * private commands have a smaller allocation bound before their JSON objects are decoded.
 */
async function nodeRequest(incoming: IncomingMessage, options: HttpOptions): Promise<Request> {
  const maximum = new URL(incoming.url ?? '/', 'http://localhost').pathname === (options.webhookPath ?? '/webhooks/paddle') ? evidenceBodyLimit : commandBodyLimit;
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of incoming) {
    const value = Buffer.from(chunk as Uint8Array);
    size += value.byteLength;
    if (size > maximum) throw new PaymentTransportError(413, 'Payment request is too large');
    chunks.push(value);
  }
  const headers = new Headers();
  for (const [key, value] of Object.entries(incoming.headers)) {
    if (value !== undefined) headers.set(key, Array.isArray(value) ? value.join(',') : value);
  }
  const method = incoming.method ?? 'GET';
  return new Request(`http://localhost${incoming.url ?? '/'}`, {
    method,
    headers,
    ...(['GET', 'HEAD'].includes(method) ? {} : { body: Buffer.concat(chunks) }),
  });
}

/** respond writes one safe HTTP result and never includes SDK exceptions or credentials in its body. */
async function respond(incoming: IncomingMessage, outgoing: ServerResponse, options: HttpOptions): Promise<void> {
  try {
    const response = await handlePaymentRequest(await nodeRequest(incoming, options), options);
    outgoing.writeHead(response.status, Object.fromEntries(response.headers));
    outgoing.end(Buffer.from(await response.arrayBuffer()));
  } catch (error) {
    outgoing.writeHead(error instanceof PaymentTransportError ? error.status : 503);
    outgoing.end();
  }
}

/** loopbackPeer accepts the IPv4 loopback range and IPv6 loopback, including the IPv4-mapped form. */
export function loopbackPeer(address: string | undefined): boolean {
  return address !== undefined && (address === '::1' || address.startsWith('127.') || address.startsWith('::ffff:127.'));
}

/** startHttpHost creates the payment listener and returns its owned ingress shutdown capability.
 * Closing stops new connections and waits for already accepted handlers. The composition must close
 * this listener before stopping SDK workers, and keep database pools open until physical drain ends.
 */
export async function startHttpHost(options: HttpOptions, additional: readonly HttpOptions[] = []) {
  const routes = [options, ...additional];
  const webhooks = routes.map((route) => route.webhookPath ?? '/webhooks/paddle');
  const scopes = routes.map((route) => JSON.stringify([route.scope.applicationId, route.scope.paymentAccountId, route.scope.environment]));
  if (routes.some((route) => !validSecret(route.serviceSecret)) || new Set(webhooks).size !== routes.length || new Set(scopes).size !== routes.length) {
    throw new TypeError('Invalid or ambiguous private payment route');
  }
  const server = createServer({ requestTimeout: 15_000, headersTimeout: 10_000 }, (incoming, outgoing) => {
    const path = new URL(incoming.url ?? '/', 'http://localhost').pathname;
    // A deployment can open the listener on every interface so a published port
    // reaches the provider webhook path. Private commands still come only from a
    // loopback peer, so another host or container cannot use them even with the bearer.
    if (!webhooks.some((webhook) => webhook === path) && !loopbackPeer(incoming.socket.remoteAddress)) {
      outgoing.writeHead(404, { 'x-payments-contract': contractVersion, 'cache-control': 'no-store' });
      outgoing.end();
      return;
    }
    const route = routes.find((candidate) => path === (candidate.webhookPath ?? '/webhooks/paddle')) ??
      routes.find((candidate) => incoming.headers['x-payments-application'] === candidate.scope.applicationId &&
        incoming.headers['x-payments-account'] === candidate.scope.paymentAccountId &&
        incoming.headers['x-payments-environment'] === candidate.scope.environment) ?? options;
    void respond(incoming, outgoing, route).catch(() => outgoing.destroy());
  });
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(options.port ?? 0, options.hostname ?? '127.0.0.1', resolve);
  });
  const address = server.address();
  if (address === null || typeof address === 'string') throw new Error('Expected payment TCP listener');
  let closing: Promise<void> | undefined;
  return {
    port: address.port,
    /** close joins concurrent shutdown callers while accepted requests finish using their borrowed SDK. */
    close(): Promise<void> {
      // Share physical shutdown so repeated signals cannot close dependencies while another accepted HTTP handler is still executing.
      closing ??= new Promise<void>((resolve, reject) => {
        server.close((error) => error === undefined ? resolve() : reject(error));
        server.closeIdleConnections();
      });
      return closing;
    },
  };
}
