package payment

import (
	"bytes"
	"crypto/sha256"
	"math/big"
	"regexp"
	"strings"
)

// native_transfer.go validates direct-transfer checkout instructions for the
// one-time manual profile. A transfer instruction is never a paid fact: it is
// only what the buyer is asked to send. Each manual scope selects one policy.
// The synthetic policy keeps fixture deployments on non-payable destinations;
// the sandbox policy admits a real provider-issued TRON address so a provider
// sandbox checkout can be completed end to end.
//
// The production policy accepts the same address format, so the policy itself
// carries the environment boundary: AdmitsScope binds each payable policy to its
// own environment, and the production NOWPayments scope admits nothing else.
// A store built for that scope therefore cannot fall back to fixture or sandbox
// destinations, and a sandbox store can never hold a production policy.

const (
	// NativeTransferSynthetic admits only non-payable fixture destinations.
	NativeTransferSynthetic NativeTransferPolicy = "synthetic"
	// NativeTransferSandboxTron admits a provider sandbox TRON (TRC20) address with a valid Base58Check checksum.
	NativeTransferSandboxTron NativeTransferPolicy = "sandbox_tron"
	// NativeTransferProductionTron admits a provider-issued TRON (TRC20) mainnet address with a valid
	// Base58Check checksum. It belongs to the production NOWPayments manual profile only.
	NativeTransferProductionTron NativeTransferPolicy = "production_tron"
	// tronAddressVersion is the TRON mainnet address prefix byte that encodes to a leading "T".
	tronAddressVersion = 0x41
	// base58Alphabet lists the Base58 digits in ascending value order.
	base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
)

var (
	syntheticTransferAddress = regexp.MustCompile(`^synthetic[A-Za-z0-9]{1,247}$`)
	nativeTransferAmount     = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})(\.[0-9]{1,18})?$`)
)

// NativeTransferPolicy names which checkout destinations one manual scope may retain.
type NativeTransferPolicy string

// AdmitsScope reports whether a store of one financial scope may use the policy. Fixture
// destinations fit any scope except production NOWPayments, the sandbox policy fits sandbox
// scopes only, and the production policy fits the production NOWPayments scope only. An
// unknown policy fits nothing.
func (p NativeTransferPolicy) AdmitsScope(scope NativePaymentScope) bool {
	production := scope.Environment == "production" && scope.Provider == "nowpayments"
	switch p {
	case NativeTransferSynthetic:
		return !production
	case NativeTransferSandboxTron:
		return scope.Environment == "sandbox"
	case NativeTransferProductionTron:
		return production
	default:
		return false
	}
}

// ValidFor checks the exact USDT TRC20 instruction under one policy without converting asset units to floating point.
func (t NativeTransfer) ValidFor(policy NativeTransferPolicy) bool {
	if t.Asset != "usdttrc20" || !nativeTransferAmount.MatchString(t.Amount) || strings.Trim(t.Amount, "0.") == "" {
		return false
	}
	switch policy {
	case NativeTransferSynthetic:
		return syntheticTransferAddress.MatchString(t.Address)
	case NativeTransferSandboxTron, NativeTransferProductionTron:
		return validTronAddress(t.Address)
	default:
		return false
	}
}

// validTronAddress decodes Base58Check and requires 25 bytes: version 0x41, a
// 20-byte account and the first four bytes of the double SHA-256 checksum.
func validTronAddress(address string) bool {
	if len(address) != 34 || address[0] != 'T' {
		return false
	}
	value := new(big.Int)
	radix := big.NewInt(58)
	for i := range len(address) {
		digit := strings.IndexByte(base58Alphabet, address[i])
		if digit < 0 {
			return false
		}
		value.Mul(value, radix)
		value.Add(value, big.NewInt(int64(digit)))
	}
	decoded := value.Bytes()
	if len(decoded) != 25 || decoded[0] != tronAddressVersion {
		return false
	}
	first := sha256.Sum256(decoded[:21])
	second := sha256.Sum256(first[:])
	return bytes.Equal(second[:4], decoded[21:])
}
