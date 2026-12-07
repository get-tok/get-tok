// index.ts exposes the private payment host's composition and qualification
// boundary to its deployment and installed consumers. The administration
// capability remains outside buyer HTTP routes, and native financial effects
// continue to belong to GetTok's separate evidence consumer.

export { startRuntime, migrateHost, openRecovery, RuntimeCloseError, RuntimeStartupError } from './runtime.js';
export type { RuntimeOptions, HostNamespace } from './runtime.js';
export { handlePaymentRequest, startHttpHost } from './http.js';
export type { HttpOptions, HttpPayments } from './http.js';
export { deliverEvidence, evidenceBytes, PaymentTransportError } from './transport.js';
export type { DeliveryTarget } from './transport.js';
