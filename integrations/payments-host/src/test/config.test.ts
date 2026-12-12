import assert from 'node:assert/strict';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { readConfig } from '../main.js';
import { validateManualNamespace } from '../runtime.js';
import type { HostNamespace } from '../runtime.js';

// config.test.ts covers the deployment gate for the optional NOWPayments scope:
// it must stay sandbox only, keep its own schemas and state its fee and
// collection policy explicitly before any provider or listener is built.

const recurring = {
  scope: { applicationId: 'gettok', provider: 'paddle', paymentAccountId: 'merchant-test', environment: 'sandbox' },
  producerNamespace: 'gettok-paddle-test', consumerId: 'gettok-native', paymentSchema: 'paddle_payments', jobSchema: 'paddle_jobs',
  callbackUrl: 'http://127.0.0.1:18080/internal/payments/evidence', webhookEndpointId: 'paddle-endpoint',
  offers: [{ applicationId: 'gettok', offerId: 'monthly-v1', version: '1', policyVersion: 'p1', profile: 'monthly', currency: 'USD', allowZeroTotal: false,
    lines: [{ providerPriceRef: 'pri_fixture', benefitSlotId: 'allowance', quantity: 1 }] }],
};
const manual = {
  scope: { applicationId: 'gettok', provider: 'nowpayments', paymentAccountId: 'nowpayments-sandbox', environment: 'sandbox' },
  producerNamespace: 'gettok-nowpayments-test', consumerId: 'gettok-native-manual', paymentSchema: 'manual_payments', jobSchema: 'manual_jobs',
  callbackUrl: 'http://127.0.0.1:18080/internal/payments/evidence/nowpayments', webhookEndpointId: 'nowpayments-ipn',
  ipnCallbackUrl: 'https://payments.example.test/webhooks/nowpayments', feePaidByUser: false, simulatedSandboxCollection: true,
  offers: [{ applicationId: 'gettok', offerId: 'crypto-month-v1', version: '1', policyVersion: 'p1', profile: 'one_time', currency: 'USD', allowZeroTotal: false,
    lines: [], fixedQuote: { quoteId: 'crypto-month-quote', benefitSlotId: 'allowance', amount: { currency: 'USD', minorUnits: '2000' } } }],
};

/** load writes one candidate deployment document and parses it with the production reader. */
async function load(value: unknown) {
  const directory = await mkdtemp(join(tmpdir(), 'payments-config-'));
  try {
    const path = join(directory, 'config.json');
    await writeFile(path, JSON.stringify(value));
    return await readConfig(path);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
}

await test('NOWPayments manual scope is admitted only as an explicit separate sandbox scope', async () => {
  assert.equal((await load(recurring)).manual, undefined);
  const config = await load({ ...recurring, manual });
  assert.equal(config.manual?.scope.provider, 'nowpayments');
  assert.equal(config.manual?.simulatedSandboxCollection, true);
  for (const broken of [
    { ...manual, scope: { ...manual.scope, environment: 'production' } },
    { ...manual, scope: { ...manual.scope, provider: 'paddle' } },
    { ...manual, scope: { ...manual.scope, applicationId: 'other' } },
    { ...manual, paymentSchema: recurring.paymentSchema },
    { ...manual, feePaidByUser: undefined },
    { ...manual, simulatedSandboxCollection: 'yes' },
    { ...manual, offers: recurring.offers },
    { ...manual, offers: [{ ...manual.offers[0], fixedQuote: { ...manual.offers[0]!.fixedQuote, amount: { currency: 'USD', minorUnits: '0' } } }] },
    { ...manual, callbackUrl: 'http://203.0.113.10/internal/payments/evidence/nowpayments' },
  ]) {
    await assert.rejects(load({ ...recurring, manual: broken }));
  }
});

await test('the live Paddle merchant example parses as a production recurring configuration', async () => {
  // dist/test sits four levels below the repository root.
  const example = join(import.meta.dirname, '../../../../deploy/native-payments/paddle-production-285500-v1.host-config.example.json');
  const config = await readConfig(example);
  assert.deepEqual(config.scope, { applicationId: 'gettok', provider: 'paddle', paymentAccountId: '285500', environment: 'production' });
  assert.equal(config.manual, undefined);
  assert.deepEqual(config.offers.map((offer) => offer.lines[0]?.providerPriceRef), [
    'pri_01m9knmc41ty0bxp01axxa4fjc', 'pri_01m9knp6xx4k3vmw7eb3ks8dvb', 'pri_01m9knqgnem8nedbtq771vad8f',
    'pri_01m9knrntphe0aec2gdsk67hmk', 'pri_01m9knsw2enq6ywjctcth5t2dx',
  ]);
});

await test('migration refuses a manual scope that shares custody with the primary scope', async () => {
  const config = await load({ ...recurring, manual });
  const database = {} as HostNamespace['database'];
  const namespace = (owner: Pick<HostNamespace, 'paymentSchema' | 'jobSchema' | 'scope' | 'producerNamespace' | 'consumerId'>): HostNamespace => ({
    database, paymentSchema: owner.paymentSchema, jobSchema: owner.jobSchema, scope: owner.scope,
    producerNamespace: owner.producerNamespace, consumerId: owner.consumerId, onError() {},
  });
  const primary = namespace(config);
  const separate = namespace(config.manual!);
  assert.doesNotThrow(() => validateManualNamespace(primary, separate));
  for (const shared of [
    { ...separate, producerNamespace: primary.producerNamespace },
    { ...separate, scope: { ...separate.scope, paymentAccountId: primary.scope.paymentAccountId } },
    { ...separate, database: {} as HostNamespace['database'] },
  ]) {
    assert.throws(() => validateManualNamespace(primary, shared), /manual payment namespace/u);
  }
  assert.throws(() => validateManualNamespace({ ...primary, scope: { ...primary.scope, environment: 'production' } }, separate), /manual payment namespace/u);
});
