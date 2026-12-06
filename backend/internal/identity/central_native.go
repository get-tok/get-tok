package identity

import (
	"context"
	"encoding/hex"
)

// central_native.go reuses the existing central session owner for delegated
// application authority. A native grant retains only the digest of the precise
// browser session that approved it. That reference is never a browser credential
// and is not returned to Desktop. Every delegated operation obtains a fresh
// authoritative account observation before evaluating the original immutable
// proof. A rotating native token cannot change the proof's age or expiration.
//
// Resource reads and inference require ordinary central access. Preparing or
// recovering a recipient requires sensitive access again, including idempotent
// replay. The existing configured continuity policy remains decisive: an
// ordinary provider login cannot acquire the stronger capability by approving
// a native application. A newly qualified owner policy therefore works through
// this same seam without a separate native identity policy or account registry.

// CheckNativeSession evaluates a private retained session for its exact owner.
// Callers already authenticated a native grant or an existing browser session;
// this method never treats its digest as a public login credential. Missing
// configuration and invalid references fail closed before an authority read.
// The ordinary session owner publishes current account evidence and preserves
// local logout, then its existing policy evaluates the requested access class.
// Neither a status refresh nor a native refresh changes original human proof.
func (f *CentralFlow) CheckNativeSession(ctx context.Context, userID int64, digest string, access CentralAccessClass) error {
	decoded, err := hex.DecodeString(digest)
	if f == nil || f.Store == nil || f.Authority == nil || userID <= 0 || err != nil || len(decoded) != 32 || hex.EncodeToString(decoded) != digest {
		return ErrCentralProofRequired
	}
	verified, err := f.authenticateSessionDigest(ctx, digest)
	if err != nil {
		return err
	}
	if verified.User.ID != userID || verified.Session.LocalUserID != userID || verified.Session.Digest != digest {
		return ErrCentralEvidenceInvalid
	}
	return AuthorizeCentralSession(f.Options.Policy, verified.Session, verified.Status, verified.RequestStartedAt, f.now(), access)
}
