package sharedbilling

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
)

// StableUsageEventID derives a deterministic provider event identity from
// immutable billing dimensions. The same execution retried by another worker
// produces the same ID; different products/accounts/resources do not collide
// merely because they share a request ID.
func StableUsageEventID(accountID, productID, requestID, eventName, resourceID string) (string, error) {
	parts := []string{accountID, productID, requestID, eventName, resourceID}
	for _, part := range parts {
		if strings.TrimSpace(part) == "" ||
			part != strings.TrimSpace(part) ||
			strings.ContainsRune(part, '\x00') {
			return "", errors.New("sharedbilling: account, product, request, event name and resource IDs must be nonempty canonical identifiers")
		}
	}
	h := sha256.New()
	_, _ = h.Write([]byte("gettok-shared-billing-usage"))
	var version [8]byte
	binary.BigEndian.PutUint64(version[:], uint64(UsageEventSchemaVersion))
	_, _ = h.Write(version[:])
	var length [8]byte
	for _, part := range parts {
		binary.BigEndian.PutUint64(length[:], uint64(len(part)))
		_, _ = h.Write(length[:])
		_, _ = h.Write([]byte(part))
	}
	return "evt_" + base64.RawURLEncoding.EncodeToString(h.Sum(nil)), nil
}
