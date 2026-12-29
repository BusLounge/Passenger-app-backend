package payment_test

import (
	"errors"
	"io"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func quietLogger() *logrus.Logger {
	l := logrus.New()
	l.SetOutput(io.Discard)
	return l
}

// fakeWalletRepo records writes. Calling a method it does not override panics.
type fakeWalletRepo struct {
	database.WalletRepository
	balance  float64
	getErr   error
	writeErr error
	deducted []float64
	withdrew []float64
	toppedUp []float64
	lastRef  string
}

func (f *fakeWalletRepo) GetWalletByUserID(uuid.UUID) (*models.Wallet, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return &models.Wallet{Balance: f.balance}, nil
}

// GetWalletBalance is called from the async low-balance check; it reports a healthy
// balance so that check stops early.
func (f *fakeWalletRepo) GetWalletBalance(uuid.UUID) (float64, error) { return 1e9, nil }

func (f *fakeWalletRepo) ConfirmTopUp(_ uuid.UUID, amount float64, ref string) error {
	f.toppedUp, f.lastRef = append(f.toppedUp, amount), ref
	return f.writeErr
}

func (f *fakeWalletRepo) DeductBalance(_ uuid.UUID, amount float64, ref string) error {
	f.deducted, f.lastRef = append(f.deducted, amount), ref
	return f.writeErr
}

func (f *fakeWalletRepo) WithdrawBalance(_ uuid.UUID, amount float64, _, _, _, ref string) error {
	f.withdrew, f.lastRef = append(f.withdrew, amount), ref
	return f.writeErr
}

func newTestWallet(repo *fakeWalletRepo) *services.WalletService {
	return services.NewWalletService(repo, nil, nil, 0, quietLogger())
}

func TestNewWalletService_Threshold(t *testing.T) {
	for in, want := range map[float64]float64{0: services.DefaultLowBalanceThresholdForTest, -5: services.DefaultLowBalanceThresholdForTest, 250: 250} {
		assert.Equal(t, want, services.NewWalletService(nil, nil, nil, in, quietLogger()).ThresholdForTest())
	}
}

func TestWalletDeductBalance_InsufficientBalanceDoesNotDeduct(t *testing.T) {
	repo := &fakeWalletRepo{balance: 99.99}
	err := newTestWallet(repo).DeductBalance(uuid.New(), 100, "ref", "")
	assert.ErrorContains(t, err, "insufficient wallet balance")
	assert.Empty(t, repo.deducted)
}

func TestWalletDeductBalance_RejectsNonPositiveAmounts(t *testing.T) {
	// Deducting a negative amount would credit the wallet.
	for _, amount := range []float64{0, -0.01, -1000, math.Inf(-1), math.NaN()} {
		repo := &fakeWalletRepo{balance: 100}
		err := newTestWallet(repo).DeductBalance(uuid.New(), amount, "ref", "")
		assert.ErrorContains(t, err, "must be greater than zero", "amount %v", amount)
		assert.Empty(t, repo.deducted, "amount %v", amount)
	}
}

func TestWalletDeductBalance_ExactBalance(t *testing.T) {
	repo := &fakeWalletRepo{balance: 100}
	require.NoError(t, newTestWallet(repo).DeductBalance(uuid.New(), 100, "ref", ""))
	assert.Equal(t, []float64{100}, repo.deducted)
	assert.Equal(t, "ref", repo.lastRef)
}

func TestWalletDeductBalance_PropagatesErrors(t *testing.T) {
	boom := errors.New("db down")

	repo := &fakeWalletRepo{getErr: boom}
	assert.ErrorIs(t, newTestWallet(repo).DeductBalance(uuid.New(), 1, "ref", ""), boom)
	assert.Empty(t, repo.deducted)

	repo = &fakeWalletRepo{balance: 10, writeErr: boom}
	assert.ErrorIs(t, newTestWallet(repo).DeductBalance(uuid.New(), 1, "ref", ""), boom)
}

func TestWalletWithdrawToBank_RejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name          string
		amount        float64
		bank, account string
	}{
		{"zero amount", 0, "BOC", "123"},
		{"negative amount", -10, "BOC", "123"},
		{"missing bank", 10, "", "123"},
		{"missing account", 10, "BOC", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeWalletRepo{}
			ref, err := newTestWallet(repo).WithdrawToBank(uuid.New(), tt.amount, tt.bank, tt.account, "Name")
			assert.Error(t, err)
			assert.Empty(t, ref)
			assert.Empty(t, repo.withdrew)
		})
	}
}

func TestWalletWithdrawToBank_ReturnsStoredReference(t *testing.T) {
	repo := &fakeWalletRepo{}
	ref, err := newTestWallet(repo).WithdrawToBank(uuid.New(), 50, "BOC", "123", "Name")
	require.NoError(t, err)
	assert.Regexp(t, `^WD-\d+$`, ref)
	assert.Equal(t, ref, repo.lastRef)
	assert.Equal(t, []float64{50}, repo.withdrew)
}

func TestWalletWithdrawToBank_RepoError(t *testing.T) {
	boom := errors.New("db down")
	ref, err := newTestWallet(&fakeWalletRepo{writeErr: boom}).WithdrawToBank(uuid.New(), 50, "BOC", "123", "Name")
	assert.ErrorIs(t, err, boom)
	assert.Empty(t, ref)
}

func TestWalletConfirmTopUp(t *testing.T) {
	repo := &fakeWalletRepo{}
	require.NoError(t, newTestWallet(repo).ConfirmTopUp(uuid.New(), 500, "gw-1"))
	assert.Equal(t, []float64{500}, repo.toppedUp)
	assert.Equal(t, "gw-1", repo.lastRef)

	boom := errors.New("db down")
	assert.ErrorIs(t, newTestWallet(&fakeWalletRepo{writeErr: boom}).ConfirmTopUp(uuid.New(), 500, "gw-1"), boom)
}
