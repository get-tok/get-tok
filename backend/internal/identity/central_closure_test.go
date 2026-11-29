package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// central_closure_test.go checks the terminal participant contract at the local
// identity boundary. Unknown versions, invalid references and counters outside
// PostgreSQL's exact range must fail before a store can persist a closure fence.

// TestValidateCentralClosure checks lossless terminal counters and rejects
// malformed participant references. Validation must preserve the original
// operation tuple while refusing absent values, overflow and unknown versions.
func TestValidateCentralClosure(t *testing.T) {
	reference := CentralClosureReference{
		Account:               CentralAccountReference{AccountID: "account-one", AuthorityIncarnation: "authority-test"},
		ClosureRevision:       9_007_199_254_740_995,
		ParticipantGeneration: 9_223_372_036_854_775_807,
		ManifestVersion:       CentralClosureManifestVersion,
	}
	require.NoError(t, ValidateCentralClosure(reference))
	cases := []struct {
		name   string                         // rejected reference condition
		change func(*CentralClosureReference) // mutation producing invalid evidence
	}{
		{"missing account", func(value *CentralClosureReference) { value.Account.AccountID = "" }},
		{"oversized account", func(value *CentralClosureReference) { value.Account.AccountID = strings.Repeat("a", 1025) }},
		{"padded account", func(value *CentralClosureReference) { value.Account.AccountID = " account-one" }},
		{"missing incarnation", func(value *CentralClosureReference) { value.Account.AuthorityIncarnation = "" }},
		{"control in incarnation", func(value *CentralClosureReference) { value.Account.AuthorityIncarnation = "authority\n" }},
		{"missing revision", func(value *CentralClosureReference) { value.ClosureRevision = 0 }},
		{"overflow revision", func(value *CentralClosureReference) { value.ClosureRevision = 1 << 63 }},
		{"missing generation", func(value *CentralClosureReference) { value.ParticipantGeneration = 0 }},
		{"overflow generation", func(value *CentralClosureReference) { value.ParticipantGeneration = 1 << 63 }},
		{"missing version", func(value *CentralClosureReference) { value.ManifestVersion = 0 }},
		{"unknown version", func(value *CentralClosureReference) { value.ManifestVersion = 2 }},
	}
	for _, entry := range cases {
		t.Run(entry.name, func(t *testing.T) {
			invalid := reference
			entry.change(&invalid)
			require.ErrorIs(t, ValidateCentralClosure(invalid), ErrCentralEvidenceInvalid)
		})
	}
}
