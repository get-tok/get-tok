import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { mkdtemp, mkdir, readFile, readdir, rename, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

// check-installed.ts packs the actual private service and installs that archive
// in a clean external consumer. SDK dependencies include the three public
// archives and the private NOWPayments candidate from the reviewed host artifact.
// The consumer resolves public exports and strict declarations without source aliases.
//
// Normal transport tests run against installed files. When the shared database
// launcher supplies the actual Go bridge binary, the installed service also
// executes durable SDK-to-native and independent owner restore qualification.
// Missing database prerequisites remain explicitly skipped integration evidence.

/** These native tool and artifact locations are independent of the external consumer's package resolution. */
const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const run = promisify(execFile);
const temporary = await mkdtemp(join(tmpdir(), 'gettok-host-installed-'));
const artifacts = join(temporary, 'artifacts');
const consumer = join(temporary, 'consumer');
await mkdir(join(root, '.artifacts'), { recursive: true });
const authorDirectory = await mkdtemp(join(root, '.artifacts', 'installed-'));
const hiddenBuild = join(authorDirectory, 'dist');
let buildHidden = false;

/** command runs a native tool with explicit arguments and retains failed qualification output.
 * Mutation commands execute only in this package or the new temporary consumer. Its deadline prevents
 * a broken install from indefinitely retaining the shared qualification database process tree.
 */
async function command(executable: string, args: string[], cwd: string, timeout = 240_000): Promise<string> {
  try {
    const result = await run(executable, args, { cwd, env: process.env, timeout, maxBuffer: 4*1024*1024 });
    if (result.stdout !== '') process.stdout.write(result.stdout);
    if (result.stderr !== '') process.stderr.write(result.stderr);
    return result.stdout;
  } catch (error) {
    if (error !== null && typeof error === 'object') {
      if ('stdout' in error) process.stderr.write(String(error.stdout));
      if ('stderr' in error) process.stderr.write(String(error.stderr));
    }
    throw error;
  }
}

/** pnpm preserves the currently invoked pinned native package manager for this consumer gate. */
async function pnpm(args: string[], cwd: string): Promise<string> {
  const entry = process.env['npm_execpath'];
  return entry === undefined ? command('pnpm', args, cwd) : command(process.execPath, [entry, ...args], cwd);
}

try {
  await mkdir(artifacts);
  await mkdir(consumer);
  await pnpm(['pack', '--pack-destination', artifacts], root);
  const archives = (await readdir(artifacts)).filter((name) => name.endsWith('.tgz'));
  assert.equal(archives.length, 1, 'Native pack must produce one host artifact');
  const archive = join(artifacts, archives[0]!);
  await command('tar', ['-xf', archive, '-C', artifacts], artifacts);
  // The packed host must not install an unqualified provider in production; only the isolated test consumer may install it for adapter checks.
  const packedRoot = join(artifacts, 'package');
  const manifest = JSON.parse(await readFile(join(packedRoot, 'package.json'), 'utf8')) as {
    dependencies?: Record<string, string>;
    devDependencies?: Record<string, string>;
  };
  assert.equal(manifest.dependencies?.['@agent-teams/payments-nowpayments'], undefined,
    'The unqualified NOWPayments candidate must not be a production dependency');
  assert.equal(manifest.devDependencies?.['@agent-teams/payments-nowpayments'],
    'file:vendor/agent-teams-payments-nowpayments-0.5.0.tgz',
    'The NOWPayments candidate remains available only to synthetic qualification tests');
  const vendor = join(packedRoot, 'vendor');
  const sdk = Object.fromEntries(['core', 'paddle', 'postgres', 'nowpayments'].map((name) => [
    `@agent-teams/payments-${name}`, `file:${join(vendor, `agent-teams-payments-${name}-0.5.0.tgz`)}`,
  ]));
  // The external consumer installs public packages as runtime dependencies and the private adapter only for its qualification source.
  const runtimeSdk = Object.fromEntries(['core', 'paddle', 'postgres'].map((name) => [
    `@agent-teams/payments-${name}`, sdk[`@agent-teams/payments-${name}`],
  ]));
  const qualificationSdk = { '@agent-teams/payments-nowpayments': sdk['@agent-teams/payments-nowpayments'] };
  await writeFile(join(consumer, 'package.json'), JSON.stringify({
    name: 'native-host-installed-consumer', private: true, type: 'module', packageManager: 'pnpm@11.25.0',
    dependencies: { '@get-tok/payments-host': `file:${archive}`, ...runtimeSdk },
    devDependencies: { ...qualificationSdk, typescript: '7.0.2', '@types/node': '24.13.3', '@types/pg': '8.20.0', undici: '7.30.1' },
  }, null, 2));
  await writeFile(join(consumer, 'pnpm-workspace.yaml'), 'engineStrict: true\nstrictPeerDependencies: true\n' +
    'overrides:\n' + Object.entries(sdk).map(([name, path]) => `  ${JSON.stringify(name)}: ${JSON.stringify(path)}\n`).join('') +
    `patchedDependencies:\n  drizzle-orm@1.0.0-rc.5: ${JSON.stringify(join(vendor, 'drizzle-orm@1.0.0-rc.5.patch'))}\n`);
  await writeFile(join(consumer, 'tsconfig.json'), JSON.stringify({ compilerOptions: {
    target: 'ES2024', module: 'NodeNext', moduleResolution: 'NodeNext', strict: true, skipLibCheck: false, noEmit: true, types: ['node'],
  }, include: ['consumer.mts'] }));
  await writeFile(join(consumer, 'consumer.mts'), `import assert from 'node:assert/strict';\n` +
    `import { startRuntime, openRecovery, migrateHost, handlePaymentRequest } from '@get-tok/payments-host';\n` +
    `import { createNowPaymentsProvider } from '@agent-teams/payments-nowpayments';\n` +
    `import type { RuntimeOptions, HostNamespace } from '@get-tok/payments-host';\n` +
    `const start: (options: RuntimeOptions) => ReturnType<typeof startRuntime> = startRuntime;\n` +
    `const recover: (namespace: HostNamespace) => ReturnType<typeof openRecovery> = openRecovery;\n` +
    `assert.equal(typeof start, 'function'); assert.equal(typeof recover, 'function');\n` +
    `assert.equal(typeof migrateHost, 'function'); assert.equal(typeof handlePaymentRequest, 'function');\n` +
    `assert.equal(typeof createNowPaymentsProvider, 'function');\n`);

  // Hiding the author build makes an accidental source dependency fail before
  // installed declaration resolution and real service behavior are qualified.
  await rename(join(root, 'dist'), hiddenBuild);
  buildHidden = true;
  const store = process.env['GETTOK_PNPM_STORE_DIR'];
  await pnpm(['install', '--ignore-scripts', '--no-frozen-lockfile', '--network-concurrency=2', '--child-concurrency=1',
    ...(store === undefined ? [] : ['--store-dir', store])], consumer);
  await pnpm(['exec', 'tsc', '--project', 'tsconfig.json'], consumer);
  await command(process.execPath, ['consumer.mts'], consumer);
  const installedTests = join(consumer, 'node_modules', '@get-tok', 'payments-host', 'dist', 'test');
  // The service's 300-second scenario includes the production retry schedule
  // and two complete-owner restores; retain a separate child cleanup margin.
  await command(process.execPath, ['--test', join(installedTests, 'transport.test.js'), join(installedTests, 'service.integration.test.js')], consumer, 330_000);
  process.stdout.write('Installed archive, public TS declarations and service consumers passed.\n');
} finally {
  // Restore generated output on every failure before removing only this new
  // consumer directory; author source and original public archives remain intact.
  if (buildHidden) await rename(hiddenBuild, join(root, 'dist'));
  await rm(authorDirectory, { recursive: true, force: true });
  await rm(temporary, { recursive: true, force: true });
}
