package polar

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
)

// ProductDetails describes catalog pricing without changing the credit-pack API.
type ProductDetails struct {
	ID                     string         `json:"id"`
	Name                   string         `json:"name"`
	IsArchived             bool           `json:"is_archived"`
	IsRecurring            bool           `json:"is_recurring"`
	RecurringInterval      string         `json:"recurring_interval"`
	RecurringIntervalCount int            `json:"recurring_interval_count"`
	Prices                 []ProductPrice `json:"prices"`
}

type ProductPrice struct {
	AmountType    string            `json:"amount_type"`
	IsArchived    bool              `json:"is_archived"`
	PriceCurrency string            `json:"price_currency"`
	SeatTiers     *ProductSeatTiers `json:"seat_tiers"`
}

type ProductSeatTiers struct {
	Tiers []ProductSeatTier `json:"tiers"`
}

type ProductSeatTier struct {
	MinSeats     int    `json:"min_seats"`
	MaxSeats     *int   `json:"max_seats"`
	PricePerSeat *int64 `json:"price_per_seat"`
}

func (p ProductDetails) SeatPriceCents(limit *int) (int64, error) {
	if p.IsArchived {
		return 0, errors.New("Polar product is archived. Select an active product")
	}
	if !p.IsRecurring || p.RecurringInterval != "month" || p.RecurringIntervalCount != 1 {
		return 0, errors.New("Polar product must be a monthly subscription with interval count 1")
	}
	var active []ProductPrice
	for _, price := range p.Prices {
		if !price.IsArchived {
			active = append(active, price)
		}
	}
	if len(active) != 1 || active[0].AmountType != "seat_based" || active[0].PriceCurrency != "usd" {
		return 0, errors.New("Polar product must have one active USD seat-based price and no additional charges")
	}
	tiers := active[0].SeatTiers
	if tiers == nil || len(tiers.Tiers) != 1 {
		return 0, errors.New("Polar price must have one fixed-rate seat tier. Variable tiers are not supported")
	}
	tier := tiers.Tiers[0]
	if tier.MinSeats != 1 || (tier.MaxSeats != nil && (limit == nil || *tier.MaxSeats < *limit)) {
		return 0, errors.New("Polar price tier must cover seats 1 through the catalog maximum")
	}
	if tier.PricePerSeat == nil || *tier.PricePerSeat <= 0 || *tier.PricePerSeat > math.MaxInt32 {
		return 0, errors.New("Polar price must have a valid amount per seat")
	}
	return *tier.PricePerSeat, nil
}

func (c *Client) GetProduct(ctx context.Context, productID string) (*ProductDetails, error) {
	id := strings.TrimSpace(productID)
	if id == "" {
		return nil, fmt.Errorf("product id is required")
	}
	var product ProductDetails
	if err := c.get(ctx, "/products/"+url.PathEscape(id), &product); err != nil {
		return nil, err
	}
	if product.ID != id || (!product.IsArchived && product.Prices == nil) {
		return nil, fmt.Errorf("polar product response is incomplete")
	}
	return &product, nil
}
