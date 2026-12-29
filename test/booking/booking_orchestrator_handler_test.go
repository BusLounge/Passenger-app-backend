package booking_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/smarttransit/sms-auth-backend/internal/handlers"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteInvalidPreOrder(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("refused pre-order is a 422 with code, reason and product", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		err := fmt.Errorf("create intent: %w", &models.InvalidPreOrderError{
			ProductID: "p-1", Reason: models.PreOrderOtherLounge,
			Message: "pre-order product p-1 is not sold by the pre_trip lounge",
		})

		require.True(t, handlers.WriteInvalidPreOrderForTest(c, err))
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code)

		var body map[string]string
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, "INVALID_PRE_ORDER", body["code"])
		assert.Equal(t, models.PreOrderOtherLounge, body["reason"])
		assert.Equal(t, "p-1", body["product_id"])
		assert.Equal(t, "pre-order product p-1 is not sold by the pre_trip lounge", body["error"])
	})

	t.Run("any other error is left to the caller", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		assert.False(t, handlers.WriteInvalidPreOrderForTest(c, errors.New("lounge not found")))
		assert.Equal(t, 0, w.Body.Len())
	})
}
