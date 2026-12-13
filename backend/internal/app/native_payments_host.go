package app

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/payment"
	"github.com/TokenFlux/TokenRouter/internal/payment/nativehost"
)

// native_payments_host.go translates native purchase intentions into the owned
// private payment-host contract. The Go client preserves exact request keys and
// SDK outcomes while provider dispatch and retry custody remain in the TypeScript
// SDK. Public purchase reads recover original identities without authorizing quota.

// nativePaymentsHost adapts the narrow REST facade to native recurring use cases.
type nativePaymentsHost struct{ client *nativehost.Client }

// Start requests checkout using the saved native offer and original request key.
// A successful checkout remains pending native payment evidence. Additional public
// reads recover the SDK binding but cannot change the immutable native quote.
func (h nativePaymentsHost) Start(ctx context.Context, p payment.NativePurchase) (payment.NativeCheckout, error) {
	offer, err := json.Marshal(p.Catalog.Offer)
	if err != nil {
		return payment.NativeCheckout{}, err
	}
	buyer := strconv.FormatInt(p.UserID, 10)
	response, err := h.client.StartPurchase(ctx, nativehost.Purchase{BuyerID: buyer, OfferID: p.Catalog.Offer.OfferID, RequestKey: p.RequestKey, ExpectedOffer: offer})
	if err != nil {
		return payment.NativeCheckout{State: "unknown"}, err
	}
	result := payment.NativeCheckout{State: response.Kind, OperationID: response.OperationID}
	if response.Kind == "succeeded" && response.Value != nil {
		result.IntentID = response.Value.IntentID
		result.TransactionRef = response.Value.TransactionRef
		result.CheckoutURL = response.Value.Checkout.URL
		if transfer := response.Value.Checkout.Transfer; transfer != nil {
			result.Transfer = &payment.NativeTransfer{Address: transfer.Address, Asset: transfer.Asset, Amount: transfer.Amount}
		}
		read, err := h.client.ReadPurchase(ctx, nativehost.PurchaseQuery{BuyerID: buyer, IntentID: result.IntentID})
		if err != nil {
			return result, nil
		}
		if read.Kind == "succeeded" && read.Value != nil {
			var purchase struct {
				Intent struct {
					OperationID string `json:"operationId"`
					BindingID   string `json:"subscriptionBasisId"`
				} `json:"intent"`
			}
			if json.Unmarshal(*read.Value, &purchase) == nil {
				result.OperationID = purchase.Intent.OperationID
				result.BindingID = purchase.Intent.BindingID
			}
		}
	}
	return result, nil
}

// Refresh asks the host to read the purchase's own provider transactions again.
// A typed refusal is returned as an error so the caller retries on its next pass.
func (h nativePaymentsHost) Refresh(ctx context.Context, p payment.NativePurchase) error {
	response, err := h.client.RefreshPurchase(ctx, nativehost.PurchaseQuery{BuyerID: strconv.FormatInt(p.UserID, 10), IntentID: p.SDKIntentID})
	if err != nil {
		return err
	}
	if response.Kind != "succeeded" {
		return errors.New("native payment refresh was not completed")
	}
	return nil
}

// Manage requests one supported recurring action against the saved payer binding.
// Cancellation uses the host's fixed period-end operation. Payment-update checkout
// instructions do not establish a paid cycle, even when the SDK reports success.
func (h nativePaymentsHost) Manage(ctx context.Context, p payment.NativePurchase, action, key string) (payment.NativeCheckout, error) {
	command := nativehost.SubscriptionCommand{BuyerID: strconv.FormatInt(p.UserID, 10), BindingID: p.SDKBindingID, RequestKey: key}
	if action == "cancel" {
		response, err := h.client.CancelSubscription(ctx, command)
		if err != nil {
			return payment.NativeCheckout{State: "unknown"}, err
		}
		result := payment.NativeCheckout{State: response.Kind, OperationID: response.OperationID}
		if response.Value != nil && response.Value.EffectiveAt != "" {
			at, err := time.Parse(time.RFC3339Nano, response.Value.EffectiveAt)
			if err != nil {
				return payment.NativeCheckout{State: "unknown"}, err
			}
			result.EffectiveAt = &at
		}
		return result, nil
	}
	response, err := h.client.OpenPaymentUpdate(ctx, command)
	if err != nil {
		return payment.NativeCheckout{State: "unknown"}, err
	}
	result := payment.NativeCheckout{State: response.Kind, OperationID: response.OperationID}
	if response.Value != nil {
		result.CheckoutURL = response.Value.Checkout.URL
	}
	return result, nil
}

// ChangePlan sends one plan change against the saved payer binding and returns the
// host's raw result kind, billing and refusal code or capability; the service maps
// them to the browser contract. A transport failure is returned as an error.
func (h nativePaymentsHost) ChangePlan(ctx context.Context, p payment.NativePurchase, key, offerID string) (payment.NativePlanChange, error) {
	response, err := h.client.ChangePlan(ctx, nativehost.PlanChangeCommand{BuyerID: strconv.FormatInt(p.UserID, 10), BindingID: p.SDKBindingID, RequestKey: key, OfferID: offerID})
	if err != nil {
		return payment.NativePlanChange{State: "unknown"}, err
	}
	result := payment.NativePlanChange{State: response.Kind, Reason: response.Code}
	if response.Value != nil {
		result.Billing = response.Value.Billing
	}
	return result, nil
}
