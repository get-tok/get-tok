import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdtemp, mkdir, readFile, readdir, rename, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { basename, dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

// check-installed.ts packs the actual private service and installs that archive
// in a clean external consumer. SDK dependencies include the three public
// archives and the private NOWPayments candidate from the pinned host artifact.
// The consumer resolves public exports and strict declarations without source aliases.
// The kit must match its source contract and archive digests, with an explicit
// unpublished state for candidate bytes.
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

/** pnpm runs the package manager selected by the calling package script for the isolated consumer.
 * JavaScript entries retain this Node runtime, while native executables run directly with the same arguments and deadline.
 */
async function pnpm(args: string[], cwd: string): Promise<string> {
  const entry = process.env['npm_execpath'];
  if (entry === undefined) return command('pnpm', args, cwd);
  // Script distributions use JavaScript entry extensions. Native pnpm and executable shims provide
  // their own runtime, so passing those entry points to Node would parse binary data.
  const script = entry.endsWith('.js') || entry.endsWith('.cjs') || entry.endsWith('.mjs');
  return script ? command(process.execPath, [entry, ...args], cwd) : command(entry, args, cwd);
}

try {
  await mkdir(artifacts);
  await mkdir(consumer);
  await pnpm(['pack', '--pack-destination', artifacts], root);
  const archives = (await readdir(artifacts)).filter((name) => name.endsWith('.tgz'));
  assert.equal(archives.length, 1, 'Native pack must produce one host artifact');
  const archive = join(artifacts, archives[0]!);
  await command('tar', ['-xf', archive, '-C', artifacts], artifacts);
  // The packed host composes the sandbox-only NOWPayments provider at runtime, so the private candidate is a
  // runtime dependency on its pinned vendored archive. Its factory refuses production scope.
  const packedRoot = join(artifacts, 'package');
  const manifest = JSON.parse(await readFile(join(packedRoot, 'package.json'), 'utf8')) as {
    dependencies?: Record<string, string>;
    devDependencies?: Record<string, string>;
  };
  assert.equal(manifest.dependencies?.['@agent-teams/payments-nowpayments'],
    'file:vendor/agent-teams-payments-nowpayments-0.8.0.tgz',
    'The NOWPayments sandbox provider must resolve to the pinned vendored archive');
  assert.equal(manifest.devDependencies?.['@agent-teams/payments-nowpayments'], undefined,
    'The NOWPayments candidate must be declared once, as a runtime dependency');
  const vendor = join(packedRoot, 'vendor');
  const sdk = Object.fromEntries(['core', 'paddle', 'postgres', 'nowpayments'].map((name) => [
    `@agent-teams/payments-${name}`, `file:${join(vendor, `agent-teams-payments-${name}-0.8.0.tgz`)}`,
  ]));
  // The packed kit must identify its real source and archive bytes before the
  // external consumer installs it. An unpublished candidate cannot claim npm publication.
  const sdkSource = JSON.parse(await readFile(join(vendor, 'source.json'), 'utf8')) as Record<string, unknown>;
  const contract = JSON.parse(await readFile(join(packedRoot, 'contract.json'), 'utf8')) as Record<string, unknown>;
  const contractSource = contract['x-sdk-source'] as Record<string, unknown>;
  for (const field of ['repository', 'revision', 'version', 'kind', 'npmPublished']) {
    assert.equal(sdkSource[field], contractSource[field], `Packed source metadata differs at ${field}`);
  }
  assert.match(String(sdkSource['revision']), /^[0-9a-f]{40}$/u);
  assert.ok(['release_source', 'source_candidate'].includes(String(sdkSource['kind'])));
  assert.equal(sdkSource['npmPublished'], sdkSource['kind'] === 'release_source');
  const sourceArtifacts = sdkSource['artifacts'] as Record<string, string>;
  const delivered = [...Object.values(sdk).map((value) => basename(value.slice("file:".length))), 'drizzle-orm@1.0.0-rc.5.patch'];
  assert.deepEqual(Object.keys(sourceArtifacts).sort(), delivered.sort());
  for (const [file, expected] of Object.entries(sourceArtifacts)) {
    const actual = createHash('sha256').update(await readFile(join(vendor, file))).digest('hex');
    assert.equal(actual, expected, `Packed source digest differs for ${file}`);
  }
  // The external consumer installs the same four pinned archives as runtime dependencies, as the packed host does.
  await writeFile(join(consumer, 'package.json'), JSON.stringify({
    name: 'native-host-installed-consumer', private: true, type: 'module', packageManager: 'pnpm@11.25.0',
    dependencies: { '@get-tok/payments-host': `file:${archive}`, ...sdk },
    devDependencies: { typescript: '7.0.2', '@types/node': '24.13.3', '@types/pg': '8.20.0', undici: '7.30.1' },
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
