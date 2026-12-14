/** validate.ts checks private wire responses before exposing typed results.
 * Transport limits constrain bytes; these checks constrain identities, amounts
 * and approved endpoints. Invalid observations remain unavailable data instead
 * of becoming fabricated zero usage, allowance, or authentication authority.
 */
/** record narrows one response object without admitting arrays or null. */
function record(value: unknown): value is Record<string, unknown> { return value !== null && typeof value === 'object' && !Array.isArray(value); }
/** text bounds protocol strings before callers use them as identities or labels. */
function text(value: unknown): value is string { return typeof value === 'string' && value.length > 0 && value.length <= 4096; }
/** opaque validates application identities without URL syntax or whitespace. */
function opaque(value: unknown): value is string { return typeof value === 'string' && /^[A-Za-z0-9_-]{16,128}$/.test(value); }
/** decimalID preserves identifiers beyond JavaScript's safe integer range. */
function decimalID(value: unknown): boolean { return typeof value === 'string' && /^[1-9][0-9]{0,18}$/.test(value); }
/** revision rejects fractional or unsafe mutation ordering values. */
function revision(value: unknown): boolean { return typeof value === 'number' && Number.isSafeInteger(value) && value > 0; }
/** timestamp requires UTC, including database fractional seconds. */
function timestamp(value: unknown): boolean { return typeof value === 'string' && /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z$/.test(value) && Number.isFinite(Date.parse(value)); }
/** nullableText preserves explicit absence instead of inventing a string. */
function nullableText(value: unknown): boolean { return value === null || text(value); }
/** amount preserves decimal semantics and rejects nonfinite wire values. */
function amount(value: unknown): boolean { return value === null || (typeof value === 'string' && /^(0|[1-9][0-9]{0,20})(?:\.[0-9]{1,12})?$/.test(value)); }
/** endpoint permits only the selected native inference gateway. */
function endpoint(value: unknown, origin: string): boolean { return value === `${origin}/v1`; }
/** connection validates approved authority returned on login and refresh. */
function connection(value: unknown): boolean {
 if (!record(value) || !Array.isArray(value.capabilities)) return false;
 const capabilities = value.capabilities;
 return value.contractVersion === 1 && decimalID(value.accountId) && opaque(value.grantId) && opaque(value.installationId) && revision(value.revision) && capabilities.length === 4 && ['subscription:read','models:read','usage:read','recipients:manage'].every(capability => capabilities.includes(capability));
}
/** window validates one constraint without summing overlapping windows. */
function window(value: unknown): boolean {
 if (!record(value) || !['paid_period','daily','weekly'].includes(String(value.kind)) || value.unit !== 'USD' || !timestamp(value.startsAt) || !timestamp(value.endsAt) || Date.parse(String(value.endsAt)) <= Date.parse(String(value.startsAt)) || typeof value.unlimited !== 'boolean' || !amount(value.used) || !amount(value.limit) || !amount(value.remaining)) return false;
 return value.unlimited ? value.limit === null && value.remaining === null : value.limit !== null;
}
/** validateNativeResponse rejects incompatible authority and resource data.
 * Paths originate in this package. Extra native aggregate fields remain inert.
 */
export function validateNativeResponse(value: Record<string, unknown>, path: string, method: string, origin: string): boolean {
 if (path === '/authorize') {
  if (!opaque(value.attemptId) || !timestamp(value.expiresAt) || !text(value.authorizationUrl)) return false;
  try { const target = new URL(value.authorizationUrl); return target.origin === origin && target.pathname === '/native/authorize' && !target.username && !target.password && !target.hash && target.searchParams.size === 1 && target.searchParams.get('request') === value.attemptId; } catch { return false; }
 }
 if (path === '/token') return value.contractVersion === 1 && opaque(value.accessToken) && opaque(value.refreshToken) && timestamp(value.expiresAt) && connection(value.connection);
 if (path === '/connection') return connection(value);
 if (path === '/status') {
  const subscription = value.subscription;
  if (subscription !== null && (!record(subscription) || !decimalID(subscription.id) || !decimalID(subscription.planId) || !text(subscription.planName) || !text(subscription.status) || !timestamp(subscription.startsAt) || !timestamp(subscription.endsAt) || !text(subscription.renewalStatus) || (subscription.cancellationEffectiveAt !== null && !timestamp(subscription.cancellationEffectiveAt)))) return false;
  if (!Array.isArray(value.windows) || value.windows.length > 3 || !value.windows.every(window) || new Set(value.windows.map(item => (item as Record<string,unknown>).kind)).size !== value.windows.length) return false;
  return value.contractVersion === 1 && timestamp(value.observedAt) && decimalID(value.accountId) && opaque(value.grantId) && value.fundingMode === 'subscription' && typeof value.available === 'boolean' && nullableText(value.reason) && ['current','partial'].includes(String(value.freshness));
 }
 if (path === '/models') return value.contractVersion === 1 && timestamp(value.observedAt) && Array.isArray(value.models) && value.models.length <= 10000 && value.models.every(model => record(model) && text(model.id) && text(model.displayName) && decimalID(model.groupId) && (model.groupName === undefined || text(model.groupName)) && decimalID(model.subscriptionId) && text(model.runtimeId) && text(model.protocol) && endpoint(model.endpoint,origin) && typeof model.available === 'boolean' && nullableText(model.reason));
 if (path.includes('/usage?')) return value.analyticsStatus === 'available' && value.timezone === 'UTC' && Array.isArray(value.model_stats) && value.model_stats.length <= 10000 && value.model_stats.every(stat => record(stat) && text(stat.model) && ['requests','input_tokens','output_tokens','cache_creation_tokens','cache_read_tokens','cost','actual_cost'].every(name => typeof stat[name] === 'number' && Number.isFinite(stat[name]) && stat[name] >= 0));
 if (path === '/revoke' || method === 'DELETE') return value.revoked === true && typeof value.cleanupPending === 'boolean';
 if (method === 'PUT' && path.startsWith('/recipients/')) return opaque(value.bindingId) && decimalID(value.keyId) && revision(value.revision) && typeof value.credential === 'string' && /^sk-gtkn-[A-Za-z0-9_-]{43}$/.test(value.credential) && endpoint(value.endpoint,origin) && decimalID(value.subscriptionId) && decimalID(value.groupId) && text(value.modelId) && text(value.runtimeId);
 return false;
}
