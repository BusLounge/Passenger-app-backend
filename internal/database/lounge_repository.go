package database

import (
	"database/sql"
	"fmt"
	"log"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// loungeTransportScanRow is used to scan nullable distance/duration from Postgres.
type loungeTransportScanRow struct {
	LocationID        uuid.UUID       `db:"location_id"`
	Location          string          `db:"location"`
	Latitude          float64         `db:"latitude"`
	Longitude         float64         `db:"longitude"`
	EstDuration       sql.NullInt64   `db:"est_duration_minutes"`
	DistanceKm        sql.NullFloat64 `db:"distance_km"`
	ThreeWheelerPrice float64         `db:"three_wheeler_price"`
	CarPrice          float64         `db:"car_price"`
	VanPrice          float64         `db:"van_price"`
}

// LoungeRepository handles database operations for lounges
type LoungeRepository struct {
	db *sqlx.DB
}

// NewLoungeRepository creates a new lounge repository
func NewLoungeRepository(db *sqlx.DB) *LoungeRepository {
	return &LoungeRepository{db: db}
}

// CreateLounge creates a new lounge (Step 3 of registration)
func (r *LoungeRepository) CreateLounge(
	loungeOwnerID uuid.UUID,
	loungeName string,
	address string,
	contactPhone string,
	latitude *string,
	longitude *string,
	capacity *int,
	price1Hour *string,
	price2Hours *string,
	price3Hours *string,
	priceUntilBus *string,
	amenities string,
	images string,
) (*models.Lounge, error) {
	lounge := &models.Lounge{
		ID:            uuid.New(),
		LoungeOwnerID: loungeOwnerID,
		Status:        models.LoungeStatusPending,
		IsOperational: true,
	}

	query := `
		INSERT INTO lounges (
			id, lounge_owner_id, lounge_name, address,
			contact_phone, latitude, longitude, capacity,
			price_1_hour, price_2_hours, price_3_hours, price_until_bus,
			amenities, images,
			status, is_operational,
			created_at, updated_at
		)
		VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14,
			$15, $16, NOW(), NOW()
		)
		RETURNING id, created_at, updated_at
	`

	err := r.db.QueryRowx(
		query,
		lounge.ID,
		loungeOwnerID,
		loungeName,
		address,
		contactPhone,
		latitude,
		longitude,
		capacity,
		price1Hour,
		price2Hours,
		price3Hours,
		priceUntilBus,
		amenities,
		images,
		lounge.Status,
		lounge.IsOperational,
	).Scan(&lounge.ID, &lounge.CreatedAt, &lounge.UpdatedAt)

	if err != nil {
		return nil, fmt.Errorf("failed to create lounge: %w", err)
	}

	return lounge, nil
}

// GetLoungeByID retrieves a lounge by ID
func (r *LoungeRepository) GetLoungeByID(id uuid.UUID) (*models.Lounge, error) {
	var lounge models.Lounge
	query := `
		SELECT id, lounge_owner_id, lounge_name, description, address, state, country, 
		       postal_code, latitude, longitude, contact_phone, capacity, 
		       price_1_hour, price_2_hours, price_3_hours, price_until_bus, 
		       amenities, images, status, is_operational, average_rating, 
		       created_at, updated_at
		FROM lounges WHERE id = $1
	`
	err := r.db.Get(&lounge, query, id)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get lounge: %w", err)
	}
	return &lounge, nil
}

// GetLoungesByOwnerID retrieves all lounges for a specific owner
func (r *LoungeRepository) GetLoungesByOwnerID(ownerID uuid.UUID) ([]models.Lounge, error) {
	var lounges []models.Lounge
	query := `
		SELECT id, lounge_owner_id, lounge_name, description, address, state, country, 
		       postal_code, latitude, longitude, contact_phone, capacity, 
		       price_1_hour, price_2_hours, price_3_hours, price_until_bus, 
		       amenities, images, status, is_operational, average_rating, 
		       created_at, updated_at
		FROM lounges 
		WHERE lounge_owner_id = $1 
		ORDER BY created_at DESC
	`
	err := r.db.Select(&lounges, query, ownerID)
	if err != nil {
		return nil, fmt.Errorf("failed to get lounges: %w", err)
	}
	return lounges, nil
}

// GetAllActiveLounges retrieves all active lounges (for public listing)
func (r *LoungeRepository) GetAllActiveLounges() ([]models.Lounge, error) {
	var lounges []models.Lounge
	query := `
		SELECT id, lounge_owner_id, lounge_name, description, address, state, country, 
		       postal_code, latitude, longitude, contact_phone, capacity, 
		       price_1_hour, price_2_hours, price_3_hours, price_until_bus, 
		       amenities, images, status, is_operational, average_rating, 
		       created_at, updated_at
		FROM lounges 
		WHERE status = 'approved' AND is_operational = true
		ORDER BY lounge_name
	`
	err := r.db.Select(&lounges, query)
	if err != nil {
		return nil, fmt.Errorf("failed to get active lounges: %w", err)
	}
	return lounges, nil
}

// GetAllLounges retrieves all lounges regardless of status or operational flag
func (r *LoungeRepository) GetAllLounges() ([]models.Lounge, error) {
	var lounges []models.Lounge
	query := `
		SELECT id, lounge_owner_id, lounge_name, description, address, state, country, 
			   postal_code, latitude, longitude, contact_phone, capacity, 
			   price_1_hour, price_2_hours, price_3_hours, price_until_bus, 
			   amenities, images, status, is_operational, average_rating, 
			   created_at, updated_at
		FROM lounges 
		ORDER BY lounge_name
	`

	err := r.db.Select(&lounges, query)
	if err != nil {
		return nil, fmt.Errorf("failed to get lounges: %w", err)
	}
	return lounges, nil
}

// GetLoungesByStatus retrieves all lounges with a specific status
func (r *LoungeRepository) GetLoungesByStatus(status string) ([]models.Lounge, error) {
	var lounges []models.Lounge
	query := `
		SELECT id, lounge_owner_id, lounge_name, description, address, state, country, 
		       postal_code, latitude, longitude, contact_phone, capacity, 
		       price_1_hour, price_2_hours, price_3_hours, price_until_bus, 
		       amenities, images, status, is_operational, average_rating, 
		       created_at, updated_at
		FROM lounges WHERE status = $1 ORDER BY created_at DESC
	`
	err := r.db.Select(&lounges, query, status)
	if err != nil {
		return nil, fmt.Errorf("failed to get lounges by status: %w", err)
	}
	return lounges, nil
}

// SearchActiveLounges retrieves active lounges with optional state filter and limit
func (r *LoungeRepository) SearchActiveLounges(state string, limit int) ([]models.Lounge, error) {
	var lounges []models.Lounge
	var args []interface{}
	argNum := 1

	query := `
		SELECT id, lounge_owner_id, lounge_name, description, address, state, country, 
		       postal_code, latitude, longitude, contact_phone, capacity, 
		       price_1_hour, price_2_hours, price_3_hours, price_until_bus, 
		       amenities, images, status, is_operational, average_rating, 
		       created_at, updated_at
		FROM lounges WHERE status = 'approved' AND is_operational = true
	`

	if state != "" {
		query += fmt.Sprintf(" AND LOWER(state) = LOWER($%d)", argNum)
		args = append(args, state)
		argNum++
	}

	// Add random ordering when limit is specified, otherwise order by name
	if limit > 0 {
		query += " ORDER BY RANDOM()"
		query += fmt.Sprintf(" LIMIT $%d", argNum)
		args = append(args, limit)
	} else {
		query += " ORDER BY lounge_name"
	}

	err := r.db.Select(&lounges, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to search active lounges: %w", err)
	}
	return lounges, nil
}

// SearchLounges retrieves lounges with optional state filter and limit without status filtering
func (r *LoungeRepository) SearchLounges(state string, limit int) ([]models.Lounge, error) {
	var lounges []models.Lounge
	var args []interface{}
	argNum := 1

	query := `
		SELECT id, lounge_owner_id, lounge_name, description, address, state, country, 
			   postal_code, latitude, longitude, contact_phone, capacity, 
			   price_1_hour, price_2_hours, price_3_hours, price_until_bus, 
			   amenities, images, status, is_operational, average_rating, 
			   created_at, updated_at
		FROM lounges
	`

	if state != "" {
		query += fmt.Sprintf(" WHERE LOWER(state) = LOWER($%d)", argNum)
		args = append(args, state)
		argNum++
	}

	if limit > 0 {
		query += " ORDER BY RANDOM()"
		query += fmt.Sprintf(" LIMIT $%d", argNum)
		args = append(args, limit)
	} else {
		query += " ORDER BY lounge_name"
	}

	err := r.db.Select(&lounges, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to search lounges: %w", err)
	}
	return lounges, nil
}

// GetLoungesByStopID retrieves all active lounges that serve a specific stop
// A lounge serves a stop if the stop is either stop_before_id or stop_after_id in lounge_routes
func (r *LoungeRepository) GetLoungesByStopID(stopID uuid.UUID) ([]models.Lounge, error) {
	var lounges []models.Lounge
	query := `
		SELECT DISTINCT l.id, l.lounge_owner_id, l.lounge_name, l.description, l.address, l.state, l.country, 
		       l.postal_code, l.latitude, l.longitude, l.contact_phone, l.capacity, 
		       l.price_1_hour, l.price_2_hours, l.price_3_hours, l.price_until_bus, 
		       l.amenities, l.images, l.status, l.is_operational, l.average_rating, 
		       l.created_at, l.updated_at
		FROM lounges l
		INNER JOIN lounge_routes lr ON l.id = lr.lounge_id
		WHERE l.status = 'approved' 
		  AND l.is_operational = true
		  AND (lr.stop_before_id = $1 OR lr.stop_after_id = $1)
		ORDER BY l.lounge_name
	`
	err := r.db.Select(&lounges, query, stopID)
	if err != nil {
		return nil, fmt.Errorf("failed to get lounges by stop: %w", err)
	}
	return lounges, nil
}

// GetLoungesByRouteID retrieves all active lounges that serve a specific route
func (r *LoungeRepository) GetLoungesByRouteID(routeID uuid.UUID) ([]models.Lounge, error) {
	var lounges []models.Lounge
	query := `
		SELECT DISTINCT l.id, l.lounge_owner_id, l.lounge_name, l.description, l.address, l.state, l.country, 
		       l.postal_code, l.latitude, l.longitude, l.contact_phone, l.capacity, 
		       l.price_1_hour, l.price_2_hours, l.price_3_hours, l.price_until_bus, 
		       l.amenities, l.images, l.status, l.is_operational, l.average_rating, 
		       l.created_at, l.updated_at
		FROM lounges l
		INNER JOIN lounge_routes lr ON l.id = lr.lounge_id
		WHERE l.status = 'approved' 
		  AND l.is_operational = true
		  AND lr.master_route_id = $1
		ORDER BY l.lounge_name
	`
	err := r.db.Select(&lounges, query, routeID)
	if err != nil {
		return nil, fmt.Errorf("failed to get lounges by route: %w", err)
	}
	return lounges, nil
}

// GetLoungesByMultipleRouteIDs retrieves active lounges that support ALL of the given routes.
// Uses repeated INNER JOINs on lounge_routes — one per route — so only lounges present
// in every route's lounge_routes records are returned (true intersection, not union).
// Results are ordered by lounge_name; the caller applies GPS proximity sorting.
func (r *LoungeRepository) GetLoungesByMultipleRouteIDs(routeIDs []uuid.UUID) ([]models.Lounge, error) {
	if len(routeIDs) == 0 {
		return []models.Lounge{}, nil
	}
	// Single-route fast path
	if len(routeIDs) == 1 {
		return r.GetLoungesByRouteID(routeIDs[0])
	}

	// Build repeated INNER JOINs — one per additional route ID
	// Each join ensures the lounge has a lounge_routes record for that route.
	joinClause := ""
	args := make([]interface{}, len(routeIDs))
	for i, id := range routeIDs {
		args[i] = id
		joinClause += fmt.Sprintf(
			"\n\t\tINNER JOIN lounge_routes lr%d ON l.id = lr%d.lounge_id AND lr%d.master_route_id = $%d",
			i+1, i+1, i+1, i+1,
		)
	}

	query := fmt.Sprintf(`
		SELECT DISTINCT l.id, l.lounge_owner_id, l.lounge_name, l.description, l.address, l.state, l.country, 
		       l.postal_code, l.latitude, l.longitude, l.contact_phone, l.capacity, 
		       l.price_1_hour, l.price_2_hours, l.price_3_hours, l.price_until_bus, 
		       l.amenities, l.images, l.status, l.is_operational, l.average_rating, 
		       l.created_at, l.updated_at
		FROM lounges l%s
		WHERE l.status = 'approved' 
		  AND l.is_operational = true
		ORDER BY l.lounge_name
	`, joinClause)

	var lounges []models.Lounge
	err := r.db.Select(&lounges, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to get lounges by multiple routes: %w", err)
	}
	return lounges, nil
}

// GetLoungesByRouteNearLocation retrieves active lounges that:
//  1. Are registered on [routeID] via lounge_routes (route support check), AND
//  2. Are within [radiusMeters] of the given GPS coordinates (Haversine proximity).
//
// Results are ordered nearest-first so the caller can take the top-N without
// additional sorting. This is the primary endpoint for Fix 3 (Kaduwela lounges
// not showing) because it avoids the name-match bottleneck entirely.
func (r *LoungeRepository) GetLoungesByRouteNearLocation(
	routeID uuid.UUID,
	lat, lng float64,
	radiusMeters float64,
) ([]models.Lounge, error) {
	const query = `
		WITH haversine AS (SELECT 6371000.0 AS erm)
		SELECT DISTINCT
		       l.id, l.lounge_owner_id, l.lounge_name, l.description, l.address, l.state, l.country,
		       l.postal_code, l.latitude, l.longitude, l.contact_phone, l.capacity,
		       l.price_1_hour, l.price_2_hours, l.price_3_hours, l.price_until_bus,
		       l.amenities, l.images, l.status, l.is_operational, l.average_rating,
		       l.created_at, l.updated_at,
		       -- Haversine distance in metres (used for ORDER BY; not returned as column)
		       erm * 2 * ASIN(SQRT(
		           POWER(SIN(RADIANS((l.latitude::double precision - $2) / 2)), 2) +
		           COS(RADIANS($2)) * COS(RADIANS(l.latitude::double precision)) *
		           POWER(SIN(RADIANS((l.longitude::double precision - $3) / 2)), 2)
		       )) AS dist_m
		FROM lounges l
		CROSS JOIN haversine
		INNER JOIN lounge_routes lr ON lr.lounge_id = l.id AND lr.master_route_id = $1
		WHERE l.status      = 'approved'
		  AND l.is_operational = true
		  AND l.latitude  IS NOT NULL
		  AND l.longitude IS NOT NULL
		  -- Haversine distance gate
		  AND erm * 2 * ASIN(SQRT(
		          POWER(SIN(RADIANS((l.latitude::double precision - $2) / 2)), 2) +
		          COS(RADIANS($2)) * COS(RADIANS(l.latitude::double precision)) *
		          POWER(SIN(RADIANS((l.longitude::double precision - $3) / 2)), 2)
		      )) <= $4
		ORDER BY dist_m ASC
	`

	// We need a custom scan type because dist_m is an extra computed column
	type loungeWithDist struct {
		models.Lounge
		DistM float64 `db:"dist_m"`
	}

	var rows []loungeWithDist
	if err := r.db.Select(&rows, query, routeID, lat, lng, radiusMeters); err != nil {
		return nil, fmt.Errorf("GetLoungesByRouteNearLocation: %w", err)
	}

	lounges := make([]models.Lounge, len(rows))
	for i, row := range rows {
		lounges[i] = row.Lounge
	}
	return lounges, nil
}

// GetLoungesNearStop retrieves lounges where passenger's stop is within N stops of the lounge's location
// The lounge is located between stop_before_id and stop_after_id on the route
// We check if the passenger's stop_order is within 'maxStopDistance' of either lounge stop
func (r *LoungeRepository) GetLoungesNearStop(masterRouteID uuid.UUID, passengerStopID uuid.UUID, maxStopDistance int) ([]models.Lounge, error) {
	var lounges []models.Lounge
	query := `
		WITH passenger_stop AS (
			-- Get the passenger's selected stop order
			SELECT stop_order 
			FROM master_route_stops 
			WHERE id = $2 AND master_route_id = $1
		),
		lounge_stops AS (
			-- Get lounges on this route with their stop orders
			SELECT 
				lr.lounge_id,
				mrs_before.stop_order as stop_before_order,
				mrs_after.stop_order as stop_after_order
			FROM lounge_routes lr
			LEFT JOIN master_route_stops mrs_before ON lr.stop_before_id = mrs_before.id
			LEFT JOIN master_route_stops mrs_after ON lr.stop_after_id = mrs_after.id
			WHERE lr.master_route_id = $1
		)
		SELECT DISTINCT l.id, l.lounge_owner_id, l.lounge_name, l.description, l.address, l.state, l.country, 
		       l.postal_code, l.latitude, l.longitude, l.contact_phone, l.capacity, 
		       l.price_1_hour, l.price_2_hours, l.price_3_hours, l.price_until_bus, 
		       l.amenities, l.images, l.status, l.is_operational, l.average_rating, 
		       l.created_at, l.updated_at
		FROM lounges l
		INNER JOIN lounge_stops ls ON l.id = ls.lounge_id
		CROSS JOIN passenger_stop ps
		WHERE l.status = 'approved' 
		  AND l.is_operational = true
		  AND (
		      -- Passenger stop is within N stops of stop_before
		      ABS(ps.stop_order - COALESCE(ls.stop_before_order, 0)) <= $3
		      OR
		      -- Passenger stop is within N stops of stop_after  
		      ABS(ps.stop_order - COALESCE(ls.stop_after_order, 0)) <= $3
		  )
		ORDER BY l.lounge_name
	`
	err := r.db.Select(&lounges, query, masterRouteID, passengerStopID, maxStopDistance)
	if err != nil {
		return nil, fmt.Errorf("failed to get lounges near stop: %w", err)
	}
	return lounges, nil
}

// cityLoungeRadiusMeters is how far a lounge may be from the passenger's stop: a
// short ride away. It is a strict limit, never widened when nothing is found.
const cityLoungeRadiusMeters = 3000.0

// CityLoungeScope says which routes the passenger's trip runs on. The zero value
// means the caller did not say (older app versions), so every active route counts.
type CityLoungeScope struct {
	RouteIDs []uuid.UUID // master route IDs
	TripID   *uuid.UUID  // scheduled trip whose route counts too
}

// GetLoungesByCity retrieves active lounges by city or stop name, for when the
// caller has no GPS position: the matching stop stands in for the pickup point.
//
// A lounge is returned only when it is registered on one of the trip's routes and is
// within 3 km of a matching stop on that same route. Lounges and stops without
// coordinates are left out, because the distance cannot be checked.
//
// Stop names are matched ignoring case and punctuation. Exact matches win; only when
// there are none do names that start with the other count ("Colombo" and "Colombo
// Fort"). master_routes.origin_city and destination_city are not used: some routes'
// first or last stop is in another city ("Colombo - Galle" starts at Ambalangoda).
func (r *LoungeRepository) GetLoungesByCity(city string, scope CityLoungeScope) ([]models.Lounge, error) {
	const query = `
		WITH input AS (
			SELECT TRIM(REGEXP_REPLACE(LOWER($1::text), '[[:punct:][:space:]]+', ' ', 'g')) AS city
		),
		trip_routes AS (
			SELECT UNNEST($3::uuid[]) AS route_id
			UNION
			SELECT COALESCE(bor.master_route_id, rp.master_route_id)
			FROM scheduled_trips st
			LEFT JOIN bus_owner_routes bor ON bor.id = st.bus_owner_route_id
			LEFT JOIN route_permits rp ON rp.id = st.permit_id
			WHERE st.id = $4::uuid
		),
		stops AS (
			SELECT s.master_route_id, s.latitude::double precision AS lat, s.longitude::double precision AS lng,
			       TRIM(REGEXP_REPLACE(LOWER(s.stop_name), '[[:punct:][:space:]]+', ' ', 'g')) AS name
			FROM master_route_stops s
			INNER JOIN master_routes mr ON mr.id = s.master_route_id
			WHERE mr.is_active = true
			  AND s.latitude IS NOT NULL
			  AND s.longitude IS NOT NULL
			  AND ($5::boolean = false OR s.master_route_id IN (SELECT route_id FROM trip_routes))
		),
		ranked AS (
			SELECT s.*, CASE WHEN s.name = i.city THEN 0 ELSE 1 END AS match_rank
			FROM stops s
			CROSS JOIN input i
			WHERE i.city <> '' AND s.name <> ''
			  AND (s.name = i.city
			       OR STARTS_WITH(s.name, i.city || ' ')
			       OR STARTS_WITH(i.city, s.name || ' '))
		),
		city_stops AS (
			SELECT * FROM ranked WHERE match_rank = (SELECT MIN(match_rank) FROM ranked)
		)
		SELECT l.id, l.lounge_owner_id, l.lounge_name, l.description, l.address, l.state, l.country,
		       l.postal_code, l.latitude, l.longitude, l.contact_phone, l.capacity,
		       l.price_1_hour, l.price_2_hours, l.price_3_hours, l.price_until_bus,
		       l.amenities, l.images, l.status, l.is_operational, l.average_rating,
		       l.created_at, l.updated_at
		FROM lounges l
		WHERE l.status = 'approved'
		  AND l.is_operational = true
		  AND l.latitude IS NOT NULL
		  AND l.longitude IS NOT NULL
		  AND EXISTS (
		      SELECT 1
		      FROM lounge_routes lr
		      INNER JOIN city_stops cs ON cs.master_route_id = lr.master_route_id
		      WHERE lr.lounge_id = l.id
		        AND 6371000.0 * 2 * ASIN(SQRT(LEAST(1.0,
		            POWER(SIN(RADIANS((l.latitude::double precision - cs.lat) / 2)), 2) +
		            COS(RADIANS(cs.lat)) * COS(RADIANS(l.latitude::double precision)) *
		            POWER(SIN(RADIANS((l.longitude::double precision - cs.lng) / 2)), 2)
		        ))) <= $2
		  )
		ORDER BY l.average_rating DESC NULLS LAST, l.price_1_hour ASC NULLS LAST, l.lounge_name
	`

	routeIDs := make([]string, len(scope.RouteIDs))
	for i, id := range scope.RouteIDs {
		routeIDs[i] = id.String()
	}
	var tripID *string
	if scope.TripID != nil {
		id := scope.TripID.String()
		tripID = &id
	}
	scoped := len(routeIDs) > 0 || tripID != nil

	var lounges []models.Lounge
	err := r.db.Select(&lounges, query, city, cityLoungeRadiusMeters, pq.Array(routeIDs), tripID, scoped)
	if err != nil {
		return nil, fmt.Errorf("failed to get lounges by city: %w", err)
	}
	return lounges, nil
}

// GetDistinctStates retrieves all distinct states from active lounges
func (r *LoungeRepository) GetDistinctStates() ([]string, error) {
	var states []string
	query := `
		SELECT DISTINCT state FROM lounges 
		WHERE status = 'approved' AND is_operational = true AND state IS NOT NULL AND state != ''
		ORDER BY state
	`
	err := r.db.Select(&states, query)
	if err != nil {
		return nil, fmt.Errorf("failed to get distinct states: %w", err)
	}
	return states, nil
}

// UpdateLounge updates lounge information
func (r *LoungeRepository) UpdateLounge(
	id uuid.UUID,
	loungeName string,
	address string,
	contactPhone string,
	latitude *string,
	longitude *string,
	capacity *int,
	price1Hour *string,
	price2Hours *string,
	price3Hours *string,
	priceUntilBus *string,
	amenities string,
	images string,
) error {
	query := `
		UPDATE lounges 
		SET 
			lounge_name = $1,
			address = $2,
			contact_phone = $3,
			latitude = $4,
			longitude = $5,
			capacity = $6,
			price_1_hour = $7,
			price_2_hours = $8,
			price_3_hours = $9,
			price_until_bus = $10,
			amenities = $11,
			images = $12,
			updated_at = NOW()
		WHERE id = $13
	`

	result, err := r.db.Exec(
		query,
		loungeName,
		address,
		contactPhone,
		latitude,
		longitude,
		capacity,
		price1Hour,
		price2Hours,
		price3Hours,
		priceUntilBus,
		amenities,
		images,
		id,
	)

	if err != nil {
		return fmt.Errorf("failed to update lounge: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rows == 0 {
		return fmt.Errorf("lounge not found")
	}

	return nil
}

// UpdateLoungeStatus updates lounge status
func (r *LoungeRepository) UpdateLoungeStatus(id uuid.UUID, status string) error {
	query := `
		UPDATE lounges 
		SET 
			status = $1,
			updated_at = NOW()
		WHERE id = $2
	`

	_, err := r.db.Exec(query, status, id)
	if err != nil {
		return fmt.Errorf("failed to update lounge status: %w", err)
	}

	return nil
}

// DeleteLounge deletes a lounge
func (r *LoungeRepository) DeleteLounge(id uuid.UUID) error {
	query := `DELETE FROM lounges WHERE id = $1`
	_, err := r.db.Exec(query, id)
	if err != nil {
		return fmt.Errorf("failed to delete lounge: %w", err)
	}
	return nil
}

// GetPendingLounges retrieves all lounges pending approval
func (r *LoungeRepository) GetPendingLounges(limit int, offset int) ([]models.Lounge, error) {
	var lounges []models.Lounge
	query := `
		SELECT * FROM lounges 
		WHERE status = 'pending'
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`
	err := r.db.Select(&lounges, query, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("failed to get pending lounges: %w", err)
	}
	return lounges, nil
}

// GetLoungeTransportOptions returns active pickup locations with prices for a lounge.
func (r *LoungeRepository) GetLoungeTransportOptions(loungeID uuid.UUID) ([]models.LoungeTransportOption, error) {
	log.Printf("DEBUG: Querying transport options for lounge %s", loungeID)
	query := `
		SELECT
			ltl.id AS location_id,
			ltl.location,
			ltl.latitude,
			ltl.longitude,
			ltl.est_duration AS est_duration_minutes,
			ltl.distance AS distance_km,
			COALESCE(ltlp.three_wheeler_price, 0)::double precision AS three_wheeler_price,
			COALESCE(ltlp.car_price, 0)::double precision AS car_price,
			COALESCE(ltlp.van_price, 0)::double precision AS van_price
		FROM lounge_transport_locations ltl
		LEFT JOIN lounge_transport_location_prices ltlp
			ON ltlp.lounge_id = ltl.lounge_id AND ltlp.location_id = ltl.id
		WHERE ltl.lounge_id = $1
			AND ltl.status = 'active'
		ORDER BY ltl.location ASC
	`
	var rows []loungeTransportScanRow
	if err := r.db.Select(&rows, query, loungeID); err != nil {
		return nil, fmt.Errorf("failed to get lounge transport options: %w", err)
	}
	out := make([]models.LoungeTransportOption, 0, len(rows))
	for _, row := range rows {
		opt := models.LoungeTransportOption{
			LocationID:        row.LocationID,
			Location:          row.Location,
			Latitude:          row.Latitude,
			Longitude:         row.Longitude,
			ThreeWheelerPrice: row.ThreeWheelerPrice,
			CarPrice:          row.CarPrice,
			VanPrice:          row.VanPrice,
		}
		if row.EstDuration.Valid {
			v := int(row.EstDuration.Int64)
			opt.EstDurationMins = &v
		}
		if row.DistanceKm.Valid {
			v := row.DistanceKm.Float64
			opt.DistanceKm = &v
		}
		out = append(out, opt)
	}
	return out, nil
}

// GetLoungeTransportBufferMins returns the buffer minutes from lounge_transport_settings table.
func (r *LoungeRepository) GetLoungeTransportBufferMins() (int, error) {
	var bufferMins int
	query := `SELECT buffer_minutes FROM lounge_transport_settings LIMIT 1`
	err := r.db.Get(&bufferMins, query)
	if err != nil {
		log.Printf("Warning: Failed to fetch transport buffer minutes: %v. Using default of 15.", err)
		return 15, nil
	}
	return bufferMins, nil
}
