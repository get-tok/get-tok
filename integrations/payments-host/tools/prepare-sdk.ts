import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { copyFile, mkdir, readFile, writeFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';

// prepare-sdk.ts builds the three public Payments SDK archives and the private
// NOWPayments candidate from one reviewed immutable source revision. The host
// consumes public package exports only; the candidate remains sandbox-only.
// Source and artifact hashes remain available for independent review.

/** sdkRevision and packageNames identify the reviewed SDK source and exact host package boundary. */
const sdkRevision = '51e40658d6301d31ae27b0887df0bbb8e04c92b2';
const packageNames = ['core', 'paddle', 'postgres', 'nowpayments'] as const;

/** command invokes one native build tool with the supplied directory and environment, returning bounded standard output. It propagates process failures so an unsuccessful build cannot produce package archives. */
function command(executable: string, args: readonly string[], cwd: string, env: NodeJS.ProcessEnv = process.env): string {
  return execFileSync(executable, [...args], { cwd, env, encoding: 'utf8', maxBuffer: 4 * 1024 * 1024 });
}

/** prepareSdk verifies the supplied checkout is clean and pinned, installs and builds the SDK in its own package-manager context, and packs the reviewed public packages plus the private NOWPayments candidate.
 * It retains the exact archives and their hashes beside the host vendor kit so the installed consumer tests the same bytes; the candidate must remain private until external qualification.
 * The SDK repository remains authoritative for its compiler, lockfile and package contents, while GetTok only records and consumes those archives.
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
  // The outer host pnpm process exports its workspace root; explicit SDK directories and a clean environment keep its lockfile isolated.
  const sdkEnvironment = { ...process.env, INIT_CWD: sdk, PWD: sdk, npm_config_workspace_dir: sdk, NPM_CONFIG_WORKSPACE_DIR: sdk, npm_config_local_prefix: sdk, NPM_CONFIG_LOCAL_PREFIX: sdk };
  sdkEnvironment['npm_config_workspace_dir'] = sdk;
  sdkEnvironment['npm_config_local_prefix'] = sdk;
  sdkEnvironment['NPM_CONFIG_WORKSPACE_DIR'] = sdk;
  sdkEnvironment['NPM_CONFIG_LOCAL_PREFIX'] = sdk;
  delete sdkEnvironment['NPM_CONFIG_WORKSPACE_DIR'];
  delete sdkEnvironment['NPM_CONFIG_LOCAL_PREFIX'];
  command(process.execPath, [pnpm, '--dir', sdk, 'install', '--frozen-lockfile', '--ignore-scripts', '--network-concurrency=2', '--child-concurrency=1', ...(store === undefined ? [] : ['--store-dir', store])], sdk, sdkEnvironment);
  command(process.execPath, [pnpm, '--dir', sdk, 'build'], sdk, sdkEnvironment);
  const artifacts: Record<string, string> = {};
  for (const name of packageNames) {
    const packageDirectory = join(sdk, 'packages', `payments-${name}`);
    if (name === 'nowpayments') {
      // The candidate must remain private because its provider profile is not externally qualified yet.
      const candidate = JSON.parse(await readFile(join(packageDirectory, 'package.json'), 'utf8')) as { private?: boolean };
      if (candidate.private !== true) throw new Error('NOWPayments candidate must remain private until external qualification');
    }
command(process.execPath, [pnpm, '--dir', packageDirectory, 'pack', '--pack-destination', target], sdk, sdkEnvironment);
    const file = `agent-teams-payments-${name}-0.5.0.tgz`;
    artifacts[file] = createHash('sha256').update(await readFile(join(target, file))).digest('hex');
  }
  const patch = 'drizzle-orm@1.0.0-rc.5.patch';
  await copyFile(join(sdk, 'patches', patch), join(target, patch));
  artifacts[patch] = createHash('sha256').update(await readFile(join(target, patch))).digest('hex');
  await writeFile(join(target, 'source.json'), `${JSON.stringify({ repository: 'https://github.com/agent-teams-ai/payments-sdk', revision: sdkRevision, version: '0.5.0', node: process.version, compiler: '7.0.2', artifacts }, null, 2)}\n`);
}

await prepareSdk();
