package polar

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
)

// ProductDetails describes catalog pricing without changing the credit-pack API.
type ProductDetails struct {
	CreatedAt              time.Time      `json:"created_at"`
	ModifiedAt             *time.Time     `json:"modified_at"`
	ID                     string         `json:"id"`
	Name                   string         `json:"name"`
	IsArchived             bool           `json:"is_archived"`
	IsRecurring            bool           `json:"is_recurring"`
	RecurringInterval      string         `json:"recurring_interval"`
	RecurringIntervalCount int            `json:"recurring_interval_count"`
	Prices                 []ProductPrice `json:"prices"`
}

type ProductPrice struct {
	ID            string            `json:"id"`
	AmountType    string            `json:"amount_type"`
	IsArchived    bool              `json:"is_archived"`
	PriceCurrency string            `json:"price_currency"`
	SeatTiers     *ProductSeatTiers `json:"seat_tiers"`
}

func (p ProductDetails) Revision() time.Time {
	if p.ModifiedAt != nil {
		return p.ModifiedAt.UTC().Truncate(time.Microsecond)
	}
	return p.CreatedAt.UTC().Truncate(time.Microsecond)
}

type SeatPrice struct {
	ID       string
	Cents    int64
	MaxSeats *int
}

func (p ProductDetails) ActiveSeatPrice(limit *int) (SeatPrice, error) {
	if p.IsArchived {
		return SeatPrice{}, errors.New("Polar product is archived. Select an active product")
	}
	if !p.IsRecurring || p.RecurringInterval != "month" || p.RecurringIntervalCount != 1 {
		return SeatPrice{}, errors.New("Polar product must be a monthly subscription with interval count 1")
	}
	var active []ProductPrice
	for _, price := range p.Prices {
		if !price.IsArchived {
			active = append(active, price)
		}
	}
	price, err := fixedSeatPrice(active)
	if err != nil {
		return SeatPrice{}, err
	}
	if price.MaxSeats != nil && (limit == nil || *price.MaxSeats < *limit) {
		return SeatPrice{}, errors.New("Polar price tier must cover seats 1 through the catalog maximum")
	}
	return price, nil
}

func fixedSeatPrice(prices []ProductPrice) (SeatPrice, error) {
	if len(prices) != 1 || prices[0].AmountType != "seat_based" || prices[0].PriceCurrency != "usd" {
		return SeatPrice{}, errors.New("Polar product must have one active USD seat-based price and no additional charges")
	}
	p := prices[0]
	if p.SeatTiers == nil || len(p.SeatTiers.Tiers) != 1 {
		return SeatPrice{}, errors.New("Polar price must have one fixed-rate seat tier. Variable tiers are not supported")
	}
	tier := p.SeatTiers.Tiers[0]
	if tier.MinSeats != 1 || (tier.MaxSeats != nil && *tier.MaxSeats < 1) {
		return SeatPrice{}, errors.New("Polar price tier must cover seats 1 through the catalog maximum")
	}
	if strings.TrimSpace(p.ID) == "" || tier.PricePerSeat == nil || *tier.PricePerSeat <= 0 || *tier.PricePerSeat > math.MaxInt32 {
		return SeatPrice{}, errors.New("Polar price must have an ID and a valid amount per seat")
	}
	return SeatPrice{ID: p.ID, Cents: *tier.PricePerSeat, MaxSeats: tier.MaxSeats}, nil
}

type ProductSeatTiers struct {
	Tiers []ProductSeatTier `json:"tiers"`
}

type ProductSeatTier struct {
	MinSeats     int    `json:"min_seats"`
	MaxSeats     *int   `json:"max_seats"`
	PricePerSeat *int64 `json:"price_per_seat"`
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
