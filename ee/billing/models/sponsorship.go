package models

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/crypto"
	coremodels "github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrInvalidSponsorship                = errors.New("invalid sponsorship plan or duration")
	ErrSponsorshipUnavailable            = errors.New("sponsorship unavailable")
	ErrSponsorshipOrganizationIneligible = errors.New("organization is not eligible for a sponsorship")
)

type Sponsorship struct {
	ID               uuid.UUID
	Project          string
	PlanID           uuid.UUID
	Plan             BillingPlan
	Months           int
	TokenHash        string `json:"-"`
	CreatedBy        uuid.UUID
	CreatedAt        time.Time
	RevokedAt        *time.Time
	OrganizationID   *uuid.UUID
	RedeemedBy       *uuid.UUID
	RedeemedAt       *time.Time
	EndsAt           *time.Time
	EndedAt          *time.Time
	NextGrantAt      *time.Time
	RedeemedByEmail  string `gorm:"->;-:migration"`
	OrganizationName string `gorm:"->;-:migration"`
}

func (s Sponsorship) Status(now time.Time) string {
	switch {
	case s.RevokedAt != nil:
		return "revoked"
	case s.RedeemedAt == nil:
		return "pending"
	case s.EndedAt != nil:
		return "ended"
	case !now.Before(*s.EndsAt):
		return "expired"
	default:
		return "active"
	}
}

func (p BillingPlan) allowsSponsorship() bool {
	return !p.IsSystem() && p.Category == "paid" && p.Visibility == "private" &&
		p.PriceCents == 0 && !p.PerSeat && !p.RequirePaymentMethod && p.PolarProductID == nil &&
		p.CreditAmountCents > 0 && p.CreditFrequency == "billing_period" && p.CreditExpiration == "period_end"
}

func CreateSponsorship(tx *gorm.DB, project string, planID uuid.UUID, months int, createdBy uuid.UUID) (*Sponsorship, string, error) {
	if months == 0 {
		months = 6
	}
	if months < 1 || months > 120 || createdBy == uuid.Nil {
		return nil, "", ErrInvalidSponsorship
	}
	token, err := crypto.Base64String(33)
	if err != nil {
		return nil, "", err
	}
	s := Sponsorship{ID: uuid.New(), Project: strings.TrimSpace(project), PlanID: planID, Months: months,
		TokenHash: crypto.HashToken(token), CreatedBy: createdBy}
	err = tx.Transaction(func(db *gorm.DB) error {
		if err := db.Clauses(clause.Locking{Strength: "SHARE"}).First(&s.Plan, "id = ?", planID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvalidSponsorship
			}
			return err
		}
		if !s.Plan.allowsSponsorship() {
			return ErrInvalidSponsorship
		}
		return db.Omit("Plan").Create(&s).Error
	})
	if err != nil {
		return nil, "", err
	}
	return &s, token, nil
}

func sponsorshipDetails(tx *gorm.DB) *gorm.DB {
	return tx.Preload("Plan").Select("sponsorships.*, accounts.email AS redeemed_by_email, organizations.name AS organization_name").
		Joins("LEFT JOIN accounts ON accounts.id = sponsorships.redeemed_by").
		Joins("LEFT JOIN organizations ON organizations.id = sponsorships.organization_id")
}

func ListSponsorships(tx *gorm.DB) ([]Sponsorship, error) {
	var rows []Sponsorship
	err := sponsorshipDetails(tx).Order("sponsorships.created_at DESC, sponsorships.id").Find(&rows).Error
	return rows, err
}

func PreviewSponsorship(tx *gorm.DB, token string) (*Sponsorship, error) {
	var s Sponsorship
	err := tx.Preload("Plan").Where("token_hash = ? AND revoked_at IS NULL AND redeemed_at IS NULL", crypto.HashToken(token)).First(&s).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && !s.Plan.allowsSponsorship() {
		return nil, ErrSponsorshipUnavailable
	}
	return &s, err
}

func EligibleSponsorshipOrganizations(tx *gorm.DB, orgIDs []uuid.UUID) ([]uuid.UUID, error) {
	if len(orgIDs) == 0 {
		return nil, nil
	}
	now := time.Now()
	active := tx.Model(&Sponsorship{}).Select("organization_id").Where("ended_at IS NULL AND ends_at > ?", now)
	checkouts := tx.Model(&OrganizationBillingCheckout{}).Select("organization_id").Where("state IN ?", unresolvedBillingCheckoutStates)
	var plans []OrganizationBillingPlan
	// Organizations created while billing was disabled can have no billing row.
	err := tx.Table("organizations").Preload("Catalog").
		Select("organizations.id AS organization_id, b.plan_id, b.plan_source, b.polar_subscription_id, b.polar_subscription_status, b.cancel_at_period_end, b.current_period_end").
		Joins("LEFT JOIN organization_billing_plans b ON b.organization_id = organizations.id").
		Where("organizations.deleted_at IS NULL AND organizations.id IN ?", orgIDs).
		Where("organizations.id NOT IN (?) AND organizations.id NOT IN (?)", active, checkouts).
		Find(&plans).Error
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for _, plan := range plans {
		if plan.MayBeBillable(now) || plan.PlanSource == BillingPlanSourceAdmin && plan.Catalog.Category == "paid" && plan.Catalog.PriceCents > 0 {
			continue
		}
		ids = append(ids, plan.OrganizationID)
	}
	return ids, nil
}

func RedeemSponsorship(tx *gorm.DB, token string, orgID, accountID uuid.UUID) (*Sponsorship, error) {
	var s Sponsorship
	err := tx.Transaction(func(db *gorm.DB) error {
		account, err := coremodels.LockAccount(db, accountID)
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && account.IsBlocked() {
			return ErrSponsorshipOrganizationIneligible
		}
		if err != nil {
			return err
		}
		// The organization lock also serializes different links, checkout and plan changes.
		org, err := coremodels.LockOrganization(db, orgID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrSponsorshipOrganizationIneligible
		}
		if err != nil {
			return err
		}
		if _, err = lockOrganizationBillingPlan(db, orgID); err != nil {
			return err
		}
		err = db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token_hash = ?", crypto.HashToken(token)).First(&s).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && s.Status(time.Now()) != "pending" {
			return ErrSponsorshipUnavailable
		}
		if err != nil {
			return err
		}
		eligible, err := EligibleSponsorshipOrganizations(db, []uuid.UUID{orgID})
		if err != nil {
			return err
		}
		if len(eligible) == 0 {
			return ErrSponsorshipOrganizationIneligible
		}
		err = db.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s.Plan, "id = ?", s.PlanID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && !s.Plan.allowsSponsorship() {
			return ErrSponsorshipUnavailable
		}
		if err != nil {
			return err
		}
		if _, err := setOrganizationBillingPlan(db, orgID, &s.Plan, BillingPlanSourceAdmin, nil); err != nil {
			return err
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		s.RedeemedByEmail = account.Email
		s.OrganizationID, s.OrganizationName, s.RedeemedBy, s.RedeemedAt = &orgID, org.Name, &accountID, &now
		s.EndsAt = new(s.anniversary(s.Months))
		return s.grant(db, now)
	})
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func RevokeSponsorship(tx *gorm.DB, id uuid.UUID) (*Sponsorship, error) {
	return updateSponsorship(tx, id, "pending", func(s *Sponsorship, now time.Time) {
		s.RevokedAt = &now
	})
}

func EndSponsorship(tx *gorm.DB, id uuid.UUID) (*Sponsorship, error) {
	return updateSponsorship(tx, id, "active", func(s *Sponsorship, now time.Time) {
		s.EndedAt = &now
	})
}

func ExtendSponsorship(tx *gorm.DB, id uuid.UUID, months int) (*Sponsorship, error) {
	if months < 1 || months > 120 {
		return nil, ErrInvalidSponsorship
	}
	return updateSponsorship(tx, id, "active", func(s *Sponsorship, _ time.Time) {
		s.Months += months
		s.EndsAt = new(s.anniversary(s.Months))
	})
}

func updateSponsorship(tx *gorm.DB, id uuid.UUID, required string, change func(*Sponsorship, time.Time)) (*Sponsorship, error) {
	var s Sponsorship
	err := tx.Transaction(func(db *gorm.DB) error {
		err := sponsorshipDetails(db).Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: clause.CurrentTable}}).
			First(&s, "sponsorships.id = ?", id).Error
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if s.Status(now) != required {
			return ErrSponsorshipUnavailable
		}
		change(&s, now)
		return db.Omit("Plan").Save(&s).Error
	})
	return &s, err
}

// Start from the first day of the target month so a short month cannot shift future anniversaries.
func (s *Sponsorship) anniversary(months int) time.Time {
	start := s.RedeemedAt.UTC()
	first := start.AddDate(0, months, 1-start.Day())
	lastDay := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(start.Day(), lastDay)-1)
}

const sponsorshipGrantPrefix = "sponsorship:"

func (s *Sponsorship) grant(tx *gorm.DB, now time.Time) error {
	start := s.RedeemedAt.UTC()
	month := (now.Year()-start.Year())*12 + int(now.Month()-start.Month())
	if !now.Before(s.anniversary(month)) {
		month++
	}
	end := s.anniversary(month)
	key := fmt.Sprintf("%s%s:%d", sponsorshipGrantPrefix, s.ID, month)
	_, err := AddIncludedLLMCreditGrant(tx, *s.OrganizationID, CentsToMicros(s.Plan.CreditAmountCents), key, end)
	if err != nil {
		return err
	}
	s.NextGrantAt = &end
	return tx.Omit("Plan").Save(s).Error
}

// SyncSponsorshipGrants issues only the current period after downtime. An expired period cannot be spent.
func SyncSponsorshipGrants(tx *gorm.DB, now time.Time) error {
	now = now.UTC()
	const due = "ended_at IS NULL AND next_grant_at < ends_at AND next_grant_at <= ? AND ends_at > ?"
	var pending []Sponsorship
	if err := tx.Select("id", "organization_id").Where(due, now, now).Find(&pending).Error; err != nil {
		return err
	}
	var failures []error
	for _, row := range pending {
		err := tx.Transaction(func(db *gorm.DB) error {
			_, orgErr := coremodels.LockOrganization(db, *row.OrganizationID)
			if orgErr != nil && !errors.Is(orgErr, gorm.ErrRecordNotFound) {
				return orgErr
			}
			current, err := lockOrganizationBillingPlan(db, *row.OrganizationID)
			if err != nil {
				return err
			}
			var s Sponsorship
			err = db.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
				Where(due, now, now).First(&s, "id = ?", row.ID).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if orgErr != nil || current == nil || current.PlanID != s.PlanID || current.PlanSource != BillingPlanSourceAdmin {
				return db.Model(&s).Update("ended_at", now).Error
			}
			s.Plan = current.Catalog
			if !s.Plan.allowsSponsorship() {
				return ErrInvalidSponsorship
			}
			return s.grant(db, now)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("refresh sponsorship %s: %w", row.ID, err))
		}
	}
	return errors.Join(failures...)
}
