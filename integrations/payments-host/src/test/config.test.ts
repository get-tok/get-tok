import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { manualProviderOptions, ProviderUnavailableError, readConfig } from '../main.js';
import type { ManualHostConfig } from '../main.js';
import { validateManualNamespace } from '../runtime.js';
import type { HostNamespace } from '../runtime.js';

// config.test.ts covers the deployment gate for the optional NOWPayments scope:
// it must stay sandbox only until the SDK has a qualified production provider,
// keep its own schemas and resolve its fee and collection policy before any
// provider or listener is built, either from the document or from GetTok's
// defaults when a field is left out.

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
  // An explicit fee payer and tolerance are kept as written, including an exact zero tolerance.
  assert.equal(config.manual?.feePaidByUser, false);
  assert.equal((await load({ ...recurring, manual: { ...manual, underpaymentToleranceBps: 0 } })).manual?.underpaymentToleranceBps, 0);
  // Omitted fields take GetTok's collection policy: the buyer pays the fees and a 1% shortfall is tolerated.
  const withoutPolicy: Record<string, unknown> = { ...manual };
  delete withoutPolicy['feePaidByUser'];
  const defaults = await load({ ...recurring, manual: withoutPolicy });
  assert.equal(defaults.manual?.feePaidByUser, true);
  assert.equal(defaults.manual?.underpaymentToleranceBps, 100);
  for (const broken of [
    { ...manual, scope: { ...manual.scope, environment: 'production' } },
    { ...manual, scope: { ...manual.scope, provider: 'paddle' } },
    { ...manual, scope: { ...manual.scope, applicationId: 'other' } },
    { ...manual, paymentSchema: recurring.paymentSchema },
    { ...manual, feePaidByUser: 'yes' },
    { ...manual, feePaidByUser: null },
    { ...manual, underpaymentToleranceBps: null },
    { ...manual, underpaymentToleranceBps: -1 },
    { ...manual, underpaymentToleranceBps: 1.5 },
    { ...manual, underpaymentToleranceBps: '50' },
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
  assert.deepEqual(config.offers.map((offer) => offer.planRank), [10, 20, 30, 40, 50]);
  // Plan changes stay closed unless the document opts in with a real boolean.
  assert.equal(config.planChanges, undefined);
  assert.equal((await load({ ...recurring, planChanges: true })).planChanges, true);
  await assert.rejects(load({ ...recurring, planChanges: 'true' }));
});

await test('the NOWPayments provider is built with the collection policy the host resolved', async () => {
  const { createNowPaymentsSandboxProvider } = await import('@agent-teams/payments-nowpayments');
  const withoutPolicy: Record<string, unknown> = { ...manual };
  delete withoutPolicy['feePaidByUser'];
  const defaults = (await load({ ...recurring, manual: withoutPolicy })).manual!;
  const options = manualProviderOptions(defaults, 'nowpayments-api-key-fixture', 'nowpayments-ipn-secret-fixture-0123456789');
  assert.equal(options.feePaidByUser, true);
  assert.equal(options.underpaymentToleranceBps, 100);
  assert.doesNotThrow(() => createNowPaymentsSandboxProvider(options));
  // The host reads any non-negative integer; the SDK factory refuses a tolerance above its 5% ceiling
  // before the provider exists, so serve fails at startup instead of accepting larger shortfalls.
  const tooLoose = (await load({ ...recurring, manual: { ...manual, underpaymentToleranceBps: 501 } })).manual!;
  assert.throws(() => createNowPaymentsSandboxProvider(manualProviderOptions(tooLoose, 'nowpayments-api-key-fixture', 'nowpayments-ipn-secret-fixture-0123456789')),
    /Invalid NOWPayments collection policy/u);
});

await test('a production NOWPayments scope is refused until the SDK ships a qualified production provider', async () => {
  // dist/test sits four levels below the repository root.
  const example = join(import.meta.dirname, '../../../../deploy/native-payments/nowpayments-production-v1.host-manual.example.json');
  const block = JSON.parse(await readFile(example, 'utf8')) as ManualHostConfig;
  const production = { ...recurring, scope: { ...recurring.scope, paymentAccountId: '285500', environment: 'production' } };
  // The example passes every other check, so only the missing provider stops serve and migrate.
  await assert.rejects(load({ ...production, manual: block }),
    (error: unknown) => error instanceof ProviderUnavailableError && /no qualified production NOWPayments provider/u.test(error.message));
  // A production block may not carry the sandbox simulation switch at all, even switched off.
  await assert.rejects(load({ ...production, manual: { ...block, simulatedSandboxCollection: false } }), TypeError);
  // Exercise the compiled entrypoint, not only its config reader. Neither command
  // receives database or provider credentials, so a later failure cannot pass
  // as the explicit production refusal. The child has no payment secrets.
  const directory = await mkdtemp(join(tmpdir(), 'payments-production-refusal-'));
  try {
    const path = join(directory, 'config.json');
    await writeFile(path, JSON.stringify({ ...production, manual: block }));
    for (const command of ['serve', 'migrate']) {
      const child = spawnSync(process.execPath, [join(import.meta.dirname, '../main.js'), command], {
        env: { GETTOK_PAYMENTS_ENABLE: 'true', GETTOK_PAYMENTS_CONFIG: path },
        encoding: 'utf8',
        timeout: 10_000,
      });
      assert.ifError(child.error);
      assert.equal(child.signal, null);
      assert.equal(child.status, 1, command);
      assert.equal(child.stdout, '', command);
      assert.match(child.stderr, /no qualified production NOWPayments provider/u, command);
      assert.match(child.stderr, /Payment host failed/u, command);
    }
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
  // The sandbox provider refuses the production scope as well, so it can never stand in for the missing one.
  const { createNowPaymentsSandboxProvider } = await import('@agent-teams/payments-nowpayments');
  assert.throws(() => createNowPaymentsSandboxProvider(manualProviderOptions(block, 'nowpayments-api-key-fixture', 'nowpayments-ipn-secret-fixture-0123456789')));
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
