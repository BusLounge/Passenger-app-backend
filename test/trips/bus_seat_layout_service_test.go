package trips_test

import (
	"testing"

	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetRowLabel(t *testing.T) {
	for n, want := range map[int]string{-1: "A", 0: "A", 1: "A", 2: "B", 26: "Z", 27: "AA", 28: "AB", 52: "AZ", 53: "BA"} {
		assert.Equal(t, want, services.GetRowLabelForTest(n), "row %d", n)
	}
}

func TestGenerateSeatsFromMap_FullRow(t *testing.T) {
	s := services.NewBusSeatLayoutService(nil)
	seats := s.GenerateSeatsFromMapForTest([][]bool{{true, true, true, true, true, true}})
	require.Len(t, seats, 6)

	wantNumbers := []string{"A1W", "A2", "A3", "A4", "A5", "A6W"}
	for i, seat := range seats {
		assert.Equal(t, wantNumbers[i], seat.SeatNumber)
		assert.Equal(t, i+1, seat.Position)
		assert.Equal(t, i == 0 || i == 5, seat.IsWindowSeat, "window %s", seat.SeatNumber)
		assert.Equal(t, i == 2 || i == 3, seat.IsAisleSeat, "aisle %s", seat.SeatNumber)
	}
}

func TestGenerateSeatsFromMap_GapsAreNumberedContinuously(t *testing.T) {
	s := services.NewBusSeatLayoutService(nil)
	// 2+2 layout: positions 1,2 on the left and 5,6 on the right.
	seats := s.GenerateSeatsFromMapForTest([][]bool{{true, true, false, false, true, true}})
	require.Len(t, seats, 4)

	var numbers []string
	var positions []int
	for _, seat := range seats {
		numbers = append(numbers, seat.SeatNumber)
		positions = append(positions, seat.Position)
	}
	assert.Equal(t, []string{"A1W", "A2", "A3", "A4W"}, numbers)
	assert.Equal(t, []int{1, 2, 5, 6}, positions)
}

func TestGenerateSeatsFromMap_InvalidRowSkippedWithoutShiftingLabels(t *testing.T) {
	s := services.NewBusSeatLayoutService(nil)
	seats := s.GenerateSeatsFromMapForTest([][]bool{
		{true, false, false, false, false, false},
		{true, true}, // wrong width
		{false, false, false, false, false, true},
	})
	require.Len(t, seats, 2)
	assert.Equal(t, "A1W", seats[0].SeatNumber)
	assert.Equal(t, "C1W", seats[1].SeatNumber)
	assert.Equal(t, 3, seats[1].RowNumber)
}

func TestGenerateSeatsFromMap_Empty(t *testing.T) {
	s := services.NewBusSeatLayoutService(nil)
	assert.Empty(t, s.GenerateSeatsFromMapForTest(nil))
	assert.Empty(t, s.GenerateSeatsFromMapForTest([][]bool{{false, false, false, false, false, false}}))
}
