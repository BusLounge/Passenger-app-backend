package auth_test

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiscardOTP_DeletesUnusedOTP(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	service := services.NewOTPService(&mockDatabase{db: db})

	mock.ExpectExec("DELETE FROM otp_verifications").
		WithArgs("0771234567", "123456").
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, service.DiscardOTP("0771234567", "123456"))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscardOTP_ReturnsDBError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	service := services.NewOTPService(&mockDatabase{db: db})

	mock.ExpectExec("DELETE FROM otp_verifications").
		WithArgs("0771234567", "123456").
		WillReturnError(errors.New("db down"))

	err = service.DiscardOTP("0771234567", "123456")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to discard OTP")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestUndoPhoneOTPRequest_DeletesLatestPhoneRecordOnly(t *testing.T) {
	service, mock, cleanup := setupRateLimitTest(t)
	defer cleanup()

	// Only the phone record is removed; no IP delete is expected.
	mock.ExpectExec("DELETE FROM otp_rate_limits").
		WithArgs("0771234567").
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, service.UndoPhoneOTPRequest("0771234567"))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestUndoPhoneOTPRequest_EmptyPhoneIsNoOp(t *testing.T) {
	service, mock, cleanup := setupRateLimitTest(t)
	defer cleanup()

	require.NoError(t, service.UndoPhoneOTPRequest(""))
	assert.NoError(t, mock.ExpectationsWereMet())
}
