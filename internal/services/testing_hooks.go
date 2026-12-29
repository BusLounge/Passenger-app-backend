package services

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// Test hooks: the tests live in test/, outside this package, so the few private
// pieces they check are exposed here. Do not use these outside tests.

const DefaultLowBalanceThresholdForTest = defaultLowBalanceThreshold

// --- Plain functions ---

func CheckPreOrderProductForTest(productID string, product *models.LoungeProduct, loungeID uuid.UUID, label string) error {
	return checkPreOrderProduct(productID, product, loungeID, label)
}

func GenerateRandomOTPForTest() (string, error) { return generateRandomOTP() }

func GetEstimatedDurationForTest(duration *int) *int { return getEstimatedDuration(duration) }

func GetLoyaltyTierAndDiscountForTest(points int) (string, float64) {
	return getLoyaltyTierAndDiscount(points)
}

func GetRowLabelForTest(rowNumber int) string { return getRowLabel(rowNumber) }

// --- Special assistance ---

func NewAssistanceDraftServiceForTest(intents assistanceIntentStore, store assistanceDraftStore, logger *logrus.Logger, now func() time.Time) *AssistanceDraftService {
	return &AssistanceDraftService{intents: intents, store: store, logger: logger, now: now}
}

func (s *AssistanceDraftService) IntentsForTest() assistanceIntentStore { return s.intents }

func NewSearchServiceForTest(tiers tripAssistanceTierStore) *SearchService {
	return &SearchService{assistanceTiers: tiers}
}

func (s *SearchService) AssistanceTiersForTest() tripAssistanceTierStore { return s.assistanceTiers }

func (s *SearchService) AddAssistanceAvailabilityForTest(results []models.TripResult) {
	s.addAssistanceAvailability(results)
}

// --- Booking orchestrator ---

func NewBookingOrchestratorForTest(activator draftActivator, pricing loungePricingStore) *BookingOrchestratorService {
	return &BookingOrchestratorService{assistanceActivator: activator, loungePricing: pricing}
}

func (s *BookingOrchestratorService) AssistanceActivatorForTest() draftActivator {
	return s.assistanceActivator
}

func (s *BookingOrchestratorService) ConfirmIntentWithAssistanceForTest(intentID uuid.UUID, bookingID *uuid.UUID) error {
	return s.confirmIntentWithAssistance(intentID, bookingID)
}

func (s *BookingOrchestratorService) ProcessLoungeIntentForTest(req *models.LoungeIntentRequest, intentID uuid.UUID, expiresAt time.Time, loungeType string) (*models.LoungeIntentPayload, float64, error) {
	return s.processLoungeIntent(req, intentID, expiresAt, loungeType)
}

func (s *BookingOrchestratorService) PriceAddedLoungeForTest(in *models.LoungeIntentPayload, intentID uuid.UUID, label string) (*models.LoungeIntentPayload, error) {
	return s.priceAddedLounge(in, intentID, label)
}

func (s *BookingOrchestratorService) BuildIntentResponseForTest(intent *models.BookingIntent) *models.BookingIntentResponse {
	return s.buildIntentResponse(intent)
}

func (s *BookingOrchestratorService) BuildPartialAvailabilityErrorForTest(seats []string, preLounge, postLounge *models.UnavailableReason) *models.PartialAvailabilityError {
	return s.buildPartialAvailabilityError(seats, preLounge, postLounge)
}

// --- Seat layouts ---

func (s *BusSeatLayoutService) GenerateSeatsFromMapForTest(seatMap [][]bool) []models.BusSeatLayoutSeat {
	return s.generateSeatsFromMap(seatMap)
}

// --- Payments and wallet ---

func (s *PAYableService) ClientForTest() *http.Client { return s.client }

func (s *PAYableService) SplitNameForTest(fullName string) (firstName, lastName string) {
	return s.splitName(fullName)
}

func (s *WalletService) ThresholdForTest() float64 { return s.threshold }

// --- Magiya ---

// PointAtForTest sends the service's public API calls to a local server.
func (s *MagiyaService) PointAtForTest(baseURL string, client *http.Client) {
	s.publicBaseURL = baseURL
	s.httpClient = client
}

// ExpireScheduleForTest makes a cached schedules answer stale.
func (s *MagiyaService) ExpireScheduleForTest(query string) {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	entry := s.schedulesCache[query]
	entry.expiry = time.Now().Add(-time.Second)
	s.schedulesCache[query] = entry
}

func (s *MagiyaService) SchedulesDownUntilForTest() time.Time {
	s.schedMu.Lock()
	defer s.schedMu.Unlock()
	return s.schedulesDownUntil
}

// CacheStationsForTest fills the in-memory stations cache.
func (s *MagiyaService) CacheStationsForTest(raw []byte, expiry time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cachedStations = raw
	s.cacheExpiry = expiry
}
