import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { BindingPlanChange, ChangePlan, OfferSnapshot, PaidPlanSource, PaymentScope, PlanChangeBilling } from '@agent-teams/payments-core';
import type { PaymentOperation } from '@agent-teams/payments-core/store';
import { handlePaymentRequest } from '../http.js';
import type { HttpOptions, HttpPayments } from '../http.js';
import { resolvePlanChangeBilling } from '../runtime.js';
import type { PlanChangeCommand } from '../runtime.js';

// plan-change.test.ts covers the host's part of a mid-period plan change: the
// billing it picks from catalog ranks, a retried request key that must repeat
// its first billing, and the private route that never takes billing from the
// caller. Provider dispatch, proration and evidence stay with the SDK suites.

/** These synthetic identities keep each case independent from deployment catalogs and the SDK store. */
const scope: PaymentScope = { applicationId: 'native-test', provider: 'paddle', paymentAccountId: 'merchant-test', environment: 'sandbox' };
const secret = 'native-test-service-secret-000000000000';
const at = '2027-01-15T00:00:00.000Z';
const period = { startsAt: '2027-01-01T00:00:00.000Z', endsAt: '2027-02-01T00:00:00.000Z' };

/** monthly builds one recurring offer snapshot whose optional rank orders it in the catalog. */
function monthly(offerId: string, planRank?: number): OfferSnapshot {
  return { applicationId: scope.applicationId, offerId, version: '1', policyVersion: 'q4a-1', profile: 'monthly', currency: 'USD',
    allowZeroTotal: false, lines: [{ providerPriceRef: `pri_${offerId}`, benefitSlotId: 'allowance', quantity: 1 }],
    ...(planRank === undefined ? {} : { planRank }) };
}

/** catalog keys the host offers by ID, the same shape the runtime builds from its configuration. */
function catalog(...offers: OfferSnapshot[]): ReadonlyMap<string, OfferSnapshot> {
  return new Map(offers.map((offer) => [offer.offerId, offer]));
}

/** change records one confirmed plan change of the binding during the January period. */
function change(billing: PlanChangeBilling, sourceOffer: OfferSnapshot, targetOffer: OfferSnapshot): BindingPlanChange {
  return { billing, sourceOffer, targetOffer, requestedAt: '2027-01-10T00:00:00.000Z', operationId: 'operation-earlier',
    providerSubscriptionRef: 'sub_fixture', period, confirmedVersion: 'version-2' };
}

/** retainedChange is the operation the SDK keeps for an earlier request under the same key. */
function retainedChange(billing: PlanChangeBilling): PaymentOperation {
  return { operationId: 'operation-first', kind: 'plan_change', buyerId: 'payer-a', requestKey: 'change-a', fingerprint: 'f'.repeat(64),
    subscriptionBindingId: 'binding-a', planChange: { billing, sourceOffer: monthly('basic'), targetOffer: monthly('pro'), requestedAt: at },
    revision: 2, state: 'succeeded', attempts: [], audits: [] };
}

/** resolve runs the resolver with one stored binding owned by payer-a and an optional retained request. */
async function resolve(binding: PaidPlanSource, offers: ReadonlyMap<string, OfferSnapshot>, offerId: string, retained?: PaymentOperation, when = at) {
  const command: PlanChangeCommand = { buyerId: 'payer-a', bindingId: 'binding-a', requestKey: 'change-a', offerId };
  return resolvePlanChangeBilling({
    findRequest: async (buyerId, requestKey) => buyerId === 'payer-a' && requestKey === 'change-a' ? retained : undefined,
    readBinding: async (buyerId, bindingId) => buyerId === 'payer-a' && bindingId === 'binding-a' ? binding : undefined,
  }, offers, command, when);
}

// A wrong direction would either charge a downgrade now or leave an upgrade unpaid until the renewal,
// so the host must pick billing from ranks exactly as the SDK judges it, including a plan bought before
// ranks existed, a retired plan and a downgrade whose period has already ended.
await test('the host picks plan change billing from catalog ranks against the plan paid for now', async () => {
  const basic = monthly('basic', 1), team = monthly('team', 1), pro = monthly('pro', 2);
  const offers = catalog(basic, team, pro);
  assert.equal(await resolve({ offer: basic }, offers, 'pro'), 'prorated_now');
  assert.equal(await resolve({ offer: pro }, offers, 'basic'), 'next_renewal');
  assert.equal(await resolve({ offer: basic }, offers, 'team'), 'next_renewal');
  // A snapshot bought before ranks existed takes its rank from the current catalog.
  assert.equal(await resolve({ offer: monthly('basic') }, offers, 'pro'), 'prorated_now');
  // A retired plan the catalog no longer has falls back to its own snapshot rank, or has none.
  assert.equal(await resolve({ offer: monthly('legacy', 0) }, offers, 'basic'), 'prorated_now');
  assert.equal(await resolve({ offer: monthly('legacy') }, offers, 'basic'), 'catalog_mismatch');
  assert.equal(await resolve({ offer: basic }, catalog(basic, monthly('pro')), 'pro'), 'catalog_mismatch');
  assert.equal(await resolve({ offer: basic }, offers, 'missing'), 'catalog_mismatch');
  // A confirmed downgrade from pro to basic leaves pro paid until its period ends, then basic.
  const downgraded: PaidPlanSource = { offer: pro, planChanges: [change('next_renewal', pro, basic)] };
  assert.equal(await resolve(downgraded, offers, 'pro'), 'next_renewal');
  assert.equal(await resolve(downgraded, offers, 'pro', undefined, '2027-02-01T00:00:00.000Z'), 'prorated_now');
});

// A retried request key must reach the SDK with its first billing, or the SDK answers conflict
// instead of the original result. A foreign binding is refused before any rank is read.
await test('a retried key repeats its first billing and a foreign binding is refused', async () => {
  const basic = monthly('basic', 1), pro = monthly('pro', 2);
  const offers = catalog(basic, pro);
  // After the upgrade applied, pro is paid, so a fresh choice would be next_renewal.
  const upgraded: PaidPlanSource = { offer: pro, planChanges: [change('prorated_now', basic, pro)] };
  assert.equal(await resolve(upgraded, offers, 'pro'), 'next_renewal');
  assert.equal(await resolve(upgraded, offers, 'pro', retainedChange('prorated_now')), 'prorated_now');
  assert.equal(await resolve(upgraded, offers, 'pro', { ...retainedChange('prorated_now'), kind: 'cancellation' }), 'conflict');
  const foreign = await resolvePlanChangeBilling({ findRequest: async () => undefined, readBinding: async () => undefined }, offers,
    { buyerId: 'payer-b', bindingId: 'binding-a', requestKey: 'change-b', offerId: 'pro' }, at);
  assert.equal(foreign, 'ownership_mismatch');
});

// The private route has an exact field list, so a caller cannot send its own billing. A refusal of the
// billing choice never reaches SDK admission, and a scope without the resolver answers unsupported.
await test('the change-plan route takes billing only from the host', async () => {
  const sent: ChangePlan[] = [];
  const payments: HttpPayments = {
    async startPurchase() { throw new Error('Unexpected purchase'); },
    async readOperation() { return undefined; },
    async readPurchase() { return undefined; },
    async readObservedSubscription() { return undefined; },
    async readSubscriptionSelection() { return undefined; },
    async requestCancellation() { throw new Error('Unexpected cancellation'); },
    async openPaymentUpdate() { throw new Error('Unexpected payment update'); },
    async changePlan(command) { sent.push(command); return { kind: 'succeeded', value: { billing: command.billing, providerPriceRef: 'pri_pro' } }; },
    async ingestVerifiedInput() { throw new Error('Unexpected webhook'); },
    async refreshPurchase() { throw new Error('Unexpected provider read'); },
  };
  const options: HttpOptions = { payments, scope, serviceSecret: secret, resolvePurchaseOffer: async () => undefined,
    verifyWebhook: () => ({ kind: 'rejected', code: 'validation' }),
    resolvePlanChangeBilling: async (_buyerId, _bindingId, _requestKey, offerId) => offerId === 'pro' ? 'prorated_now' : 'ownership_mismatch' };
  const headers = { authorization: `Bearer ${secret}`, 'content-type': 'application/json', 'x-payments-contract': '1',
    'x-payments-application': scope.applicationId, 'x-payments-account': scope.paymentAccountId, 'x-payments-environment': scope.environment };
  const command = { buyerId: 'payer-a', bindingId: 'binding-a', requestKey: 'change-a', offerId: 'pro' };
  const send = (body: unknown, route = options) => handlePaymentRequest(new Request('http://localhost/v1/subscriptions/change-plan',
    { method: 'POST', headers, body: JSON.stringify(body) }), route);
  assert.equal((await send({ ...command, billing: 'next_renewal' })).status, 400);
  assert.deepEqual(await (await send({ ...command, offerId: 'basic' })).json(), { kind: 'rejected', code: 'ownership_mismatch' });
  assert.equal(sent.length, 0);
  assert.deepEqual(await (await send(command)).json(), { kind: 'succeeded', value: { billing: 'prorated_now', providerPriceRef: 'pri_pro' } });
  assert.deepEqual(sent, [{ ...command, billing: 'prorated_now' }]);
  const { resolvePlanChangeBilling: _omitted, ...oneTime } = options;
  assert.deepEqual(await (await send(command, oneTime)).json(), { kind: 'unsupported', capability: 'plan_change' });
  assert.equal(sent.length, 1);
});
