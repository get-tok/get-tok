export interface paths {
    "/api/v1/native/authorize": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["begin"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/native/connection": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["connection"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/native/models": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["models"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/native/recipients/{bindingId}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                bindingId: string;
            };
            cookie?: never;
        };
        get?: never;
        put: operations["ensureRecipient"];
        post?: never;
        delete: operations["revokeRecipient"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/native/recipients/{bindingId}/usage": {
        parameters: {
            query: {
                end_date: string;
                key_id?: string;
                start_date: string;
                timezone: string;
            };
            header?: never;
            path: {
                bindingId: string;
            };
            cookie?: never;
        };
        get: operations["usage"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/native/revoke": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["revoke"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/native/status": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["status"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/native/token": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["token"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
}
export type webhooks = Record<string, never>;
export interface components {
    schemas: {
        NativeAuthorizationResult: {
            /** @description opaque browser approval request */
            attemptId: string;
            /** @description same-origin browser approval URL */
            authorizationUrl: string;
            /** @description exclusive RFC3339 attempt deadline */
            expiresAt: string;
        };
        NativeAuthorizeInput: {
            /** @description canonical S256 verifier digest */
            codeChallenge: string;
            /** @description opaque local installation identifier */
            installationId: string;
            /** @description exact 127.0.0.1 callback URL */
            redirectUri: string;
            /** @description exact callback correlation value */
            state: string;
        };
        NativeAuthorizeRequest: {
            /** @constant */
            clientId: "agent-teams-desktop";
            /** @description canonical S256 verifier digest */
            codeChallenge: string;
            /** @description opaque local installation identifier */
            installationId: string;
            /** @description exact 127.0.0.1 callback URL */
            redirectUri: string;
            /** Format: uri */
            resource: string;
            /** @description exact callback correlation value */
            state: string;
        };
        NativeConnection: {
            /** @description decimal native account identifier */
            accountId: string;
            /** @description fixed approved application capabilities */
            capabilities: string[];
            /**
             * @description supported private protocol version
             * @constant
             */
            contractVersion: 1;
            /** @description opaque application grant identifier */
            grantId: string;
            /** @description opaque local installation identifier */
            installationId: string;
            /** @description committed grant mutation revision */
            revision: number;
        };
        NativeExchangeInput: {
            /** @description one-use browser authorization code */
            code: string;
            /** @description original native PKCE secret */
            codeVerifier: string;
            /** @description original exact callback URL */
            redirectUri: string;
        };
        NativeModel: {
            /** @description qualified currently selectable combination */
            available: boolean;
            /** @description configured model display name */
            displayName: string;
            /** @description canonical inference gateway base */
            endpoint: string;
            /** @description decimal permitted routing group */
            groupId: string;
            /** @description display name of the permitted routing group */
            groupName?: string;
            /** @description exact requestable model identifier */
            id: string;
            /** @description qualified inference wire protocol */
            protocol: string;
            /** @description unavailable explanation or null */
            reason: string | null;
            /** @description actual qualified execution runtime */
            runtimeId: string;
            /** @description decimal selected native subscription */
            subscriptionId: string;
        };
        NativeModels: {
            /**
             * @description supported private protocol version
             * @constant
             */
            contractVersion: 1;
            /** @description configured qualified runtime combinations */
            models: components["schemas"]["NativeModel"][];
            /** @description RFC3339 catalog observation timestamp */
            observedAt: string;
        };
        NativeRecipientInput: {
            /** @description previous binding revision or zero */
            expectedRevision: number;
            /** @description decimal selected routing group */
            groupId: string;
            /** @description exact permitted model identifier */
            modelId: string;
            /** @description durable original mutation identity */
            operationId: string;
            /** @description actual qualified execution runtime */
            runtimeId: string;
            /** @description decimal selected native subscription */
            subscriptionId: string;
        };
        NativeRecipientResult: {
            /** @description opaque Desktop recipient reference */
            bindingId: string;
            /** @description secret restricted to main custody */
            credential: string;
            /** @description canonical inference gateway base */
            endpoint: string;
            /** @description decimal permitted routing group */
            groupId: string;
            /** @description decimal native credential identifier */
            keyId: string;
            /** @description exact permitted model identifier */
            modelId: string;
            /** @description committed native binding revision */
            revision: number;
            /** @description actual selected execution runtime */
            runtimeId: string;
            /** @description decimal selected native grant */
            subscriptionId: string;
        };
        NativeRevocation: {
            /** @description native cleanup remains durably unfinished */
            cleanupPending: boolean;
            /**
             * @description affected authority already denies admission
             * @constant
             */
            revoked: true;
        };
        NativeRevokeInput: {
            /** @description exact observed binding revision */
            expectedRevision: number;
            /** @description retained client mutation identity */
            operationId: string;
        };
        NativeStatus: {
            /** @description decimal approved account identifier */
            accountId: string;
            /** @description authoritative current admission availability */
            available: boolean;
            /**
             * @description supported private protocol version
             * @constant
             */
            contractVersion: 1;
            /** @description explicit observation completeness */
            freshness: "current" | "partial";
            /**
             * @description selected subscription-only funding policy
             * @constant
             */
            fundingMode: "subscription";
            /** @description opaque application grant identifier */
            grantId: string;
            /** @description RFC3339 server observation timestamp */
            observedAt: string;
            /** @description unavailable funding reason or null */
            reason: string | null;
            /** @description null means no selected subscription */
            subscription: {
                /**
                 * Format: date-time
                 * @description Confirmed cancellation boundary from the original purchase; null when unobserved.
                 */
                cancellationEffectiveAt: string | null;
                /** @description exclusive paid period boundary */
                endsAt: string;
                /** @description decimal issued native subscription */
                id: string;
                /** @description decimal original plan identifier */
                planId: string;
                /** @description purchased plan display name */
                planName: string;
                /** @description observed renewal state or unknown */
                renewalStatus: string;
                /** @description inclusive paid period boundary */
                startsAt: string;
                /** @description native effective subscription status */
                status: string;
            } | null;
            /** @description overlapping named allowance constraints */
            windows: components["schemas"]["NativeWindow"][];
        };
        NativeTokenRequest: {
            /** @constant */
            clientId: "agent-teams-desktop";
            /** @description one-use browser authorization code */
            code: string;
            /** @description original native PKCE secret */
            codeVerifier: string;
            /** @constant */
            grantType: "authorization_code";
            /** @description original exact callback URL */
            redirectUri: string;
            /** Format: uri */
            resource: string;
        } | {
            /** @constant */
            clientId: "agent-teams-desktop";
            /** @constant */
            grantType: "refresh_token";
            refreshToken: string;
            /** Format: uri */
            resource: string;
        };
        NativeTokenResult: {
            /** @description short-lived application bearer credential */
            accessToken: string;
            /** @description sanitized approved account authority */
            connection: components["schemas"]["NativeConnection"];
            /**
             * @description supported private protocol version
             * @constant
             */
            contractVersion: 1;
            /** @description exclusive RFC3339 access deadline */
            expiresAt: string;
            /** @description single-use rotating refresh credential */
            refreshToken: string;
        };
        NativeUsage: {
            /**
             * @description unavailable analytics returns an error
             * @constant
             */
            analyticsStatus: "available";
            model_stats: {
                /** @description native customer-rated aggregate cost */
                actual_cost: number;
                /** @description confirmed cache creation aggregate */
                cache_creation_tokens: number;
                /** @description confirmed cache read aggregate */
                cache_read_tokens: number;
                /** @description native listed aggregate cost */
                cost: number;
                /** @description confirmed input token aggregate */
                input_tokens: number;
                /** @description observed gateway model identifier */
                model: string;
                /** @description confirmed output token aggregate */
                output_tokens: number;
                /** @description confirmed request aggregate count */
                requests: number;
            }[];
            /**
             * @description normalized daily observation time zone
             * @constant
             */
            timezone: "UTC";
        };
        NativeWindow: {
            /** @description exclusive RFC3339 window boundary */
            endsAt: string;
            /** @description authoritative named quota window */
            kind: "paid_period" | "daily" | "weekly";
            /** @description finite decimal limit or null */
            limit: string | null;
            /** @description finite decimal remainder or null */
            remaining: string | null;
            /** @description inclusive RFC3339 window boundary */
            startsAt: string;
            /** @description native billing display unit */
            unit: string;
            /** @description explicit absence of finite limit */
            unlimited: boolean;
            /** @description observed decimal usage or null */
            used: string | null;
        };
    };
    responses: never;
    parameters: never;
    requestBodies: never;
    headers: never;
    pathItems: never;
}
export type $defs = Record<string, never>;
export interface operations {
    begin: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["NativeAuthorizeRequest"];
            };
        };
        responses: {
            /** @description Committed owner result */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        /** @constant */
                        code: 0;
                        data: components["schemas"]["NativeAuthorizationResult"];
                        message: string;
                    };
                };
            };
            /** @description Typed owner failure */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        code: number;
                        message: string;
                        reason: string;
                    };
                };
            };
        };
    };
    connection: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Committed owner result */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        /** @constant */
                        code: 0;
                        data: components["schemas"]["NativeConnection"];
                        message: string;
                    };
                };
            };
            /** @description Typed owner failure */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        code: number;
                        message: string;
                        reason: string;
                    };
                };
            };
        };
    };
    models: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Committed owner result */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        /** @constant */
                        code: 0;
                        data: components["schemas"]["NativeModels"];
                        message: string;
                    };
                };
            };
            /** @description Typed owner failure */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        code: number;
                        message: string;
                        reason: string;
                    };
                };
            };
        };
    };
    ensureRecipient: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                bindingId: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["NativeRecipientInput"];
            };
        };
        responses: {
            /** @description Committed owner result */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        /** @constant */
                        code: 0;
                        data: components["schemas"]["NativeRecipientResult"];
                        message: string;
                    };
                };
            };
            /** @description Typed owner failure */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        code: number;
                        message: string;
                        reason: string;
                    };
                };
            };
        };
    };
    revokeRecipient: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                bindingId: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["NativeRevokeInput"];
            };
        };
        responses: {
            /** @description Committed owner result */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        /** @constant */
                        code: 0;
                        data: components["schemas"]["NativeRevocation"];
                        message: string;
                    };
                };
            };
            /** @description Typed owner failure */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        code: number;
                        message: string;
                        reason: string;
                    };
                };
            };
        };
    };
    usage: {
        parameters: {
            query: {
                end_date: string;
                key_id?: string;
                start_date: string;
                timezone: string;
            };
            header?: never;
            path: {
                bindingId: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Committed owner result */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        /** @constant */
                        code: 0;
                        data: components["schemas"]["NativeUsage"];
                        message: string;
                    };
                };
            };
            /** @description Typed owner failure */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        code: number;
                        message: string;
                        reason: string;
                    };
                };
            };
        };
    };
    revoke: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Committed owner result */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        /** @constant */
                        code: 0;
                        data: components["schemas"]["NativeRevocation"];
                        message: string;
                    };
                };
            };
            /** @description Typed owner failure */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        code: number;
                        message: string;
                        reason: string;
                    };
                };
            };
        };
    };
    status: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Committed owner result */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        /** @constant */
                        code: 0;
                        data: components["schemas"]["NativeStatus"];
                        message: string;
                    };
                };
            };
            /** @description Typed owner failure */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        code: number;
                        message: string;
                        reason: string;
                    };
                };
            };
        };
    };
    token: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["NativeTokenRequest"];
            };
        };
        responses: {
            /** @description Committed owner result */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        /** @constant */
                        code: 0;
                        data: components["schemas"]["NativeTokenResult"];
                        message: string;
                    };
                };
            };
            /** @description Typed owner failure */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        code: number;
                        message: string;
                        reason: string;
                    };
                };
            };
        };
    };
}
