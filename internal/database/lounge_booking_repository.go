package database

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// LoungeBookingRepository handles lounge booking database operations
type LoungeBookingRepository struct {
	db *sqlx.DB
}

// NewLoungeBookingRepository creates a new lounge booking repository
func NewLoungeBookingRepository(db *sqlx.DB) *LoungeBookingRepository {
	return &LoungeBookingRepository{db: db}
}

// GenerateLoungeBookingQR generates a unique QR code for lounge booking
// Format: LQ-YYYYMMDDHHMMSS-XXXXXXXX (8 char alphanumeric)
// Example: LQ-20251206143022-A1B2C3D4
func (r *LoungeBookingRepository) GenerateLoungeBookingQR() (string, error) {
	for attempts := 0; attempts < 10; attempts++ {
		// Generate 8 random bytes and take first 8 hex chars
		randomBytes := make([]byte, 4)
		if _, err := rand.Read(randomBytes); err != nil {
			return "", fmt.Errorf("failed to generate random bytes: %w", err)
		}
		randomStr := strings.ToUpper(hex.EncodeToString(randomBytes))

		timestampStr := time.Now().Format("20060102150405")
		qrData := fmt.Sprintf("LQ-%s-%s", timestampStr, randomStr)

		// Check if exists
		var count int
		err := r.db.Get(&count, `SELECT COUNT(*) FROM lounge_bookings WHERE qr_code_data = $1`, qrData)
		if err != nil {
			return "", fmt.Errorf("failed to check QR uniqueness: %w", err)
		}

		if count == 0 {
			return qrData, nil
		}
	}

	return "", fmt.Errorf("failed to generate unique lounge QR code after 10 attempts")
}

// ============================================================================
// MARKETPLACE CATEGORIES
// ============================================================================

// GetAllCategories returns all active marketplace categories
func (r *LoungeBookingRepository) GetAllCategories() ([]models.LoungeMarketplaceCategory, error) {
	query := `
		SELECT id, name, description, icon_name, icon_url, parent_category_id, 
		       display_order, is_active, created_at, updated_at
		FROM lounge_marketplace_categories
		WHERE is_active = TRUE
		ORDER BY display_order ASC
	`

	rows, err := r.db.Queryx(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var categories []models.LoungeMarketplaceCategory
	for rows.Next() {
		var c models.LoungeMarketplaceCategory
		var description, iconName, iconURL sql.NullString
		var parentCategoryID uuid.NullUUID

		err := rows.Scan(
			&c.ID, &c.Name, &description, &iconName, &iconURL, &parentCategoryID,
			&c.DisplayOrder, &c.IsActive, &c.CreatedAt, &c.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}

		if description.Valid {
			c.Description = &description.String
		}
		if iconName.Valid {
			c.IconName = &iconName.String
		}
		if iconURL.Valid {
			c.IconURL = &iconURL.String
		}
		if parentCategoryID.Valid {
			c.ParentCategoryID = &parentCategoryID.UUID
		}

		categories = append(categories, c)
	}

	return categories, nil
}

// ============================================================================
// LOUNGE PRODUCTS
// ============================================================================

// GetProductsByLoungeID returns all available products for a lounge
func (r *LoungeBookingRepository) GetProductsByLoungeID(loungeID uuid.UUID) ([]models.LoungeProduct, error) {
	var products []models.LoungeProduct
	query := `
		SELECT 
			p.id, p.lounge_id, p.category_id, p.name, p.description, 
			p.product_type, p.price, p.discounted_price, p.image_url, p.thumbnail_url,
			p.stock_status, p.stock_quantity, p.is_available, p.is_pre_orderable,
			p.available_from, p.available_until, p.available_days,
			p.service_duration_minutes, p.is_vegetarian, p.is_vegan, p.is_halal,
			p.allergens, p.calories, p.display_order, p.is_featured, p.tags,
			p.average_rating, p.total_reviews, p.is_active,
			p.created_at, p.updated_at,
			c.name as category_name
		FROM lounge_products p
		LEFT JOIN lounge_marketplace_categories c ON p.category_id = c.id
		WHERE p.lounge_id = $1 AND COALESCE(p.is_active, TRUE) = TRUE AND (COALESCE(p.is_available, TRUE) = TRUE OR COALESCE(p.is_pre_orderable, FALSE) = TRUE)
		ORDER BY COALESCE(c.display_order, 999), p.display_order ASC
	`

	rows, err := r.db.Queryx(query, loungeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var p models.LoungeProduct
		var categoryName sql.NullString
		var stockStatus, productType string
		var tags, availableDays, allergens []string

		// Use sql.Null* types for scanning, then convert to pointers
		var description, discountedPrice, imageURL, thumbnailURL sql.NullString
		var availableFrom, availableUntil, averageRating sql.NullString
		var serviceDurationMinutes, stockQuantity, calories sql.NullInt64

		err := rows.Scan(
			&p.ID, &p.LoungeID, &p.CategoryID, &p.Name, &description,
			&productType, &p.Price, &discountedPrice, &imageURL, &thumbnailURL,
			&stockStatus, &stockQuantity, &p.IsAvailable, &p.IsPreOrderable,
			&availableFrom, &availableUntil, pq.Array(&availableDays),
			&serviceDurationMinutes, &p.IsVegetarian, &p.IsVegan, &p.IsHalal,
			pq.Array(&allergens), &calories, &p.DisplayOrder, &p.IsFeatured, pq.Array(&tags),
			&averageRating, &p.TotalReviews, &p.IsActive,
			&p.CreatedAt, &p.UpdatedAt, &categoryName,
		)
		if err != nil {
			return nil, err
		}

		// Convert sql.Null* to pointers
		if description.Valid {
			p.Description = &description.String
		}
		if discountedPrice.Valid {
			p.DiscountedPrice = &discountedPrice.String
		}
		if imageURL.Valid {
			p.ImageURL = &imageURL.String
		}
		if thumbnailURL.Valid {
			p.ThumbnailURL = &thumbnailURL.String
		}
		if stockQuantity.Valid {
			val := int(stockQuantity.Int64)
			p.StockQuantity = &val
		}
		if serviceDurationMinutes.Valid {
			val := int(serviceDurationMinutes.Int64)
			p.ServiceDurationMinutes = &val
		}
		if availableFrom.Valid {
			p.AvailableFrom = &availableFrom.String
		}
		if availableUntil.Valid {
			p.AvailableUntil = &availableUntil.String
		}
		if calories.Valid {
			val := int(calories.Int64)
			p.Calories = &val
		}
		if averageRating.Valid {
			p.AverageRating = &averageRating.String
		}

		p.StockStatus = models.LoungeProductStockStatus(stockStatus)
		p.ProductType = models.LoungeProductType(productType)
		p.Tags = tags
		p.AvailableDays = availableDays
		p.Allergens = allergens
		if categoryName.Valid {
			p.CategoryName = categoryName.String
		}
		products = append(products, p)
	}

	// Fetch special packages for this lounge from lounge_special_packages
	pkgQuery := `
		SELECT 
			id, lounge_id, package_name, description, price::text, image_url,
			is_active, pax, transport_status, transport_mode::text,
			"meal-status", "breakfast-status", "lunch-status", "evening-snack-status", "dinner-status",
			created_at, updated_at
		FROM lounge_special_packages
		WHERE lounge_id = $1 AND COALESCE(is_active, TRUE) = TRUE
		ORDER BY created_at DESC
	`

	pkgRows, err := r.db.Queryx(pkgQuery, loungeID)
	if err == nil {
		defer pkgRows.Close()
		for pkgRows.Next() {
			var (
				pkgID, pkgLoungeID                                             uuid.UUID
				pkgName, priceStr                                              string
				desc, imgURL                                                   sql.NullString
				isActive                                                       bool
				pax                                                            sql.NullInt64
				transportStatus                                                sql.NullBool
				transportMode                                                  sql.NullString
				mealStatus, bfStatus, lunchStatus, evSnackStatus, dinnerStatus sql.NullBool
				createdAt, updatedAt                                           time.Time
			)

			scanErr := pkgRows.Scan(
				&pkgID, &pkgLoungeID, &pkgName, &desc, &priceStr, &imgURL,
				&isActive, &pax, &transportStatus, &transportMode,
				&mealStatus, &bfStatus, &lunchStatus, &evSnackStatus, &dinnerStatus,
				&createdAt, &updatedAt,
			)
			if scanErr != nil {
				log.Printf("WARN: Failed to scan special package row: %v", scanErr)
				continue
			}

			pkgProduct := models.LoungeProduct{
				ID:             pkgID,
				LoungeID:       pkgLoungeID,
				Name:           pkgName,
				ProductType:    models.LoungeProductTypePackage,
				Price:          priceStr,
				StockStatus:    models.LoungeProductStockStatusInStock,
				IsAvailable:    isActive,
				IsPreOrderable: true,
				IsActive:       isActive,
				CategoryName:   "Special Packages",
				CreatedAt:      createdAt,
				UpdatedAt:      updatedAt,
			}
			if desc.Valid {
				pkgProduct.Description = &desc.String
			}
			if imgURL.Valid {
				pkgProduct.ImageURL = &imgURL.String
			}
			if pax.Valid {
				paxVal := int(pax.Int64)
				pkgProduct.PaxCount = &paxVal
			}
			if transportMode.Valid && transportMode.String != "" {
				pkgProduct.TransportMode = &transportMode.String
			}
			if transportStatus.Valid {
				statusStr := "unavailable"
				if transportStatus.Bool {
					statusStr = "available"
				}
				pkgProduct.TransportStatus = &statusStr
			}

			meals := make(map[string]bool)
			if bfStatus.Valid && bfStatus.Bool {
				meals["breakfast"] = true
			}
			if lunchStatus.Valid && lunchStatus.Bool {
				meals["lunch"] = true
			}
			if evSnackStatus.Valid && evSnackStatus.Bool {
				meals["evening_snack"] = true
			}
			if dinnerStatus.Valid && dinnerStatus.Bool {
				meals["dinner"] = true
			}
			if len(meals) > 0 {
				pkgProduct.MealInclusions = meals
			}

			products = append(products, pkgProduct)
		}
	} else {
		log.Printf("WARN: Failed to query special packages for lounge %s: %v", loungeID, err)
	}

	return products, nil
}

// GetProductByID returns a product by ID
func (r *LoungeBookingRepository) GetProductByID(productID uuid.UUID) (*models.LoungeProduct, error) {
	var p models.LoungeProduct
	query := `
		SELECT 
			p.id, p.lounge_id, p.category_id, p.name, p.description, 
			p.product_type, p.price, p.discounted_price, p.image_url, p.thumbnail_url,
			-- The three flags are nullable; default them as GetProductsByLoungeID does
			p.stock_status, p.stock_quantity, COALESCE(p.is_available, TRUE), COALESCE(p.is_pre_orderable, FALSE),
			p.available_from, p.available_until, p.available_days,
			p.service_duration_minutes, p.is_vegetarian, p.is_vegan, p.is_halal,
			p.allergens, p.calories, p.display_order, p.is_featured, p.tags,
			p.average_rating, p.total_reviews, COALESCE(p.is_active, TRUE),
			p.created_at, p.updated_at,
			c.name as category_name
		FROM lounge_products p
		LEFT JOIN lounge_marketplace_categories c ON p.category_id = c.id
		WHERE p.id = $1
	`

	// Scan with proper type handling
	var description, discountedPrice, imageURL, thumbnailURL sql.NullString
	var availableFrom, availableUntil, averageRating sql.NullString
	var serviceDurationMinutes, stockQuantity, calories sql.NullInt64
	var tags, availableDays, allergens []string
	var stockStatus, productType string
	var categoryName sql.NullString

	err := r.db.QueryRow(query, productID).Scan(
		&p.ID, &p.LoungeID, &p.CategoryID, &p.Name, &description,
		&productType, &p.Price, &discountedPrice, &imageURL, &thumbnailURL,
		&stockStatus, &stockQuantity, &p.IsAvailable, &p.IsPreOrderable,
		&availableFrom, &availableUntil, pq.Array(&availableDays),
		&serviceDurationMinutes, &p.IsVegetarian, &p.IsVegan, &p.IsHalal,
		pq.Array(&allergens), &calories, &p.DisplayOrder, &p.IsFeatured, pq.Array(&tags),
		&averageRating, &p.TotalReviews, &p.IsActive,
		&p.CreatedAt, &p.UpdatedAt,
		&categoryName,
	)

	if err == sql.ErrNoRows {
		return r.GetSpecialPackageByID(productID)
	}
	if err != nil {
		return nil, err
	}

	// Convert nullable fields to pointers
	if description.Valid {
		p.Description = &description.String
	}
	if discountedPrice.Valid {
		p.DiscountedPrice = &discountedPrice.String
	}
	if imageURL.Valid {
		p.ImageURL = &imageURL.String
	}
	if thumbnailURL.Valid {
		p.ThumbnailURL = &thumbnailURL.String
	}
	if stockQuantity.Valid {
		val := int(stockQuantity.Int64)
		p.StockQuantity = &val
	}
	if serviceDurationMinutes.Valid {
		val := int(serviceDurationMinutes.Int64)
		p.ServiceDurationMinutes = &val
	}
	if availableFrom.Valid {
		p.AvailableFrom = &availableFrom.String
	}
	if availableUntil.Valid {
		p.AvailableUntil = &availableUntil.String
	}
	if calories.Valid {
		val := int(calories.Int64)
		p.Calories = &val
	}
	if averageRating.Valid {
		p.AverageRating = &averageRating.String
	}

	// Set ENUM types and other fields
	p.StockStatus = models.LoungeProductStockStatus(stockStatus)
	p.ProductType = models.LoungeProductType(productType)
	p.Tags = tags
	p.AvailableDays = availableDays
	p.Allergens = allergens
	if categoryName.Valid {
		p.CategoryName = categoryName.String
	}

	return &p, nil
}

// GetSpecialPackageByID returns a special package by ID mapped to a LoungeProduct
func (r *LoungeBookingRepository) GetSpecialPackageByID(packageID uuid.UUID) (*models.LoungeProduct, error) {
	pkgQuery := `
		SELECT 
			id, lounge_id, package_name, description, price::text, image_url,
			is_active, pax, transport_status, transport_mode::text,
			"meal-status", "breakfast-status", "lunch-status", "evening-snack-status", "dinner-status",
			created_at, updated_at
		FROM lounge_special_packages
		WHERE id = $1
	`
	var (
		pkgID, pkgLoungeID                                             uuid.UUID
		pkgName, priceStr                                              string
		desc, imgURL                                                   sql.NullString
		isActive                                                       bool
		pax                                                            sql.NullInt64
		transportStatus                                                sql.NullBool
		transportMode                                                  sql.NullString
		mealStatus, bfStatus, lunchStatus, evSnackStatus, dinnerStatus sql.NullBool
		createdAt, updatedAt                                           time.Time
	)

	err := r.db.QueryRow(pkgQuery, packageID).Scan(
		&pkgID, &pkgLoungeID, &pkgName, &desc, &priceStr, &imgURL,
		&isActive, &pax, &transportStatus, &transportMode,
		&mealStatus, &bfStatus, &lunchStatus, &evSnackStatus, &dinnerStatus,
		&createdAt, &updatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	pkgProduct := &models.LoungeProduct{
		ID:             pkgID,
		LoungeID:       pkgLoungeID,
		Name:           pkgName,
		ProductType:    models.LoungeProductTypePackage,
		Price:          priceStr,
		StockStatus:    models.LoungeProductStockStatusInStock,
		IsAvailable:    isActive,
		IsPreOrderable: true,
		IsActive:       isActive,
		CategoryName:   "Special Packages",
		CreatedAt:      createdAt,
		UpdatedAt:      updatedAt,
	}
	if desc.Valid {
		pkgProduct.Description = &desc.String
	}
	if imgURL.Valid {
		pkgProduct.ImageURL = &imgURL.String
	}
	if pax.Valid {
		paxVal := int(pax.Int64)
		pkgProduct.PaxCount = &paxVal
	}
	if transportMode.Valid && transportMode.String != "" {
		pkgProduct.TransportMode = &transportMode.String
	}
	if transportStatus.Valid {
		statusStr := "unavailable"
		if transportStatus.Bool {
			statusStr = "available"
		}
		pkgProduct.TransportStatus = &statusStr
	}

	meals := make(map[string]bool)
	if bfStatus.Valid && bfStatus.Bool {
		meals["breakfast"] = true
	}
	if lunchStatus.Valid && lunchStatus.Bool {
		meals["lunch"] = true
	}
	if evSnackStatus.Valid && evSnackStatus.Bool {
		meals["evening_snack"] = true
	}
	if dinnerStatus.Valid && dinnerStatus.Bool {
		meals["dinner"] = true
	}
	if len(meals) > 0 {
		pkgProduct.MealInclusions = meals
	}

	return pkgProduct, nil
}

// CreateProduct creates a new product for a lounge
func (r *LoungeBookingRepository) CreateProduct(product *models.LoungeProduct) error {
	product.ID = uuid.New()
	product.CreatedAt = time.Now()
	product.UpdatedAt = time.Now()

	// Set defaults
	if product.StockStatus == "" {
		product.StockStatus = models.LoungeProductStockStatusInStock
	}
	if product.ProductType == "" {
		product.ProductType = models.LoungeProductTypeProduct
	}
	product.IsActive = true

	query := `
		INSERT INTO lounge_products (
			id, lounge_id, category_id, name, description, product_type,
			price, discounted_price, image_url, thumbnail_url,
			stock_status, stock_quantity, is_available, is_pre_orderable,
			available_from, available_until, available_days,
			service_duration_minutes, is_vegetarian, is_vegan, is_halal,
			allergens, calories, display_order, is_featured, tags,
			is_active, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10,
			$11, $12, $13, $14, $15, $16, $17, $18, $19, $20,
			$21, $22, $23, $24, $25, $26, $27, $28, $29
		)
	`
	_, err := r.db.Exec(query,
		product.ID, product.LoungeID, product.CategoryID, product.Name, product.Description, product.ProductType,
		product.Price, product.DiscountedPrice, product.ImageURL, product.ThumbnailURL,
		product.StockStatus, product.StockQuantity, product.IsAvailable, product.IsPreOrderable,
		product.AvailableFrom, product.AvailableUntil, pq.Array(product.AvailableDays),
		product.ServiceDurationMinutes, product.IsVegetarian, product.IsVegan, product.IsHalal,
		pq.Array(product.Allergens), product.Calories, product.DisplayOrder, product.IsFeatured, pq.Array(product.Tags),
		product.IsActive, product.CreatedAt, product.UpdatedAt,
	)
	return err
}

// UpdateProduct updates a product
func (r *LoungeBookingRepository) UpdateProduct(product *models.LoungeProduct) error {
	product.UpdatedAt = time.Now()
	query := `
		UPDATE lounge_products
		SET category_id = $2, name = $3, description = $4, product_type = $5,
		    price = $6, discounted_price = $7, image_url = $8, thumbnail_url = $9,
		    stock_status = $10, stock_quantity = $11, is_available = $12, is_pre_orderable = $13,
		    available_from = $14, available_until = $15, available_days = $16,
		    service_duration_minutes = $17, is_vegetarian = $18, is_vegan = $19, is_halal = $20,
		    allergens = $21, calories = $22, display_order = $23, is_featured = $24, tags = $25,
		    updated_at = $26
		WHERE id = $1
	`
	_, err := r.db.Exec(query,
		product.ID, product.CategoryID, product.Name, product.Description, product.ProductType,
		product.Price, product.DiscountedPrice, product.ImageURL, product.ThumbnailURL,
		product.StockStatus, product.StockQuantity, product.IsAvailable, product.IsPreOrderable,
		product.AvailableFrom, product.AvailableUntil, pq.Array(product.AvailableDays),
		product.ServiceDurationMinutes, product.IsVegetarian, product.IsVegan, product.IsHalal,
		pq.Array(product.Allergens), product.Calories, product.DisplayOrder, product.IsFeatured, pq.Array(product.Tags),
		product.UpdatedAt,
	)
	return err
}

// DeleteProduct soft-deletes a product (sets is_available = false)
func (r *LoungeBookingRepository) DeleteProduct(productID uuid.UUID) error {
	query := `UPDATE lounge_products SET is_available = FALSE, updated_at = NOW() WHERE id = $1`
	_, err := r.db.Exec(query, productID)
	return err
}

// ============================================================================
// LOUNGE BOOKINGS
// ============================================================================

// CreateLoungeBooking creates a new lounge booking with guests and pre-orders
func (r *LoungeBookingRepository) CreateLoungeBooking(
	booking *models.LoungeBooking,
	guests []models.LoungeBookingGuest,
	preOrders []models.LoungeBookingPreOrder,
) (*models.LoungeBooking, error) {
	tx, err := r.db.Beginx()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Generate booking reference and ID
	booking.ID = uuid.New()
	booking.BookingReference = models.GenerateLoungeBookingReference()
	booking.Status = models.LoungeBookingStatusPending
	booking.PaymentStatus = models.LoungePaymentPending
	booking.CreatedAt = time.Now()
	booking.UpdatedAt = time.Now()

	// Generate QR code for lounge booking
	qrCode, err := r.GenerateLoungeBookingQR()
	if err != nil {
		return nil, fmt.Errorf("failed to generate QR code: %w", err)
	}
	booking.QRCodeData = &qrCode
	now := time.Now()
	booking.QRGeneratedAt = &now

	// Insert booking
	bookingQuery := `
		INSERT INTO lounge_bookings (
			id, booking_reference, user_id, lounge_id, master_booking_id, bus_booking_id,
			booking_type, scheduled_arrival, scheduled_departure, 
			number_of_guests, pricing_type, price_per_guest, base_price, pre_order_total, 
			discount_amount, total_amount, status, payment_status,
			lounge_name, lounge_address, lounge_phone,
			primary_guest_name, primary_guest_phone, promo_code, special_requests,
			qr_code_data, qr_generated_at,
			created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29
		)
	`
	_, err = tx.Exec(bookingQuery,
		booking.ID, booking.BookingReference, booking.UserID, booking.LoungeID,
		booking.MasterBookingID, booking.BusBookingID, booking.BookingType,
		booking.ScheduledArrival, booking.ScheduledDeparture,
		booking.NumberOfGuests, booking.PricingType, booking.PricePerGuest, booking.BasePrice,
		booking.PreOrderTotal, booking.DiscountAmount, booking.TotalAmount,
		booking.Status, booking.PaymentStatus,
		booking.LoungeName, booking.LoungeAddress, booking.LoungePhone,
		booking.PrimaryGuestName, booking.PrimaryGuestPhone, booking.PromoCode, booking.SpecialRequests,
		booking.QRCodeData, booking.QRGeneratedAt,
		booking.CreatedAt, booking.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to insert booking: %w", err)
	}

	// Insert guests
	guestQuery := `
		INSERT INTO lounge_booking_guests (id, lounge_booking_id, guest_name, guest_phone, is_primary_guest, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`
	for i := range guests {
		guests[i].ID = uuid.New()
		guests[i].LoungeBookingID = booking.ID
		guests[i].CreatedAt = time.Now()

		_, err = tx.Exec(guestQuery,
			guests[i].ID, guests[i].LoungeBookingID, guests[i].GuestName,
			guests[i].GuestPhone, guests[i].IsPrimaryGuest, guests[i].CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to insert guest: %w", err)
		}
	}

	// Insert pre-orders
	preOrderQuery := `
		INSERT INTO lounge_booking_pre_orders (id, lounge_booking_id, product_id, product_name, product_type, product_image_url, quantity, unit_price, total_price, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`
	for i := range preOrders {
		preOrders[i].ID = uuid.New()
		preOrders[i].LoungeBookingID = booking.ID
		preOrders[i].CreatedAt = time.Now()

		_, err = tx.Exec(preOrderQuery,
			preOrders[i].ID, preOrders[i].LoungeBookingID, preOrders[i].ProductID,
			preOrders[i].ProductName, preOrders[i].ProductType, preOrders[i].ProductImageURL,
			preOrders[i].Quantity, preOrders[i].UnitPrice,
			preOrders[i].TotalPrice, preOrders[i].CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to insert pre-order: %w", err)
		}
	}

	if err = tx.Commit(); err != nil {
		return nil, err
	}

	booking.Guests = guests
	booking.PreOrders = preOrders
	return booking, nil
}

// GetLoungeBookingByID returns a booking by ID with guests and pre-orders
func (r *LoungeBookingRepository) GetLoungeBookingByID(bookingID uuid.UUID) (*models.LoungeBooking, error) {
	var booking models.LoungeBooking
	query := `
		SELECT 
			lb.id, lb.booking_reference, lb.user_id, lb.lounge_id, lb.master_booking_id, lb.bus_booking_id,
			lb.booking_type, lb.scheduled_arrival, lb.scheduled_departure, lb.actual_arrival, lb.actual_departure,
			lb.number_of_guests, lb.pricing_type, lb.base_price, lb.pre_order_total,
			lb.discount_amount, lb.total_amount, lb.status, lb.payment_status,
			lb.primary_guest_name, lb.primary_guest_phone, lb.promo_code, lb.special_requests,
			lb.internal_notes, lb.cancelled_at, lb.cancellation_reason, lb.created_at, lb.updated_at,
			lb.qr_code_data,
			l.lounge_name, l.address as lounge_address
		FROM lounge_bookings lb
		JOIN lounges l ON lb.lounge_id = l.id
		WHERE lb.id = $1
	`

	row := r.db.QueryRow(query, bookingID)
	err := row.Scan(
		&booking.ID, &booking.BookingReference, &booking.UserID, &booking.LoungeID,
		&booking.MasterBookingID, &booking.BusBookingID, &booking.BookingType,
		&booking.ScheduledArrival, &booking.ScheduledDeparture, &booking.ActualArrival, &booking.ActualDeparture,
		&booking.NumberOfGuests, &booking.PricingType, &booking.BasePrice, &booking.PreOrderTotal,
		&booking.DiscountAmount, &booking.TotalAmount, &booking.Status, &booking.PaymentStatus,
		&booking.PrimaryGuestName, &booking.PrimaryGuestPhone, &booking.PromoCode, &booking.SpecialRequests,
		&booking.InternalNotes, &booking.CancelledAt, &booking.CancellationReason, &booking.CreatedAt, &booking.UpdatedAt,
		&booking.QRCodeData,
		&booking.LoungeName, &booking.LoungeAddress,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan lounge booking %s: %w", bookingID, err)
	}

	// Get guests
	var guests []models.LoungeBookingGuest
	guestQuery := `
		SELECT id, lounge_booking_id, guest_name, guest_phone, is_primary_guest, checked_in_at, created_at
		FROM lounge_booking_guests
		WHERE lounge_booking_id = $1
		ORDER BY is_primary_guest DESC, created_at ASC
	`
	err = r.db.Select(&guests, guestQuery, bookingID)
	if err != nil {
		return nil, fmt.Errorf("failed to get guests for lounge booking %s: %w", bookingID, err)
	}
	booking.Guests = guests

	// Get pre-orders
	var preOrders []models.LoungeBookingPreOrder
	preOrderQuery := `
		SELECT id, lounge_booking_id, product_id, product_name, product_type, product_image_url, quantity, unit_price, total_price, created_at
		FROM lounge_booking_pre_orders
		WHERE lounge_booking_id = $1
		ORDER BY created_at ASC
	`
	err = r.db.Select(&preOrders, preOrderQuery, bookingID)
	if err != nil {
		return nil, fmt.Errorf("failed to get pre-orders for lounge booking %s: %w", bookingID, err)
	}
	booking.PreOrders = preOrders

	// Get in-lounge orders
	orders, oErr := r.GetOrdersByBookingID(bookingID)
	if oErr == nil && len(orders) > 0 {
		booking.Orders = orders
	}

	// Get transport bookings
	masterIDStr := ""
	if booking.MasterBookingID != nil {
		masterIDStr = booking.MasterBookingID.String()
	}
	legType := string(booking.BookingType)
	var transports []models.TransportBooking
	transportQuery := `
		SELECT 
			tb.id, tb.booking_id, tb.user_id, tb.lounge_id, tb.pickup_location_id,
			tb.vehicle_type, tb.vehicle_quantity, tb.transport_price, tb.transport_date, tb.transport_time,
			tb.estimated_duration_minutes, tb.booking_reference, tb.status, tb.payment_status,
			tb.payment_reference, tb.driver_id, tb.driver_assigned_at, tb.cancellation_reason,
			tb.refund_status, tb.refund_amount, tb.created_at, tb.updated_at,
			tb.lounge_transport_type,
			COALESCE(l.lounge_name, '') as lounge_name,
			COALESCE(ptl.location, '') as pickup_location_name
		FROM transport_bookings tb
		LEFT JOIN lounges l ON tb.lounge_id = l.id
		LEFT JOIN lounge_transport_locations ptl ON tb.pickup_location_id = ptl.id
		WHERE tb.status != 'cancelled'
		  AND (
			-- Direct match by specific lounge booking record ID
			tb.booking_id = $1 OR tb.lounge_id = $1
			OR
			-- Linked via master booking OR physical lounge ID with STRICT leg-type matching
			(
				(
					($3 != '' AND tb.booking_id = $3)
					OR tb.lounge_id = $2
				)
				AND (
					($4 = 'pre_trip' AND (
						tb.lounge_transport_type IN ('pre_trip', 'user_to_lounge')
						OR (tb.lounge_transport_type IS NULL AND tb.lounge_id = $2)
					))
					OR
					($4 = 'post_trip' AND tb.lounge_transport_type IN ('post_trip', 'user_to_location'))
					OR
					($4 = 'transit' AND tb.lounge_transport_type = 'transit')
					OR
					($4 = 'standalone' AND (
						tb.lounge_transport_type IS NULL 
						OR tb.lounge_transport_type IN ('standalone', 'pre_trip', 'user_to_lounge')
					) AND ($3 = '' OR tb.booking_id = $3))
				)
			)
		  )
		ORDER BY tb.created_at ASC
	`
	if tErr := r.db.Select(&transports, transportQuery, bookingID.String(), booking.LoungeID.String(), masterIDStr, legType); tErr == nil {
		booking.Transport = transports
	}

	return &booking, nil
}

// GetLoungeBookingByReference returns a booking by reference
// GetLoungeBookingByReference returns a booking by reference, master reference, or raw QR JSON
func (r *LoungeBookingRepository) GetLoungeBookingByReference(reference string) (*models.LoungeBooking, error) {
	cleanRef := strings.TrimSpace(reference)
	var qrMasterRef string
	if strings.HasPrefix(cleanRef, "{") {
		var qrPayload struct {
			Type             string   `json:"type"`
			BookingReference string   `json:"booking_reference"`
			BookingID        string   `json:"booking_id"`
			MasterRef        string   `json:"master_reference"`
			MasterID         string   `json:"master_booking_id"`
			Ref              string   `json:"ref"`
			LoungeRefs       []string `json:"lounge_references"`
		}
		if err := json.Unmarshal([]byte(cleanRef), &qrPayload); err == nil {
			if qrPayload.MasterRef != "" {
				qrMasterRef = qrPayload.MasterRef
			}
			if qrPayload.BookingReference != "" {
				cleanRef = qrPayload.BookingReference
			} else if qrPayload.MasterRef != "" {
				cleanRef = qrPayload.MasterRef
			} else if qrPayload.BookingID != "" {
				cleanRef = qrPayload.BookingID
			} else if qrPayload.MasterID != "" {
				cleanRef = qrPayload.MasterID
			} else if qrPayload.Ref != "" {
				cleanRef = qrPayload.Ref
			}
		}
	}

	var bookingID uuid.UUID
	query := `SELECT id FROM lounge_bookings WHERE booking_reference = $1`
	err := r.db.Get(&bookingID, query, cleanRef)
	if err == sql.ErrNoRows {
		// Fallback 1: Check if cleanRef is a master booking reference
		masterQuery := `
			SELECT lb.id 
			FROM lounge_bookings lb
			JOIN bookings b ON lb.master_booking_id = b.id
			WHERE b.booking_reference = $1 AND lb.status != 'cancelled'
			ORDER BY 
				CASE lb.booking_type
					WHEN 'pre_trip' THEN 1
					WHEN 'transit' THEN 2
					WHEN 'post_trip' THEN 3
					WHEN 'standalone' THEN 4
					ELSE 5
				END ASC,
				lb.scheduled_arrival ASC
			LIMIT 1`
		mErr := r.db.Get(&bookingID, masterQuery, cleanRef)
		if mErr != nil {
			// Fallback 2: Check if cleanRef is master booking ID directly
			mIDQuery := `
				SELECT lb.id FROM lounge_bookings lb
				WHERE lb.master_booking_id::text = $1 AND lb.status != 'cancelled'
				ORDER BY 
					CASE lb.booking_type
						WHEN 'pre_trip' THEN 1
						WHEN 'transit' THEN 2
						WHEN 'post_trip' THEN 3
						WHEN 'standalone' THEN 4
						ELSE 5
					END ASC,
					lb.scheduled_arrival ASC
				LIMIT 1`
			if idErr := r.db.Get(&bookingID, mIDQuery, cleanRef); idErr != nil {
				// Fallback 3: Check if cleanRef is a lounge booking UUID
				if uid, parseErr := uuid.Parse(cleanRef); parseErr == nil {
					bookingID = uid
				} else {
					return nil, nil
				}
			}
		}
	} else if err != nil {
		return nil, err
	}

	booking, err := r.GetLoungeBookingByID(bookingID)
	if err != nil || booking == nil {
		return booking, err
	}

	// Resolve master booking ID if missing on record but provided in QR payload
	if booking.MasterBookingID == nil && qrMasterRef != "" {
		var resolvedMasterID uuid.UUID
		if rErr := r.db.Get(&resolvedMasterID, "SELECT id FROM bookings WHERE booking_reference = $1", qrMasterRef); rErr == nil {
			booking.MasterBookingID = &resolvedMasterID
			booking.MasterReference = qrMasterRef
		}
	}

	// Populate MasterReference string
	if booking.MasterBookingID != nil && booking.MasterReference == "" {
		var mRef string
		if rErr := r.db.Get(&mRef, "SELECT booking_reference FROM bookings WHERE id = $1", booking.MasterBookingID); rErr == nil {
			booking.MasterReference = mRef
		}
	}

	// Fetch all sibling lounge bookings under the same master booking
	if booking.MasterBookingID != nil {
		siblings, sErr := r.GetLoungeBookingsByBookingID(booking.MasterBookingID.String())
		if sErr != nil {
			log.Printf("ERROR: Failed to query sibling lounge bookings for master %s: %v", booking.MasterBookingID, sErr)
		} else {
			var related []models.LoungeBooking
			var allLounges []models.LoungeBooking

			// Build primary booking copy without cycle
			primaryCopy := *booking
			primaryCopy.RelatedBookings = nil
			primaryCopy.LoungeBookings = nil
			primaryCopy.AllLounges = nil
			allLounges = append(allLounges, primaryCopy)

			for _, sib := range siblings {
				if sib.ID != booking.ID {
					// Get full details including guests, pre-orders, and transport
					if fullSib, fErr := r.GetLoungeBookingByID(sib.ID); fErr == nil && fullSib != nil {
						related = append(related, *fullSib)
						allLounges = append(allLounges, *fullSib)
					} else {
						related = append(related, sib)
						allLounges = append(allLounges, sib)
					}
				}
			}
			booking.RelatedBookings = related
			booking.LoungeBookings = allLounges
			booking.AllLounges = allLounges
		}
	} else {
		// Single standalone booking with no master booking
		primaryCopy := *booking
		booking.LoungeBookings = []models.LoungeBooking{primaryCopy}
		booking.AllLounges = []models.LoungeBooking{primaryCopy}
	}

	return booking, nil
}

// GetLoungeBookingsByBookingID returns all lounge bookings associated with a master booking ID
func (r *LoungeBookingRepository) GetLoungeBookingsByBookingID(masterBookingID string) ([]models.LoungeBooking, error) {
	var bookings []models.LoungeBooking
	query := `
		SELECT 
			lb.id, lb.booking_reference, lb.user_id, lb.lounge_id, lb.master_booking_id, lb.bus_booking_id,
			lb.booking_type, lb.scheduled_arrival, lb.scheduled_departure, lb.actual_arrival, lb.actual_departure,
			lb.number_of_guests, lb.pricing_type, lb.base_price, lb.pre_order_total,
			lb.discount_amount, lb.total_amount, lb.status, lb.payment_status,
			lb.primary_guest_name, lb.primary_guest_phone, lb.promo_code, lb.special_requests,
			lb.internal_notes, lb.cancelled_at, lb.cancellation_reason, lb.created_at, lb.updated_at,
			lb.qr_code_data,
			l.lounge_name, l.address as lounge_address
		FROM lounge_bookings lb
		JOIN lounges l ON lb.lounge_id = l.id
		WHERE (lb.master_booking_id::text = $1) AND lb.status != 'cancelled'
		ORDER BY 
			CASE lb.booking_type
				WHEN 'pre_trip' THEN 1
				WHEN 'transit' THEN 2
				WHEN 'post_trip' THEN 3
				WHEN 'standalone' THEN 4
				ELSE 5
			END ASC,
			lb.scheduled_arrival ASC
	`

	rows, err := r.db.Query(query, masterBookingID)
	if err != nil {
		return nil, fmt.Errorf("failed to query lounge bookings for booking %s: %w", masterBookingID, err)
	}
	defer rows.Close()

	for rows.Next() {
		var booking models.LoungeBooking
		err := rows.Scan(
			&booking.ID, &booking.BookingReference, &booking.UserID, &booking.LoungeID,
			&booking.MasterBookingID, &booking.BusBookingID, &booking.BookingType,
			&booking.ScheduledArrival, &booking.ScheduledDeparture, &booking.ActualArrival, &booking.ActualDeparture,
			&booking.NumberOfGuests, &booking.PricingType, &booking.BasePrice, &booking.PreOrderTotal,
			&booking.DiscountAmount, &booking.TotalAmount, &booking.Status, &booking.PaymentStatus,
			&booking.PrimaryGuestName, &booking.PrimaryGuestPhone, &booking.PromoCode, &booking.SpecialRequests,
			&booking.InternalNotes, &booking.CancelledAt, &booking.CancellationReason, &booking.CreatedAt, &booking.UpdatedAt,
			&booking.QRCodeData,
			&booking.LoungeName, &booking.LoungeAddress,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan lounge booking: %w", err)
		}

		// Get guests for this booking
		var guests []models.LoungeBookingGuest
		guestQuery := `
			SELECT id, lounge_booking_id, guest_name, guest_phone, is_primary_guest, checked_in_at, created_at
			FROM lounge_booking_guests
			WHERE lounge_booking_id = $1
			ORDER BY is_primary_guest DESC, created_at ASC
		`
		err = r.db.Select(&guests, guestQuery, booking.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to get guests for lounge booking %s: %w", booking.ID, err)
		}
		booking.Guests = guests

		// Get pre-orders for this booking
		var preOrders []models.LoungeBookingPreOrder
		preOrderQuery := `
			SELECT id, lounge_booking_id, product_id, product_name, product_type, product_image_url, quantity, unit_price, total_price, created_at
			FROM lounge_booking_pre_orders
			WHERE lounge_booking_id = $1
			ORDER BY created_at ASC
		`
		err = r.db.Select(&preOrders, preOrderQuery, booking.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to get pre-orders for lounge booking %s: %w", booking.ID, err)
		}
		booking.PreOrders = preOrders

		bookings = append(bookings, booking)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating lounge bookings: %w", err)
	}

	return bookings, nil
}

// GetLoungeBookingsByUserID returns all bookings for a user
func (r *LoungeBookingRepository) GetLoungeBookingsByUserID(userID uuid.UUID, limit, offset int) ([]models.LoungeBookingListItem, error) {
	var bookings []models.LoungeBookingListItem
	query := `
		SELECT 
			lb.id, lb.booking_reference, lb.lounge_id, l.lounge_name,
			lb.master_booking_id, lb.bus_booking_id,
			lb.booking_type, lb.scheduled_arrival, lb.number_of_guests,
			lb.total_amount, lb.status, lb.payment_status, lb.created_at
		FROM lounge_bookings lb
		JOIN lounges l ON lb.lounge_id = l.id
		WHERE lb.user_id = $1
		ORDER BY lb.created_at DESC
		LIMIT $2 OFFSET $3
	`
	err := r.db.Select(&bookings, query, userID, limit, offset)
	return bookings, err
}

// GetUpcomingLoungeBookingsByUserID returns upcoming bookings for a user
func (r *LoungeBookingRepository) GetUpcomingLoungeBookingsByUserID(userID uuid.UUID) ([]models.LoungeBookingListItem, error) {
	var bookings []models.LoungeBookingListItem
	query := `
		SELECT 
			lb.id, lb.booking_reference, lb.lounge_id, l.lounge_name,
			lb.master_booking_id, lb.bus_booking_id,
			lb.booking_type, lb.scheduled_arrival, lb.number_of_guests,
			lb.total_amount, lb.status, lb.payment_status, lb.created_at
		FROM lounge_bookings lb
		JOIN lounges l ON lb.lounge_id = l.id
		WHERE lb.user_id = $1 
		  AND lb.status IN ('pending', 'confirmed', 'checked_in')
		  AND lb.scheduled_arrival >= NOW()
		ORDER BY lb.scheduled_arrival ASC
	`
	err := r.db.Select(&bookings, query, userID)
	return bookings, err
}

// GetNotCompletedLoungeBookingsByUserID returns past confirmed bookings for a user
func (r *LoungeBookingRepository) GetNotCompletedLoungeBookingsByUserID(userID uuid.UUID, limit, offset int) ([]models.LoungeBookingListItem, error) {
	var bookings []models.LoungeBookingListItem
	query := `
		SELECT 
			lb.id, lb.booking_reference, lb.lounge_id, l.lounge_name,
			lb.master_booking_id, lb.bus_booking_id,
			lb.booking_type, lb.scheduled_arrival, lb.number_of_guests,
			lb.total_amount, lb.status, lb.payment_status, lb.created_at
		FROM lounge_bookings lb
		JOIN lounges l ON lb.lounge_id = l.id
		WHERE lb.user_id = $1 
		  AND lb.status IN ('confirmed')
		  AND lb.scheduled_arrival <= NOW()
		ORDER BY lb.scheduled_arrival DESC
		LIMIT $2 OFFSET $3
	`
	err := r.db.Select(&bookings, query, userID, limit, offset)
	return bookings, err
}

// GetLoungeBookingsByUserIDAndStatus returns bookings for a user filtered by status
func (r *LoungeBookingRepository) GetLoungeBookingsByUserIDAndStatus(userID uuid.UUID, status string, limit, offset int) ([]models.LoungeBookingListItem, error) {
	var bookings []models.LoungeBookingListItem
	query := `
		SELECT 
			lb.id, lb.booking_reference, lb.lounge_id, l.lounge_name,
			lb.master_booking_id, lb.bus_booking_id,
			lb.booking_type, lb.scheduled_arrival, lb.number_of_guests,
			lb.total_amount, lb.status, lb.payment_status, lb.created_at
		FROM lounge_bookings lb
		JOIN lounges l ON lb.lounge_id = l.id
		WHERE lb.user_id = $1
		  AND lb.status = $2
		ORDER BY lb.created_at DESC
		LIMIT $3 OFFSET $4
	`
	err := r.db.Select(&bookings, query, userID, status, limit, offset)
	return bookings, err
}

// GetLoungeBookingsByLoungeID returns all bookings for a lounge (owner view)
func (r *LoungeBookingRepository) GetLoungeBookingsByLoungeID(loungeID uuid.UUID, limit, offset int) ([]models.LoungeBookingListItem, error) {
	var bookings []models.LoungeBookingListItem
	query := `
		SELECT 
			lb.id, lb.booking_reference, lb.lounge_id, l.lounge_name,
			lb.master_booking_id, lb.bus_booking_id,
			lb.booking_type, lb.scheduled_arrival, lb.number_of_guests,
			lb.total_amount, lb.status, lb.payment_status, lb.created_at
		FROM lounge_bookings lb
		JOIN lounges l ON lb.lounge_id = l.id
		WHERE lb.lounge_id = $1
		ORDER BY lb.scheduled_arrival DESC
		LIMIT $2 OFFSET $3
	`
	err := r.db.Select(&bookings, query, loungeID, limit, offset)
	return bookings, err
}

// GetTodaysLoungeBookings returns today's bookings for a lounge
func (r *LoungeBookingRepository) GetTodaysLoungeBookings(loungeID uuid.UUID) ([]models.LoungeBookingListItem, error) {
	var bookings []models.LoungeBookingListItem
	query := `
		SELECT 
			lb.id, lb.booking_reference, lb.lounge_id, l.lounge_name,
			lb.master_booking_id, lb.bus_booking_id,
			lb.booking_type, lb.scheduled_arrival, lb.number_of_guests,
			lb.total_amount, lb.status, lb.payment_status, lb.created_at
		FROM lounge_bookings lb
		JOIN lounges l ON lb.lounge_id = l.id
		WHERE lb.lounge_id = $1 
		  AND DATE(lb.scheduled_arrival) = CURRENT_DATE
		ORDER BY lb.scheduled_arrival ASC
	`
	err := r.db.Select(&bookings, query, loungeID)
	return bookings, err
}

// UpdateLoungeBookingStatus updates the status of a booking
func (r *LoungeBookingRepository) UpdateLoungeBookingStatus(bookingID uuid.UUID, status models.LoungeBookingStatus) error {
	query := `UPDATE lounge_bookings SET status = $2, updated_at = NOW() WHERE id = $1`
	_, err := r.db.Exec(query, bookingID, status)
	return err
}

// ConfirmLoungeBooking confirms a pending booking
func (r *LoungeBookingRepository) ConfirmLoungeBooking(bookingID uuid.UUID) error {
	return r.UpdateLoungeBookingStatus(bookingID, models.LoungeBookingStatusConfirmed)
}

// CancelLoungeBooking cancels a booking with reason, for the passenger who owns
// it. Its Special Assistance requests that are still requested or acknowledged
// are cancelled in the same transaction (SCRUM-14). It returns how many were.
func (r *LoungeBookingRepository) CancelLoungeBooking(bookingID, passengerID uuid.UUID, reason *string) (int, error) {
	tx, err := r.db.Beginx()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	query := `
		UPDATE lounge_bookings 
		SET status = 'cancelled', cancelled_at = NOW(), cancellation_reason = $2, updated_at = NOW()
		WHERE id = $1
	`
	if _, err := tx.Exec(query, bookingID, reason); err != nil {
		return 0, err
	}

	assistance, err := cancelAssistanceRequestsTx(tx, assistanceScopeLoungeBooking, bookingID.String(), passengerID.String(), assistanceNoteLoungeCancelled)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return assistance.Cancelled, nil
}

// CheckInGuest marks a guest as checked in
func (r *LoungeBookingRepository) CheckInGuest(guestID uuid.UUID, staffID uuid.UUID) error {
	query := `
		UPDATE lounge_booking_guests 
		SET checked_in_at = NOW(), checked_in_by_staff = $2
		WHERE id = $1
	`
	_, err := r.db.Exec(query, guestID, staffID)
	return err
}

// CheckInBooking marks booking as checked in (when first guest checks in)
func (r *LoungeBookingRepository) CheckInBooking(bookingID uuid.UUID) error {
	query := `
		UPDATE lounge_bookings 
		SET status = 'checked_in', actual_arrival = NOW(), updated_at = NOW()
		WHERE id = $1 AND status = 'confirmed'
	`
	result, err := r.db.Exec(query, bookingID)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("booking not in confirmed status or not found")
	}
	return nil
}

// CompleteLoungeBooking marks a booking as completed
func (r *LoungeBookingRepository) CompleteLoungeBooking(bookingID uuid.UUID) error {
	query := `
		UPDATE lounge_bookings 
		SET status = 'completed', actual_departure = NOW(), updated_at = NOW()
		WHERE id = $1 AND status = 'checked_in'
	`
	_, err := r.db.Exec(query, bookingID)
	return err
}

// UpdatePaymentStatus updates payment status
func (r *LoungeBookingRepository) UpdatePaymentStatus(bookingID uuid.UUID, status models.LoungePaymentStatus) error {
	query := `UPDATE lounge_bookings SET payment_status = $2, updated_at = NOW() WHERE id = $1`
	_, err := r.db.Exec(query, bookingID, status)
	return err
}

// ============================================================================
// LOUNGE ORDERS (In-lounge orders after check-in)
// ============================================================================

// CreateLoungeOrder creates a new in-lounge order
func (r *LoungeBookingRepository) CreateLoungeOrder(order *models.LoungeOrder, items []models.LoungeOrderItem) (*models.LoungeOrder, error) {
	tx, err := r.db.Beginx()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	order.ID = uuid.New()
	order.OrderNumber = models.GenerateLoungeOrderNumber()
	order.OrderReference = order.OrderNumber
	order.Status = models.LoungeOrderStatusPending
	order.PaymentStatus = models.LoungeOrderPaymentStatusPending
	order.CreatedAt = time.Now()
	order.UpdatedAt = time.Now()

	orderQuery := `
		INSERT INTO lounge_orders (
			id, lounge_booking_id, lounge_id, user_id, order_reference, order_type, subtotal, 
			discount_amount, total_amount, order_status, payment_status, special_instructions, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, 'in_lounge', $6, $7, $8, $9, $10, $11, $12, $13)
	`
	_, err = tx.Exec(orderQuery,
		order.ID, order.LoungeBookingID, order.LoungeID, order.UserID, order.OrderNumber,
		order.Subtotal, order.DiscountAmount, order.TotalAmount,
		order.Status, order.PaymentStatus, order.Notes,
		order.CreatedAt, order.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create order: %w", err)
	}

	itemQuery := `
		INSERT INTO lounge_order_items (id, order_id, product_id, product_name, product_type, quantity, unit_price, total_price, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`
	for i := range items {
		items[i].ID = uuid.New()
		items[i].OrderID = order.ID
		items[i].CreatedAt = time.Now()

		prodType := items[i].ProductType
		if prodType == "" {
			prodType = "product"
		}

		_, err = tx.Exec(itemQuery,
			items[i].ID, items[i].OrderID, items[i].ProductID,
			items[i].ProductName, prodType, items[i].Quantity, items[i].UnitPrice,
			items[i].TotalPrice, items[i].CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create order item: %w", err)
		}
	}

	if err = tx.Commit(); err != nil {
		return nil, err
	}

	order.Items = items
	return order, nil
}

// GetOrdersByBookingID returns all orders for a booking
func (r *LoungeBookingRepository) GetOrdersByBookingID(bookingID uuid.UUID) ([]models.LoungeOrder, error) {
	var orders []models.LoungeOrder
	query := `
		SELECT id, lounge_booking_id, lounge_id, user_id, order_reference as order_number, order_reference, subtotal, 
		       discount_amount, total_amount, order_status as status, payment_status, 
		       payment_method, special_instructions as notes, NULL::uuid as prepared_by_staff, served_by_user_id as served_by_staff, 
		       created_at, updated_at
		FROM lounge_orders
		WHERE lounge_booking_id = $1
		ORDER BY created_at DESC
	`
	err := r.db.Select(&orders, query, bookingID)
	if err != nil {
		return nil, err
	}

	// Get items for each order
	for i := range orders {
		var items []models.LoungeOrderItem
		itemQuery := `
			SELECT id, order_id, product_id, product_name, product_type, quantity, unit_price, total_price, created_at
			FROM lounge_order_items
			WHERE order_id = $1
			ORDER BY created_at ASC
		`
		err = r.db.Select(&items, itemQuery, orders[i].ID)
		if err != nil {
			return nil, err
		}
		orders[i].Items = items
	}

	return orders, nil
}

// GetLoungeOrderByID returns a single order by ID
func (r *LoungeBookingRepository) GetLoungeOrderByID(orderID uuid.UUID) (*models.LoungeOrder, error) {
	var order models.LoungeOrder
	query := `
		SELECT id, lounge_booking_id, lounge_id, user_id, order_reference as order_number, order_reference, subtotal, 
		       discount_amount, total_amount, order_status as status, payment_status, 
		       payment_method, special_instructions as notes, NULL::uuid as prepared_by_staff, served_by_user_id as served_by_staff, 
		       created_at, updated_at
		FROM lounge_orders
		WHERE id = $1
	`
	err := r.db.Get(&order, query, orderID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}

	// Get items for the order
	var items []models.LoungeOrderItem
	itemQuery := `
		SELECT id, order_id, product_id, product_name, product_type, quantity, unit_price, total_price, created_at
		FROM lounge_order_items
		WHERE order_id = $1
		ORDER BY created_at ASC
	`
	err = r.db.Select(&items, itemQuery, orderID)
	if err != nil {
		return nil, err
	}
	order.Items = items

	return &order, nil
}

// UpdateOrderStatus updates order status
func (r *LoungeBookingRepository) UpdateOrderStatus(orderID uuid.UUID, status models.LoungeOrderStatus) error {
	query := `UPDATE lounge_orders SET order_status = $2, updated_at = NOW() WHERE id = $1`
	_, err := r.db.Exec(query, orderID, status)
	return err
}

// UpdateOrderPaymentStatus updates the payment status, method, and potentially reference of an order
func (r *LoungeBookingRepository) UpdateOrderPaymentStatus(orderID uuid.UUID, paymentStatus models.LoungeOrderPaymentStatus, paymentMethod *string, notes *string) error {
	query := `
		UPDATE lounge_orders 
		SET payment_status = $2, payment_method = $3, payment_reference = COALESCE($4, payment_reference), paid_at = NOW(), updated_at = NOW()
		WHERE id = $1
	`
	_, err := r.db.Exec(query, orderID, paymentStatus, paymentMethod, notes)
	return err
}

// ============================================================================
// PROMOTIONS
// ============================================================================

// ValidatePromoCode validates a promo code for a lounge
func (r *LoungeBookingRepository) ValidatePromoCode(code string, loungeID *uuid.UUID) (*models.LoungePromotion, error) {
	var promo models.LoungePromotion
	query := `
		SELECT id, lounge_id, code, description, discount_type, discount_value, 
		       min_order_amount, max_discount_amount, valid_from, valid_until,
		       max_usage_count, current_usage_count, is_active, created_at, updated_at
		FROM lounge_promotions
		WHERE code = $1 
		  AND is_active = TRUE
		  AND valid_from <= NOW() 
		  AND valid_until >= NOW()
		  AND (lounge_id IS NULL OR lounge_id = $2)
		  AND (max_usage_count IS NULL OR current_usage_count < max_usage_count)
	`
	err := r.db.Get(&promo, query, code, loungeID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &promo, err
}

// IncrementPromoUsage increments the usage count for a promo
func (r *LoungeBookingRepository) IncrementPromoUsage(promoID uuid.UUID) error {
	query := `UPDATE lounge_promotions SET current_usage_count = current_usage_count + 1, updated_at = NOW() WHERE id = $1`
	_, err := r.db.Exec(query, promoID)
	return err
}

// ============================================================================
// LOUNGE INFO HELPER
// ============================================================================

// GetLoungePrice returns the price for a lounge based on pricing type
func (r *LoungeBookingRepository) GetLoungePrice(loungeID uuid.UUID, pricingType string) (string, error) {
	var price sql.NullString
	var query string

	switch pricingType {
	case "1_hour":
		query = `SELECT price_1_hour FROM lounges WHERE id = $1`
	case "2_hours":
		query = `SELECT price_2_hours FROM lounges WHERE id = $1`
	case "3_hours":
		query = `SELECT price_3_hours FROM lounges WHERE id = $1`
	case "until_bus":
		query = `SELECT price_until_bus FROM lounges WHERE id = $1`
	default:
		return "0.00", fmt.Errorf("invalid pricing type: %s", pricingType)
	}

	err := r.db.Get(&price, query, loungeID)
	if err != nil {
		return "0.00", err
	}

	if !price.Valid {
		return "0.00", nil
	}
	return price.String, nil
}

// GetLoungeRecommendationStats retrieves monthly statistics for a list of lounges
func (r *LoungeBookingRepository) GetLoungeRecommendationStats(loungeIDs []uuid.UUID) (map[uuid.UUID]models.LoungeRecommendationStats, error) {
	stats := make(map[uuid.UUID]models.LoungeRecommendationStats)
	if len(loungeIDs) == 0 {
		return stats, nil
	}

	query := `
		SELECT 
			lounge_id,
			COUNT(*) FILTER (WHERE created_at >= date_trunc('month', CURRENT_DATE)) as monthly_bookings,
			COALESCE(SUM(number_of_guests) FILTER (
				WHERE status IN ('pending', 'confirmed', 'checked_in') 
				  AND scheduled_arrival <= NOW() + INTERVAL '2 hours' 
				  AND (actual_departure IS NULL OR actual_departure > NOW())
			), 0) as current_active_guests
		FROM lounge_bookings
		WHERE lounge_id = ANY($1)
		GROUP BY lounge_id
	`

	rows, err := r.db.Queryx(query, pq.Array(loungeIDs))
	if err != nil {
		return nil, fmt.Errorf("failed to get lounge recommendation stats: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var loungeID uuid.UUID
		var monthlyBookings int
		var currentActiveGuests int

		if err := rows.Scan(&loungeID, &monthlyBookings, &currentActiveGuests); err != nil {
			return nil, fmt.Errorf("failed to scan stats row: %w", err)
		}

		stats[loungeID] = models.LoungeRecommendationStats{
			MonthlyBookings:     monthlyBookings,
			CurrentActiveGuests: currentActiveGuests,
		}
	}

	// Ensure all requested lounges have an entry (default 0)
	for _, id := range loungeIDs {
		if _, exists := stats[id]; !exists {
			stats[id] = models.LoungeRecommendationStats{
				MonthlyBookings:     0,
				CurrentActiveGuests: 0,
			}
		}
	}

	return stats, nil
}
