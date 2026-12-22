package services

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// ============================================================================
// LOUNGE PRE-ORDERS AND PRICES (SCRUM-13)
//
// A pre-order may only name a product the passenger can buy at the booked
// lounge. Lounge assistance is sold as a pre-order, so without this check a
// passenger could be charged for another lounge's assistance, or for one that
// is switched off. Lounges are always priced on the server, for create-intent
// and add-lounge alike: prices sent by the app are never trusted.
// ============================================================================

// loungePricingStore is everything pricing a lounge reads: the lounge, its
// price for a pricing type, and each pre-ordered product. It is an interface so
// the pricing can be unit tested without a database.
type loungePricingStore interface {
	GetLoungeByID(id uuid.UUID) (*models.Lounge, error)
	GetLoungePrice(loungeID uuid.UUID, pricingType string) (string, error)
	GetProductByID(productID uuid.UUID) (*models.LoungeProduct, error)
}

// loungePricingRepos serves loungePricingStore from the two lounge repositories.
type loungePricingRepos struct {
	lounges  *database.LoungeRepository
	bookings *database.LoungeBookingRepository
}

func (r loungePricingRepos) GetLoungeByID(id uuid.UUID) (*models.Lounge, error) {
	return r.lounges.GetLoungeByID(id)
}

func (r loungePricingRepos) GetLoungePrice(loungeID uuid.UUID, pricingType string) (string, error) {
	return r.bookings.GetLoungePrice(loungeID, pricingType)
}

func (r loungePricingRepos) GetProductByID(productID uuid.UUID) (*models.LoungeProduct, error) {
	return r.bookings.GetProductByID(productID)
}

func invalidPreOrder(productID, reason, format string, args ...interface{}) *models.InvalidPreOrderError {
	return &models.InvalidPreOrderError{
		ProductID: productID,
		Reason:    reason,
		Message:   fmt.Sprintf(format, args...),
	}
}

// checkPreOrderProduct returns an *models.InvalidPreOrderError when the product
// can't be pre-ordered at loungeID, and nil when it can. product is nil when no
// product or special package has that ID. The rule is the same as the lounge's
// product list (GetProductsByLoungeID): active, and available or pre-orderable.
// label names the lounge in messages, e.g. "pre_trip".
func checkPreOrderProduct(productID string, product *models.LoungeProduct, loungeID uuid.UUID, label string) error {
	if product == nil {
		return invalidPreOrder(productID, models.PreOrderProductNotFound,
			"pre-order product %s for the %s lounge was not found", productID, label)
	}
	if product.CategoryID.String() == models.SpecialAssistanceCategoryID {
		return invalidPreOrder(productID, models.PreOrderAssistanceNotSold,
			"pre-order product %s (%s) for the %s lounge is special assistance, which lounges list as an amenity and don't sell", productID, product.Name, label)
	}
	if product.LoungeID != loungeID {
		return invalidPreOrder(productID, models.PreOrderOtherLounge,
			"pre-order product %s is not sold by the %s lounge", productID, label)
	}
	if !product.IsActive {
		return invalidPreOrder(productID, models.PreOrderProductInactive,
			"pre-order product %s (%s) is no longer offered by the %s lounge", productID, product.Name, label)
	}
	if !product.IsAvailable && !product.IsPreOrderable {
		return invalidPreOrder(productID, models.PreOrderNotOrderable,
			"pre-order product %s (%s) is not available to order at the %s lounge", productID, product.Name, label)
	}
	return nil
}

// lookUpPreOrderProduct parses the pre-order's product ID, loads the product (or
// special package) and checks it against the booked lounge. A malformed or
// unknown ID is refused rather than skipped, so the passenger is never shown a
// pre-order that was silently dropped.
func (s *BookingOrchestratorService) lookUpPreOrderProduct(productID string, loungeID uuid.UUID, label string) (*models.LoungeProduct, error) {
	id, err := uuid.Parse(productID)
	if err != nil {
		return nil, invalidPreOrder(productID, models.PreOrderInvalidProductID,
			"pre-order product id %q for the %s lounge is not valid", productID, label)
	}
	product, err := s.loungePricing.GetProductByID(id)
	if err != nil {
		return nil, fmt.Errorf("failed to get pre-order product %s: %w", productID, err)
	}
	if err := checkPreOrderProduct(productID, product, loungeID, label); err != nil {
		return nil, err
	}
	return product, nil
}

// priceAddedLounge rebuilds a lounge sent to add-lounge the way CreateIntent
// builds one: lounge price for the pricing type times the guests, plus each
// pre-order at the product's own price, with every pre-order checked against
// the lounge. The prices in the app's payload (price_per_guest, base_price,
// pre_order_total, total_price, and each pre-order's unit_price and
// total_price) are ignored, so the passenger pays what the lounge charges.
// Returns nil for a nil lounge.
func (s *BookingOrchestratorService) priceAddedLounge(in *models.LoungeIntentPayload, intentID uuid.UUID, label string) (*models.LoungeIntentPayload, error) {
	if in == nil {
		return nil, nil
	}
	if len(in.Guests) == 0 {
		return nil, fmt.Errorf("%s lounge: at least one guest is required", label)
	}

	req := &models.LoungeIntentRequest{
		LoungeID:                  in.LoungeID,
		PricingType:               in.PricingType,
		Date:                      in.Date,
		CheckInTime:               in.CheckInTime,
		CheckOutTime:              in.CheckOutTime,
		TransportType:             in.TransportType,
		TransportPickupLocation:   in.TransportPickupLocation,
		TransportPickupLocationID: in.TransportPickupLocationID,
		TransportCost:             in.TransportCost,
		TransportTime:             in.TransportTime,
	}
	for _, g := range in.Guests {
		req.Guests = append(req.Guests, models.LoungeIntentGuestRequest{GuestName: g.GuestName, GuestPhone: g.GuestPhone})
	}
	for _, po := range in.PreOrders {
		req.PreOrders = append(req.PreOrders, models.LoungeIntentPreOrderRequest{ProductID: po.ProductID, Quantity: po.Quantity})
	}

	priced, _, err := s.processLoungeIntent(req, intentID, time.Now().Add(s.config.IntentTTL), label)
	if err != nil {
		return nil, err
	}
	priced.LoungeAddress = in.LoungeAddress // display only
	return priced, nil
}
