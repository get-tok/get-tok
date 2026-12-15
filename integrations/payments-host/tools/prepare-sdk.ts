import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { copyFile, mkdir, readFile, writeFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';

// prepare-sdk.ts builds the three public Payments SDK archives and the private
// NOWPayments candidate from one pinned immutable source revision. The host
// consumes public package exports through local file dependencies. These archive
// bytes contain an unpublished fix even though their package versions still match
// the earlier release, so the manifest explicitly refuses an npm publication claim.
//
// The command checks the clean source identity before installing or building it,
// packs every host dependency from that same workspace, and hashes the delivered
// archives and preserved Drizzle patch. CI separately checks the regenerated host
// lockfile against those archives. Production switches remain under their existing
// configuration owners and are unaffected by preparing this candidate kit.

/** sdkRevision, sdkVersion and packageNames identify the pinned SDK source and exact host package boundary. */
const sdkRevision = '6d8fefc1fcbaffc6ed33d863ab0e5680d0aee72b';
const sdkVersion = '0.8.0';
const packageNames = ['core', 'paddle', 'postgres', 'nowpayments'] as const;

/** command invokes one native build tool with the supplied directory and environment, returning bounded standard output. It propagates process failures so an unsuccessful build cannot produce package archives. */
function command(executable: string, args: readonly string[], cwd: string, env: NodeJS.ProcessEnv = process.env): string {
  return execFileSync(executable, [...args], { cwd, env, encoding: 'utf8', maxBuffer: 4 * 1024 * 1024 });
}

/** prepareSdk validates the pinned clean SDK checkout, installs and builds its workspace, then packs the public packages and private NOWPayments candidate.
 * Every pnpm command runs from the SDK checkout or package directory, so workspace links and the frozen lockfile resolve there rather than in the enclosing GetTok workspace.
 * Each archive is hashed before the source manifest is written, and the candidate is rejected if its package metadata no longer marks it private.
 */
async function prepareSdk(): Promise<void> {
  const source = process.argv[2];
  const pnpm = process.env['PNPM_EXEC_PATH'] ?? process.env['npm_execpath'];
  if (source === undefined || pnpm === undefined || !pnpm.includes('pnpm')) throw new Error('Run pnpm sdk:prepare /path/to/clean/payments-sdk');
  const sdk = resolve(source);
  if (command('git', ['rev-parse', 'HEAD'], sdk).trim() !== sdkRevision || command('git', ['status', '--porcelain', '--untracked-files=all'], sdk).trim() !== '') {
    throw new Error('Payments SDK source does not match the clean pinned revision');
  }
  const target = resolve(import.meta.dirname, '../vendor');
  await mkdir(target, { recursive: true });
  const store = process.env['GETTOK_PAYMENTS_PACKAGE_STORE'];
  // Remove inherited pnpm workspace roots; cwd now selects the pinned SDK workspace and its lockfile.
  const sdkEnvironment: NodeJS.ProcessEnv = { ...process.env, INIT_CWD: sdk, PWD: sdk };
  for (const name of Object.keys(sdkEnvironment)) {
    if (/^(?:npm|pnpm)_config_(?:workspace_dir|local_prefix|prefix)$/iu.test(name)) delete sdkEnvironment[name];
  }
  console.info(`Installing Payments SDK workspace ${sdkRevision}`);
  command(process.execPath, [pnpm, 'install', '--frozen-lockfile', '--ignore-scripts', '--network-concurrency=2', '--child-concurrency=1', ...(store === undefined ? [] : ['--store-dir', store])], sdk, sdkEnvironment);
  console.info('Building the pinned Payments SDK workspace');
  command(process.execPath, [pnpm, 'build'], sdk, sdkEnvironment);
  const artifacts: Record<string, string> = {};
  for (const name of packageNames) {
    const packageDirectory = join(sdk, 'packages', `payments-${name}`);
    if (name === 'nowpayments') {
      // The candidate must remain private because its provider profile is not externally qualified yet.
      const candidate = JSON.parse(await readFile(join(packageDirectory, 'package.json'), 'utf8')) as { private?: boolean };
      if (candidate.private !== true) throw new Error('NOWPayments candidate must remain private until external qualification');
    }
    console.info(`Packing @agent-teams/payments-${name}`);
    command(process.execPath, [pnpm, 'pack', '--pack-destination', target], packageDirectory, sdkEnvironment);
    const file = `agent-teams-payments-${name}-${sdkVersion}.tgz`;
    artifacts[file] = createHash('sha256').update(await readFile(join(target, file))).digest('hex');
  }
  const patch = 'drizzle-orm@1.0.0-rc.5.patch';
  await copyFile(join(sdk, 'patches', patch), join(target, patch));
  artifacts[patch] = createHash('sha256').update(await readFile(join(target, patch))).digest('hex');
  await writeFile(join(target, 'source.json'), `${JSON.stringify({ repository: 'https://github.com/agent-teams-ai/payments-sdk', revision: sdkRevision, version: sdkVersion, kind: 'source_candidate', npmPublished: false, node: process.version, compiler: '7.0.2', artifacts }, null, 2)}\n`);
}

await prepareSdk();
