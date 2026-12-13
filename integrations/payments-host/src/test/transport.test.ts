import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { createServer } from 'node:http';
import { networkInterfaces } from 'node:os';
import { test } from 'node:test';
import { digest } from '@agent-teams/payments-core';
import type { EvidenceMessage, OfferSnapshot, PaymentScope, VerifiedInput } from '@agent-teams/payments-core';
import { deliverEvidence, evidenceBytes, privateEndpoint } from '../transport.js';
import { handlePaymentRequest, loopbackPeer, startHttpHost } from '../http.js';
import type { HttpPayments } from '../http.js';

// transport.test.ts exercises actual loopback HTTP and the SDK's canonical
// evidence representation using synthetic identities. These focused checks
// cover service scope, catalog terms, exact receipt matching and detached
// correlation; durable native grant behavior belongs to the joined database suite.

/** These synthetic deployment identities make wrong-scope and wrong-term expectations independent from the command implementation. */
const scope: PaymentScope = { applicationId: 'native-test', provider: 'paddle', paymentAccountId: 'merchant-test', environment: 'sandbox' };
const secret = 'native-test-service-secret-000000000000';
const producerNamespace = 'native-test-producer';
const offer: OfferSnapshot = { applicationId: scope.applicationId, offerId: 'fixed-v1', version: '1', policyVersion: 'q4a-1', profile: 'monthly', currency: 'USD', allowZeroTotal: false, lines: [{ providerPriceRef: 'pri_fixture', benefitSlotId: 'allowance', quantity: 1 }] };

/** message creates a valid held SDK publication for independent raw-byte digest verification at the HTTP receiver. */
function message(): EvidenceMessage {
  const aggregate = { type: 'transaction', id: 'txn_fixture' } as const;
  const body = {
    envelopeVersion: 1 as const,
    schemaVersion: 1 as const,
    producerNamespace,
    scope,
    aggregate,
    revision: 1,
    messageId: digest([producerNamespace, scope, aggregate, 1]),
    kind: 'held' as const,
    reason: 'unresolved_binding',
    resolutionRef: 'synthetic-held-obligation',
  };
  return { ...body, bodyDigest: digest(body) };
}

/** headers supplies the private service credential and complete fixed financial namespace for a command. */
function headers(): Record<string, string> {
  return { authorization: `Bearer ${secret}`, 'content-type': 'application/json', 'x-payments-contract': '1',
    'x-payments-application': scope.applicationId, 'x-payments-account': scope.paymentAccountId, 'x-payments-environment': scope.environment };
}

// A receiver verifies raw SDK bytes and returns the exact retained receipt identity.
// The callback preserves detached order correlation without translating monetary strings or implementing a second canonical JSON rule.
await test('native callback preserves SDK digest and detached purchase identity', async () => {
  const evidence = message();
  let received = false;
  const server = createServer(async (request, response) => {
    const chunks: Uint8Array[] = [];
    for await (const chunk of request) chunks.push(Buffer.from(chunk));
    const raw = Buffer.concat(chunks);
    assert.equal(request.headers['authorization'], `Bearer ${secret}`);
    assert.equal(createHash('sha256').update(raw).digest('hex'), evidence.bodyDigest);
    assert.equal(request.headers['x-payments-body-digest'], evidence.bodyDigest);
    assert.equal(Buffer.from(String(request.headers['x-gettok-purchase-key']), 'base64url').toString(), 'order-quoted-λ');
    assert.equal(JSON.parse(raw.toString()).bodyDigest, undefined);
    received = true;
    response.writeHead(200, { 'content-type': 'application/json', 'x-payments-contract': '1' });
    response.end(JSON.stringify({ messageId: evidence.messageId, bodyDigest: evidence.bodyDigest }));
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  assert.ok(address !== null && typeof address !== 'string');
  try {
    const receipt = await deliverEvidence(evidence, { url: `http://127.0.0.1:${address.port}/internal/payments/evidence`, secret, scope, producerNamespace, purchaseKey: 'order-quoted-λ' });
    assert.deepEqual(receipt, { messageId: evidence.messageId, bodyDigest: evidence.bodyDigest });
    assert.equal(received, true);
  } finally {
    // Join the disposable listener before another fixture can reuse its process resources or network transport state.
    await new Promise<void>((resolve, reject) => server.close((error) => error ? reject(error) : resolve()));
  }
});

// HTTP success with another message's receipt does not prove native commit for this delivery.
// A mismatched receipt or SDK digest must reject the callback and preserve the original pending delivery identity.
await test('callback rejects mismatched receipt and malformed SDK digest', async () => {
  const evidence = message();
  const server = createServer((_request, response) => {
    response.setHeader('x-payments-contract', '1');
    response.end(JSON.stringify({ messageId: 'another-message', bodyDigest: evidence.bodyDigest }));
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address();
  assert.ok(address !== null && typeof address !== 'string');
  const target = { url: `http://127.0.0.1:${address.port}`, secret, scope, producerNamespace };
  try {
    await assert.rejects(deliverEvidence(evidence, target), /identity mismatch/u);
    assert.throws(() => evidenceBytes({ ...evidence, bodyDigest: '0'.repeat(64) }, target), /digest mismatch/u);
    assert.throws(() => privateEndpoint('http://example.com/private'), /HTTPS/u);
    assert.throws(() => privateEndpoint('https://example.com/private?secret=value'), /HTTPS/u);
  } finally {
    await new Promise<void>((resolve, reject) => server.close((error) => error ? reject(error) : resolve()));
  }
});

// Wrong credentials, namespace, extra fields and changed commercial terms never reach SDK mutation admission.
// A valid request preserves the original stable key, and an unauthorized buyer cannot read an operation by identifier alone.
await test('private HTTP rejects scope, shape and changed terms before SDK roles', async () => {
  const commands: unknown[] = [];
  const refreshes: unknown[] = [];
  const payments: HttpPayments = {
    async startPurchase(command) { commands.push(command); return { kind: 'pending', operationId: 'retained-operation' }; },
    async readOperation() { return undefined; },
    async readPurchase() { return undefined; },
    async readObservedSubscription() { return undefined; },
    async readSubscriptionSelection() { return undefined; },
    async requestCancellation() { return { kind: 'succeeded', value: { kind: 'scheduled', effectiveAt: '2027-01-01T00:00:00Z' } }; },
    async openPaymentUpdate() { return { kind: 'unsupported', capability: 'payment_update' }; },
    async changePlan() { throw new Error('Unexpected plan change'); },
    async ingestVerifiedInput() { throw new Error('Unexpected webhook'); },
    async refreshPurchase(buyerId, intentId) { refreshes.push({ buyerId, intentId }); return { kind: 'succeeded', value: 1 }; },
  };
  const host = await startHttpHost({ payments, scope, serviceSecret: secret, resolvePurchaseOffer: async () => offer, verifyWebhook: async () => ({ kind: 'rejected', code: 'validation' }) });
  const base = `http://127.0.0.1:${host.port}`;
  const command = { buyerId: 'payer-a', offerId: 'fixed-v1', requestKey: 'order-a', expectedOffer: offer };
  const body = JSON.stringify(command);
  try {
    assert.equal((await fetch(`${base}/v1/purchases`, { method: 'POST', headers: { ...headers(), authorization: 'Bearer wrong' }, body })).status, 401);
    assert.equal((await fetch(`${base}/v1/purchases`, { method: 'POST', headers: { ...headers(), 'x-payments-environment': 'production' }, body })).status, 409);
    assert.equal((await fetch(`${base}/v1/purchases`, { method: 'POST', headers: headers(), body: JSON.stringify({ ...command, price: '0' }) })).status, 400);
    const mismatch = await fetch(`${base}/v1/purchases`, { method: 'POST', headers: headers(), body: JSON.stringify({ ...command, expectedOffer: { ...offer, version: '2' } }) });
    assert.deepEqual(await mismatch.json(), { kind: 'rejected', code: 'catalog_mismatch' });
    assert.equal(commands.length, 0);
    const result = await fetch(`${base}/v1/purchases`, { method: 'POST', headers: headers(), body });
    assert.deepEqual(await result.json(), { kind: 'pending', operationId: 'retained-operation' });
    assert.deepEqual(commands, [{ buyerId: 'payer-a', offerId: 'fixed-v1', requestKey: 'order-a' }]);
    const foreign = await fetch(`${base}/v1/operations/read`, { method: 'POST', headers: headers(), body: JSON.stringify({ buyerId: 'payer-b', operationId: 'retained-operation' }) });
    assert.deepEqual(await foreign.json(), { kind: 'rejected', code: 'ownership_mismatch' });
    assert.equal((await fetch(`${base}/v1/recovery`, { method: 'POST', headers: headers(), body: '{}' })).status, 404);
    // A lost provider notification is recovered only through the buyer's own purchase reads.
    const refreshBody = JSON.stringify({ buyerId: 'payer-a', intentId: 'intent-a' });
    assert.equal((await fetch(`${base}/v1/purchases/refresh`, { method: 'POST', headers: { ...headers(), authorization: 'Bearer wrong' }, body: refreshBody })).status, 401);
    assert.equal((await fetch(`${base}/v1/purchases/refresh`, { method: 'POST', headers: headers(), body: JSON.stringify({ buyerId: 'payer-a' }) })).status, 400);
    assert.equal(refreshes.length, 0);
    const refreshed = await fetch(`${base}/v1/purchases/refresh`, { method: 'POST', headers: headers(), body: refreshBody });
    assert.deepEqual(await refreshed.json(), { kind: 'succeeded', value: 1 });
    assert.deepEqual(refreshes, [{ buyerId: 'payer-a', intentId: 'intent-a' }]);
  } finally {
    await host.close();
  }
});

// Commands are admitted for the IPv4 loopback range and IPv6 loopback, including the
// IPv4-mapped form Node reports on a dual-stack listener, and for no other peer.
await test('loopback peers cover IPv4, IPv6 and mapped forms only', () => {
  for (const address of ['127.0.0.1', '127.8.9.10', '::1', '::ffff:127.0.0.1']) assert.equal(loopbackPeer(address), true, address);
  for (const address of [undefined, '', '10.0.0.1', '::ffff:10.0.0.1', '::2', '0.0.0.0', '::']) assert.equal(loopbackPeer(address), false, String(address));
});

// A listener opened on every interface, as the shared-namespace deployment does for
// its published webhook port, still serves commands only to a loopback peer. Another
// peer reaches the webhook path, while a command with a valid bearer gets 404.
await test('private commands require a loopback peer on an all-interface listener', async (t) => {
  const peer = Object.values(networkInterfaces()).flat().find((address) => address?.family === 'IPv4' && !address.internal)?.address;
  if (peer === undefined) {
    t.skip('no non-loopback IPv4 interface');
    return;
  }
  const commands: unknown[] = [];
  const payments = {
    async startPurchase(command: unknown) { commands.push(command); return { kind: 'pending', operationId: 'retained-operation' }; },
  } as unknown as HttpPayments;
  let verified = 0;
  const host = await startHttpHost({ payments, scope, serviceSecret: secret, resolvePurchaseOffer: async () => offer, verifyWebhook: async () => { verified += 1; return { kind: 'rejected', code: 'validation' }; }, hostname: '0.0.0.0' });
  const body = JSON.stringify({ buyerId: 'payer-a', offerId: 'fixed-v1', requestKey: 'order-a', expectedOffer: offer });
  try {
    assert.equal((await fetch(`http://${peer}:${host.port}/v1/purchases`, { method: 'POST', headers: headers(), body })).status, 404);
    assert.equal(commands.length, 0);
    assert.equal((await fetch(`http://${peer}:${host.port}/webhooks/paddle`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: '{}' })).status, 401);
    assert.equal(verified, 1);
    const local = await fetch(`http://127.0.0.1:${host.port}/v1/purchases`, { method: 'POST', headers: headers(), body });
    assert.deepEqual(await local.json(), { kind: 'pending', operationId: 'retained-operation' });
    assert.equal(commands.length, 1);
  } finally {
    await host.close();
  }
});

// A failed scan admission must not ACK an otherwise durable raw webhook. The
// provider can repeat the same input safely, and rejected custody never gains
// reconciliation authority. This fixture observes ordering without provider IO.
await test('webhook ACK follows raw custody and durable reconciliation admission', async () => {
  const phases: string[] = [];
  const source = { kind: 'verified_webhook' as const, receiptId: 'synthetic-raw',
    representationDigest: '0'.repeat(64), decoderVersion: '2', apiProfile: 'paddle-api/1' };
  const input: VerifiedInput = { scope, inputId: 'synthetic-input', source,
    observation: { kind: 'unsupported', reason: 'synthetic-transport', source }, retainedRepresentation: null };
  let rejectCustody = false;
  let rejectScan = true;
  const payments: HttpPayments = {
    async startPurchase() { throw new Error('Unexpected mutation'); },
    async readOperation() { return undefined; },
    async readPurchase() { return undefined; },
    async readObservedSubscription() { return undefined; },
    async readSubscriptionSelection() { return undefined; },
    async requestCancellation() { throw new Error('Unexpected mutation'); },
    async openPaymentUpdate() { throw new Error('Unexpected mutation'); },
    async changePlan() { throw new Error('Unexpected mutation'); },
    async ingestVerifiedInput(value) {
      assert.equal(value, input);
      phases.push('custody');
      return rejectCustody ? { kind: 'rejected', code: 'unavailable' } : { kind: 'succeeded', value: undefined };
    },
    async refreshPurchase() { throw new Error('Unexpected provider read'); },
  };
  const options = { payments, scope, serviceSecret: secret, resolvePurchaseOffer: async () => offer,
    async verifyWebhook() { phases.push('verify'); return { kind: 'succeeded' as const, value: input }; },
    async scheduleWebhookReconciliation(value: VerifiedInput) {
      assert.equal(value, input);
      phases.push('scan');
      if (rejectScan) throw new Error('Synthetic scan admission failure');
    },
  };
  const request = () => new Request('http://localhost/webhooks/paddle', {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: '{}',
  });
  assert.equal((await handlePaymentRequest(request(), options)).status, 503);
  assert.deepEqual(phases.splice(0), ['verify', 'custody', 'scan']);
  rejectScan = false;
  assert.equal((await handlePaymentRequest(request(), options)).status, 200);
  assert.deepEqual(phases.splice(0), ['verify', 'custody', 'scan']);
  rejectCustody = true;
  assert.equal((await handlePaymentRequest(request(), options)).status, 503);
  assert.deepEqual(phases, ['verify', 'custody']);
});
