package services

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// TripGeneratorService handles automatic generation of scheduled trips from schedules
type TripGeneratorService struct {
	scheduleRepo      *database.TripScheduleRepository
	scheduledTripRepo *database.ScheduledTripRepository
	busRepo           *database.BusRepository
	seatLayoutRepo    *database.BusSeatLayoutRepository
	settingsRepo      *database.SystemSettingRepository
}

// NewTripGeneratorService creates a new TripGeneratorService
func NewTripGeneratorService(
	scheduleRepo *database.TripScheduleRepository,
	scheduledTripRepo *database.ScheduledTripRepository,
	busRepo *database.BusRepository,
	seatLayoutRepo *database.BusSeatLayoutRepository,
	settingsRepo *database.SystemSettingRepository,
) *TripGeneratorService {
	return &TripGeneratorService{
		scheduleRepo:      scheduleRepo,
		scheduledTripRepo: scheduledTripRepo,
		busRepo:           busRepo,
		seatLayoutRepo:    seatLayoutRepo,
		settingsRepo:      settingsRepo,
	}
}

// GenerateTripsForSchedule generates scheduled trips for a given schedule and date range
func (s *TripGeneratorService) GenerateTripsForSchedule(schedule *models.TripSchedule, startDate, endDate time.Time) (int, error) {
	generated := 0
	currentDate := models.CalendarDay(startDate)
	endDate = models.CalendarDay(endDate)

	fmt.Printf(">>> GenerateTripsForSchedule: Schedule %s from %s to %s\n",
		schedule.ID, startDate.Format("2006-01-02"), endDate.Format("2006-01-02"))

	for currentDate.Before(endDate) || currentDate.Equal(endDate) {
		// Check if schedule is valid for this date
		isValid := schedule.IsValidForDate(currentDate)
		fmt.Printf("  Day %s: IsValid=%v\n", currentDate.Format("2006-01-02"), isValid)

		if isValid {
			// Check if trip already exists for this date
			existing, err := s.scheduledTripRepo.GetByScheduleAndDate(schedule.ID, currentDate)
			if err == nil && existing != nil {
				// Trip already exists, skip
				currentDate = currentDate.AddDate(0, 0, 1)
				continue
			}

			// Get seat layout ID from bus (if assigned)
			var seatLayoutID *string
			if schedule.BusID != nil {
				bus, err := s.busRepo.GetByID(*schedule.BusID)
				if err == nil && bus.SeatLayoutID != nil {
					seatLayoutID = bus.SeatLayoutID
				}
			}

			// Calculate assignment deadline from system settings
			assignmentDeadlineHours := s.settingsRepo.GetIntValue("assignment_deadline_hours", 2)

			// Load Asia/Colombo timezone for Sri Lankan local time
			loc, err := time.LoadLocation("Asia/Colombo")
			if err != nil {
				// Fallback to fixed offset if timezone data not available
				loc = time.FixedZone("Asia/Colombo", 5*3600+30*60) // UTC+5:30
			}

			// Parse departure time from schedule and combine with current date to create departure_datetime
			var departureDatetime time.Time
			var parseErr error

			if t, err := time.Parse("15:04", schedule.DepartureTime); err == nil {
				departureDatetime = time.Date(currentDate.Year(), currentDate.Month(), currentDate.Day(), t.Hour(), t.Minute(), 0, 0, loc)
			} else if t, err := time.Parse("15:04:05", schedule.DepartureTime); err == nil {
				departureDatetime = time.Date(currentDate.Year(), currentDate.Month(), currentDate.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc)
			} else {
				parseErr = fmt.Errorf("failed to parse departure time '%s' for schedule %s", schedule.DepartureTime, schedule.ID)
				fmt.Printf("ERROR: %v\n", parseErr)
				currentDate = currentDate.AddDate(0, 0, 1)
				continue // Skip this date if time parsing fails
			}

			// Ensure departure datetime is valid (not zero value)
			if departureDatetime.IsZero() {
				fmt.Printf("ERROR: Zero departure datetime for schedule %s on date %s\n", schedule.ID, currentDate.Format("2006-01-02"))
				currentDate = currentDate.AddDate(0, 0, 1)
				continue
			}

			assignmentDeadline := departureDatetime.Add(-time.Duration(assignmentDeadlineHours) * time.Hour)

			// Create scheduled trip
			scheduleID := schedule.ID
			trip := &models.ScheduledTrip{
				ID:                       uuid.New().String(),
				TripScheduleID:           &scheduleID,
				BusOwnerRouteID:          schedule.BusOwnerRouteID, // Inherit route from schedule (can be updated later)
				PermitID:                 schedule.PermitID,        // Pass pointer directly (nil if not set)
				BusID:                    schedule.BusID,
				DepartureDatetime:        departureDatetime,                                       // Specific departure date and time
				EstimatedDurationMinutes: getEstimatedDuration(schedule.EstimatedDurationMinutes), // Required field - use default 60 if nil
				AssignedDriverID:         schedule.DefaultDriverID,
				AssignedConductorID:      schedule.DefaultConductorID,
				SeatLayoutID:             seatLayoutID,                               // Use bus's seat layout if available
				IsBookable:               schedule.IsBookable && seatLayoutID != nil, // Only bookable if we have a seat layout
				BaseFare:                 schedule.BaseFare,
				AssignmentDeadline:       &assignmentDeadline,
				Status:                   models.ScheduledTripStatusScheduled,
				SelectedStopIDs:          schedule.SelectedStopIDs,
			}

			if err := s.scheduledTripRepo.Create(trip); err != nil {
				// Log error but continue with other dates
				fmt.Printf("Failed to create trip for date %s: %v\n", currentDate.Format("2006-01-02"), err)
			} else {
				generated++
			}
		}

		currentDate = currentDate.AddDate(0, 0, 1)
	}

	return generated, nil
}

// getEstimatedDuration returns the duration or default if nil
func getEstimatedDuration(duration *int) *int {
	if duration != nil && *duration > 0 {
		return duration
	}
	defaultDuration := 60 // Default 60 minutes
	return &defaultDuration
}

// GenerateTripsForNewSchedule generates trips for a newly created schedule
// Uses trip_generation_days_ahead from system_settings (default: 7 days)
func (s *TripGeneratorService) GenerateTripsForNewSchedule(schedule *models.TripSchedule) (int, error) {
	startDate := time.Now()

	fmt.Printf("=== GenerateTripsForNewSchedule START ===\n")
	fmt.Printf("Schedule ID: %s\n", schedule.ID)
	fmt.Printf("Departure Time: %s\n", schedule.DepartureTime)
	fmt.Printf("Recurrence Type: %s\n", schedule.RecurrenceType)
	fmt.Printf("Valid From: %v\n", schedule.ValidFrom)
	fmt.Printf("Valid Until: %v\n", schedule.ValidUntil)

	// Start from valid_from if it's in the future
	if schedule.ValidFrom.After(startDate) {
		startDate = schedule.ValidFrom
		fmt.Printf("Using ValidFrom as start date: %s\n", startDate.Format("2006-01-02"))
	} else {
		fmt.Printf("Using current time as start date: %s\n", startDate.Format("2006-01-02"))
	}

	// Get days ahead from system settings (default: 7)
	daysAhead := s.settingsRepo.GetIntValue("trip_generation_days_ahead", 7)
	fmt.Printf("Days ahead to generate: %d\n", daysAhead)

	// Generate for configured days ahead
	endDate := startDate.AddDate(0, 0, daysAhead)
	fmt.Printf("End date (before valid_until check): %s\n", endDate.Format("2006-01-02"))

	// Don't exceed valid_until
	if schedule.ValidUntil != nil && endDate.After(*schedule.ValidUntil) {
		endDate = *schedule.ValidUntil
		fmt.Printf("Adjusted end date to valid_until: %s\n", endDate.Format("2006-01-02"))
	}

	fmt.Printf("Final date range: %s to %s\n", startDate.Format("2006-01-02"), endDate.Format("2006-01-02"))

	generated, err := s.GenerateTripsForSchedule(schedule, startDate, endDate)
	fmt.Printf("Trips generated: %d, Error: %v\n", generated, err)
	fmt.Printf("=== GenerateTripsForNewSchedule END ===\n\n")

	return generated, err
}

// GenerateFutureTrips generates trips for all active timetables (maintains 7 occurrences ahead)
// This is called by the cron job at 1-2 AM daily
func (s *TripGeneratorService) GenerateFutureTrips() (int, error) {
	// Get all active timetables
	timetables, err := s.scheduleRepo.GetAllActiveTimetables()
	if err != nil {
		return 0, fmt.Errorf("failed to fetch active timetables: %w", err)
	}

	totalGenerated := 0

	for _, timetable := range timetables {
		// Get next 7 occurrences for this timetable
		nextDates := timetable.GetNextOccurrences(7)

		for _, date := range nextDates {
			// Check if trip already exists for this date
			existing, err := s.scheduledTripRepo.GetByScheduleAndDate(timetable.ID, date)
			if err == nil && existing != nil {
				// Trip already exists, skip
				continue
			}

			// Get total seats (default to permit seating capacity)
			totalSeats := 50 // Default
			if timetable.MaxBookableSeats != nil {
				totalSeats = *timetable.MaxBookableSeats
			}

			// Determine booking advance hours from system settings
			defaultBookingAdvanceHours := s.settingsRepo.GetIntValue("booking_advance_hours_default", 72)
			bookingAdvanceHours := defaultBookingAdvanceHours
			if timetable.BookingAdvanceHours != nil {
				bookingAdvanceHours = *timetable.BookingAdvanceHours
			}

			// Calculate assignment deadline from system settings
			assignmentDeadlineHours := s.settingsRepo.GetIntValue("assignment_deadline_hours", 2)

			// Load Asia/Colombo timezone for Sri Lankan local time
			loc, err := time.LoadLocation("Asia/Colombo")
			if err != nil {
				// Fallback to fixed offset if timezone data not available
				loc = time.FixedZone("Asia/Colombo", 5*3600+30*60) // UTC+5:30
			}

			// Parse departure time from timetable and combine with date to create departure_datetime
			var departureDatetime time.Time
			if t, err := time.Parse("15:04", timetable.DepartureTime); err == nil {
				departureDatetime = time.Date(date.Year(), date.Month(), date.Day(), t.Hour(), t.Minute(), 0, 0, loc)
			} else if t, err := time.Parse("15:04:05", timetable.DepartureTime); err == nil {
				departureDatetime = time.Date(date.Year(), date.Month(), date.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc)
			}

			assignmentDeadline := departureDatetime.Add(-time.Duration(assignmentDeadlineHours) * time.Hour)

			// Get seat layout ID from bus (if assigned)
			var seatLayoutID *string
			if timetable.BusID != nil {
				bus, err := s.busRepo.GetByID(*timetable.BusID)
				if err == nil && bus.SeatLayoutID != nil {
					seatLayoutID = bus.SeatLayoutID
				}
			}

			// Create scheduled trip
			scheduleID := timetable.ID
			trip := &models.ScheduledTrip{
				ID:                       uuid.New().String(),
				TripScheduleID:           &scheduleID,
				BusOwnerRouteID:          timetable.BusOwnerRouteID,
				PermitID:                 timetable.PermitID, // Pass pointer directly (nil if not set)
				BusID:                    timetable.BusID,
				DepartureDatetime:        departureDatetime,                  // Specific departure date and time
				EstimatedDurationMinutes: timetable.EstimatedDurationMinutes, // Copy duration from template (arrival calculated on-the-fly)
				AssignedDriverID:         timetable.DefaultDriverID,
				AssignedConductorID:      timetable.DefaultConductorID,
				SeatLayoutID:             seatLayoutID,                                // Use bus's seat layout if available
				IsBookable:               timetable.IsBookable && seatLayoutID != nil, // Only bookable if we have a seat layout
				TotalSeats:               totalSeats,
				// AvailableSeats and BookedSeats removed - managed in separate booking table
				BaseFare:            timetable.BaseFare,
				BookingAdvanceHours: bookingAdvanceHours,
				AssignmentDeadline:  &assignmentDeadline,
				Status:              models.ScheduledTripStatusScheduled,
				SelectedStopIDs:     timetable.SelectedStopIDs,
			}

			if err := s.scheduledTripRepo.Create(trip); err != nil {
				fmt.Printf("Failed to create trip for timetable %s on %s: %v\n", timetable.ID, date.Format("2006-01-02"), err)
				continue
			}

			totalGenerated++
		}
	}

	return totalGenerated, nil
}

// RegenerateTripsForSchedule regenerates trips for a schedule (useful after updates)
// Regenerates only future trips that haven't started yet
// Uses trip_generation_days_ahead from system_settings (default: 7 days)
func (s *TripGeneratorService) RegenerateTripsForSchedule(schedule *models.TripSchedule) (int, error) {
	startDate := time.Now()

	// Start from valid_from if it's in the future
	if schedule.ValidFrom.After(startDate) {
		startDate = schedule.ValidFrom
	}

	// Get days ahead from system settings (default: 7)
	daysAhead := s.settingsRepo.GetIntValue("trip_generation_days_ahead", 7)

	// Generate for configured days ahead
	endDate := startDate.AddDate(0, 0, daysAhead)

	// Don't exceed valid_until
	if schedule.ValidUntil != nil && endDate.After(*schedule.ValidUntil) {
		endDate = *schedule.ValidUntil
	}

	// Note: This will skip trips that already exist (handled in GenerateTripsForSchedule)
	return s.GenerateTripsForSchedule(schedule, startDate, endDate)
}

// CleanupOldTrips removes completed trips older than specified days
func (s *TripGeneratorService) CleanupOldTrips(daysToKeep int) error {
	// This would delete old completed trips
	// Implementation depends on if you want to keep historical data
	// For now, we'll keep all data for reporting
	return nil
}

// FillMissingTrips scans for any gaps in scheduled trips and fills them
// Useful for recovering from downtime or errors
// Uses trip_generation_days_ahead from system_settings for range
func (s *TripGeneratorService) FillMissingTrips() (int, error) {
	startDate := time.Now()

	// Get days ahead from system settings (default: 7)
	daysAhead := s.settingsRepo.GetIntValue("trip_generation_days_ahead", 7)
	endDate := startDate.AddDate(0, 0, daysAhead)

	schedules, err := s.scheduleRepo.GetActiveSchedulesForDate(startDate)
	if err != nil {
		return 0, fmt.Errorf("failed to fetch active schedules: %w", err)
	}

	totalGenerated := 0

	for _, schedule := range schedules {
		// Respect schedule's valid_from and valid_until
		scheduleStartDate := startDate
		if schedule.ValidFrom.After(startDate) {
			scheduleStartDate = schedule.ValidFrom
		}

		scheduleEndDate := endDate
		if schedule.ValidUntil != nil && endDate.After(*schedule.ValidUntil) {
			scheduleEndDate = *schedule.ValidUntil
		}

		generated, err := s.GenerateTripsForSchedule(&schedule, scheduleStartDate, scheduleEndDate)
		if err != nil {
			fmt.Printf("Error filling missing trips for schedule %s: %v\n", schedule.ID, err)
			continue
		}

		totalGenerated += generated
	}

	return totalGenerated, nil
}

// GetGenerationStats returns statistics about trip generation
type GenerationStats struct {
	TotalSchedules    int       `json:"total_schedules"`
	ActiveSchedules   int       `json:"active_schedules"`
	TripsGenerated    int       `json:"trips_generated"`
	NextRunDate       time.Time `json:"next_run_date"`
	LastRunDate       time.Time `json:"last_run_date"`
	AverageTripPerDay float64   `json:"average_trips_per_day"`
}

// GetStats returns generation statistics
func (s *TripGeneratorService) GetStats() (*GenerationStats, error) {
	// Get active schedules
	today := time.Now()
	schedules, err := s.scheduleRepo.GetActiveSchedulesForDate(today)
	if err != nil {
		return nil, err
	}

	// Get trips for next 7 days
	startDate := time.Now()
	endDate := startDate.AddDate(0, 0, 7)
	trips, err := s.scheduledTripRepo.GetByDateRange(startDate, endDate)
	if err != nil {
		return nil, err
	}

	avgPerDay := float64(len(trips)) / 7.0

	stats := &GenerationStats{
		ActiveSchedules:   len(schedules),
		TripsGenerated:    len(trips),
		AverageTripPerDay: avgPerDay,
		LastRunDate:       time.Now(), // Would be stored in DB in production
		NextRunDate:       time.Now().AddDate(0, 0, 1).Truncate(24 * time.Hour),
	}

	return stats, nil
}
