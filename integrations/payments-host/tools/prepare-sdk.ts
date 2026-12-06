import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { copyFile, mkdir, readFile, writeFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';

// prepare-sdk.ts builds the three public Payments SDK archives from their
// reviewed immutable source revision. The host consumes these archives through
// ordinary package exports because this SDK version has no published registry
// release. Source and artifact hashes remain available for independent review.

/** sdkRevision, sdkVersion and packageNames identify the reviewed source, artifact version and exact runtime package boundary. */
const sdkRevision = '4feb9c5c9d8a43ba3837725f3491e5fc90a73b92';
const sdkVersion = '0.5.1';
const packageNames = ['core', 'paddle', 'postgres'] as const;

/** command invokes one native build tool without a shell and returns its bounded standard output. */
function command(executable: string, args: readonly string[], cwd: string): string {
  return execFileSync(executable, [...args], { cwd, encoding: 'utf8', maxBuffer: 4 * 1024 * 1024 });
}

/** prepareSdk verifies unchanged source before building and copying its public package artifacts.
 * The caller supplies a clean checkout at the reviewed revision. The SDK's own frozen install,
 * native compiler route and native pack commands remain the build authority; this script records
 * artifacts and their origin without importing private SDK implementation or rewriting package code.
 */
async function prepareSdk(): Promise<void> {
  const source = process.argv[2];
  const pnpm = process.env['npm_execpath'];
  if (source === undefined || pnpm === undefined || !pnpm.includes('pnpm')) throw new Error('Run pnpm sdk:prepare /path/to/clean/payments-sdk');
  const sdk = resolve(source);
  if (command('git', ['rev-parse', 'HEAD'], sdk).trim() !== sdkRevision || command('git', ['status', '--porcelain', '--untracked-files=no'], sdk).trim() !== '') {
    throw new Error('Payments SDK source does not match the clean reviewed revision');
  }
  const target = resolve(import.meta.dirname, '../vendor');
  await mkdir(target, { recursive: true });
  const store = process.env['GETTOK_PAYMENTS_PACKAGE_STORE'];
  command(process.execPath, [pnpm, 'install', '--frozen-lockfile', '--ignore-scripts', '--network-concurrency=2', '--child-concurrency=1', ...(store === undefined ? [] : ['--store-dir', store])], sdk);
  command(process.execPath, [pnpm, 'build'], sdk);
  const artifacts: Record<string, string> = {};
  for (const name of packageNames) {
    command(process.execPath, [pnpm, 'pack', '--pack-destination', target], join(sdk, 'packages', `payments-${name}`));
    const file = `agent-teams-payments-${name}-${sdkVersion}.tgz`;
    artifacts[file] = createHash('sha256').update(await readFile(join(target, file))).digest('hex');
  }
  const patch = 'drizzle-orm@1.0.0-rc.5.patch';
  await copyFile(join(sdk, 'patches', patch), join(target, patch));
  artifacts[patch] = createHash('sha256').update(await readFile(join(target, patch))).digest('hex');
  await writeFile(join(target, 'source.json'), `${JSON.stringify({ repository: 'https://github.com/agent-teams-ai/payments-sdk', revision: sdkRevision, version: sdkVersion, kind: 'unreleased_source_candidate', npmPublished: false, node: process.version, compiler: '7.0.2', artifacts }, null, 2)}\n`);
}

await prepareSdk();
