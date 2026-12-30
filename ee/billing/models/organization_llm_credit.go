package models

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	coremodels "github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	LLMCreditGrantKindWelcome     = "welcome"
	LLMCreditGrantKindAdmin       = "admin"
	LLMCreditGrantKindIncluded    = "included"
	LLMCreditGrantKindTopup       = "topup"
	LLMCreditGrantKindTopupRefund = "topup_refund"

	LLMCreditGrantKindIncludedAdjustment = "included_adjustment"
	LLMCreditGrantKindTrialAdjustment    = "trial_adjustment"
	LLMCreditGrantKindTopupAdjustment    = "topup_adjustment"
	LLMCreditGrantKindAdminAdjustment    = "admin_adjustment"

	CreditBalanceBucketIncluded = "included"
	CreditBalanceBucketTrial    = "trial"
	CreditBalanceBucketTopup    = "topup"
	CreditBalanceBucketGrant    = "grant"

	canceledIncludedGrantPrefix = "canceled:"

	initialPlanTrialCreditNote = "Initial billing plan trial credit"

	// SignupCreditCents is the one-time signup credit for an account.
	SignupCreditCents = billing.SignupCreditCents
	// SignupCreditDays is how long that signup credit stays usable.
	SignupCreditDays = 365
)

var (
	ErrHostedCreditEmpty        = billing.ErrHostedCreditEmpty
	ErrCreditGrantNotPositive   = errors.New("credit grant must be greater than zero")
	ErrCreditBalanceBucket      = errors.New("credit type must be trial, included, topup, or grant")
	ErrCreditBalanceNegative    = errors.New("credit balance cannot be negative")
	ErrCreditExpiration         = errors.New("choose a future UTC expiration or no scheduled expiration")
	ErrCreditBalanceChanged     = errors.New("the credit balance changed; reload and try again")
	ErrTrialCreditNotActive     = errors.New("this organization has no active trial credit")
	ErrFactoryHostedBudgetEmpty = billing.ErrFactoryHostedBudgetEmpty
	ErrPolarOrderIDRequired     = errors.New("polar order id is required")
	ErrPolarRefundIDRequired    = errors.New("polar refund id is required")
)

// OrganizationLLMCreditGrant is one append-only credit addition.
type OrganizationLLMCreditGrant struct {
	ID                uuid.UUID
	OrganizationID    uuid.UUID
	Kind              string
	AmountMicros      int64
	Note              string
	ActorAccountID    *uuid.UUID
	PolarOrderID      *string
	PolarRefundID     *string
	CreatedAt         time.Time
	ExpiresAt         *time.Time
	WelcomeCreditGaps []welcomeCreditGap `gorm:"serializer:json;type:jsonb" json:"-"`
}

type welcomeCreditGap struct {
	ExpiredAt  time.Time `json:"expired_at"`
	ReopenedAt time.Time `json:"reopened_at"`
}

func (g OrganizationLLMCreditGrant) IsExpired(now time.Time) bool {
	return g.ExpiresAt != nil && !g.ExpiresAt.After(now)
}

func (g OrganizationLLMCreditGrant) isSponsorship() bool {
	return g.Kind == LLMCreditGrantKindIncluded && g.PolarOrderID != nil && strings.HasPrefix(*g.PolarOrderID, sponsorshipGrantPrefix)
}

func (OrganizationLLMCreditGrant) TableName() string {
	return "organization_llm_credit_grants"
}

// CreditBalanceAdjustment sets one credit type to an exact remaining balance.
// ExpectedMicros is the remaining balance the admin saw before the change.
type CreditBalanceAdjustment struct {
	ExpirationChoice *string
	ExpiresAt        *time.Time
	OrganizationID   uuid.UUID
	Bucket           string
	TargetMicros     int64
	ExpectedMicros   int64
	Note             string
	ActorAccountID   *uuid.UUID
}

// OrganizationLLMSettings holds the hidden per-org markup override.
type OrganizationLLMSettings struct {
	OrganizationID  uuid.UUID `gorm:"primary_key"`
	MarkupBPS       *int
	PolarCustomerID *string
	UpdatedAt       time.Time
}

func (OrganizationLLMSettings) TableName() string {
	return "organization_llm_settings"
}

// OrganizationLLMCreditSummary is remaining hosted credit for an org.
type OrganizationLLMCreditSummary struct {
	GrantMicros              int64
	SuperPlaneGrantMicros    int64
	PurchasedCreditMicros    int64
	BilledMicros             int64
	RemainingMicros          int64
	IncludedRemainingMicros  int64
	PurchasedRemainingMicros int64
	WelcomeRemainingMicros   int64
	AdminRemainingMicros     int64
	MarkupBPS                int
	Warning                  bool
	WelcomeCreditExpiresAt   *time.Time
}

// GrantWelcomeCredit grants $10 once per account, valid for 365 days.
// Production callers grant credit after plan activation.
func GrantWelcomeCredit(tx *gorm.DB, orgID, accountID uuid.UUID) error {
	return grantWelcomeCredit(tx, orgID, accountID, &BillingPlan{
		TrialCreditCents: SignupCreditCents,
		TrialLengthDays:  SignupCreditDays,
	})
}

func SetWelcomeGrantExpiresAt(tx *gorm.DB, orgID uuid.UUID, endsAt time.Time) error {
	welcome, err := findWelcomeGrant(tx, orgID)
	if err != nil || welcome == nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	endsAt = endsAt.UTC()
	if welcome.IsExpired(now) && endsAt.After(now) {
		// Reopening the grant must not change which credit paid for usage in the gap.
		welcome.WelcomeCreditGaps = append(welcome.WelcomeCreditGaps, welcomeCreditGap{
			ExpiredAt: *welcome.ExpiresAt, ReopenedAt: now,
		})
	}
	welcome.ExpiresAt = &endsAt
	return tx.Model(welcome).Select("expires_at", "welcome_credit_gaps").Updates(welcome).Error
}

func AddAdminLLMCreditGrant(tx *gorm.DB, orgID uuid.UUID, amountMicros int64, note string, actorAccountID *uuid.UUID) (*OrganizationLLMCreditGrant, error) {
	if amountMicros <= 0 {
		return nil, ErrCreditGrantNotPositive
	}

	grant := OrganizationLLMCreditGrant{
		ID:             uuid.New(),
		OrganizationID: orgID,
		Kind:           LLMCreditGrantKindAdmin,
		AmountMicros:   amountMicros,
		Note:           strings.TrimSpace(note),
		ActorAccountID: actorAccountID,
		CreatedAt:      time.Now(),
	}
	if err := tx.Create(&grant).Error; err != nil {
		return nil, err
	}
	return &grant, nil
}

// AdjustOrganizationLLMCreditBalance appends a signed adjustment row so the
// remaining balance of one credit type equals the target. It returns nil when
// the balance already equals the target. An open non-Polar Trial with no live
// welcome grant receives a welcome grant sized so remaining trial credit equals
// the target after hosted usage is charged to that grant.
func AdjustOrganizationLLMCreditBalance(tx *gorm.DB, adjustment CreditBalanceAdjustment) (*OrganizationLLMCreditGrant, error) {
	kind, ok := creditAdjustmentKindForBucket(adjustment.Bucket)
	if !ok {
		return nil, ErrCreditBalanceBucket
	}
	if adjustment.TargetMicros < 0 {
		return nil, ErrCreditBalanceNegative
	}

	var created *OrganizationLLMCreditGrant
	err := tx.Transaction(func(inner *gorm.DB) error {
		var organization coremodels.Organization
		err := inner.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", adjustment.OrganizationID).
			First(&organization).Error
		if err != nil {
			return err
		}

		summary, err := DescribeOrganizationLLMCredit(inner, adjustment.OrganizationID)
		if err != nil {
			return err
		}
		current := remainingMicrosForBucket(summary, adjustment.Bucket)
		if SignedMicrosToCents(current) != SignedMicrosToCents(adjustment.ExpectedMicros) {
			return ErrCreditBalanceChanged
		}
		if adjustment.TargetMicros == current {
			return nil
		}

		now := time.Now()
		if kind == LLMCreditGrantKindTrialAdjustment {
			grant, err := adjustTrialCreditBalance(inner, adjustment, current, now)
			if err != nil {
				return err
			}
			created = grant
			return nil
		}

		delta := adjustment.TargetMicros - current
		var expiresAt *time.Time
		if kind == LLMCreditGrantKindIncludedAdjustment {
			if delta > 0 {
				if adjustment.ExpirationChoice == nil {
					return ErrCreditExpiration
				}
				switch *adjustment.ExpirationChoice {
				case "never":
				case "at":
					if adjustment.ExpiresAt == nil || !adjustment.ExpiresAt.After(now) {
						return ErrCreditExpiration
					}
					end := adjustment.ExpiresAt.UTC()
					expiresAt = &end
				default:
					return ErrCreditExpiration
				}
			}
			delta, err = includedCreditDeltaForTarget(inner, adjustment.OrganizationID, adjustment.TargetMicros, current, now)
			if err != nil {
				return err
			}
		}
		grant, err := insertCreditAdjustment(inner, adjustment, kind, delta, expiresAt, now)
		if err != nil {
			return err
		}
		created = grant
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func creditAdjustmentKindForBucket(bucket string) (string, bool) {
	switch bucket {
	case CreditBalanceBucketIncluded:
		return LLMCreditGrantKindIncludedAdjustment, true
	case CreditBalanceBucketTrial:
		return LLMCreditGrantKindTrialAdjustment, true
	case CreditBalanceBucketTopup:
		return LLMCreditGrantKindTopupAdjustment, true
	case CreditBalanceBucketGrant:
		return LLMCreditGrantKindAdminAdjustment, true
	default:
		return "", false
	}
}

func remainingMicrosForBucket(summary OrganizationLLMCreditSummary, bucket string) int64 {
	switch bucket {
	case CreditBalanceBucketIncluded:
		return summary.IncludedRemainingMicros
	case CreditBalanceBucketTrial:
		return summary.WelcomeRemainingMicros
	case CreditBalanceBucketTopup:
		return summary.PurchasedRemainingMicros
	default:
		return summary.AdminRemainingMicros
	}
}

func adjustTrialCreditBalance(tx *gorm.DB, adjustment CreditBalanceAdjustment, seenRemaining int64, now time.Time) (*OrganizationLLMCreditGrant, error) {
	welcome, err := findWelcomeGrant(tx, adjustment.OrganizationID)
	if err != nil {
		return nil, err
	}
	if welcome != nil && welcomeExpiryIsLive(welcome, now) {
		delta := adjustment.TargetMicros - seenRemaining
		return insertCreditAdjustment(
			tx,
			adjustment,
			LLMCreditGrantKindTrialAdjustment,
			delta,
			welcome.ExpiresAt,
			now,
		)
	}

	plan, err := lockOrganizationBillingPlan(tx, adjustment.OrganizationID)
	if err != nil {
		return nil, err
	}
	if !isOpenNonPolarTrial(plan, now) || plan.TrialEndsAt == nil {
		return nil, ErrTrialCreditNotActive
	}

	endsAt := plan.TrialEndsAt.UTC()
	if welcome == nil {
		return insertOpenTrialWelcomeGrant(tx, adjustment, endsAt, now)
	}
	if err := SetWelcomeGrantExpiresAt(tx, adjustment.OrganizationID, endsAt); err != nil {
		return nil, err
	}
	delta, err := trialCreditDeltaForTarget(tx, adjustment.OrganizationID, adjustment.TargetMicros, now)
	if err != nil {
		return nil, err
	}
	if delta == 0 {
		return nil, nil
	}
	return insertCreditAdjustment(tx, adjustment, LLMCreditGrantKindTrialAdjustment, delta, &endsAt, now)
}

func insertOpenTrialWelcomeGrant(tx *gorm.DB, adjustment CreditBalanceAdjustment, expiresAt time.Time, now time.Time) (*OrganizationLLMCreditGrant, error) {
	if adjustment.TargetMicros <= 0 {
		return nil, nil
	}
	amount, err := trialCreditDeltaForTarget(tx, adjustment.OrganizationID, adjustment.TargetMicros, now)
	if err != nil {
		return nil, err
	}
	if amount <= 0 {
		return nil, nil
	}

	endsAt := expiresAt.UTC()
	grant := OrganizationLLMCreditGrant{
		ID:             uuid.New(),
		OrganizationID: adjustment.OrganizationID,
		Kind:           LLMCreditGrantKindWelcome,
		AmountMicros:   amount,
		Note:           strings.TrimSpace(adjustment.Note),
		ActorAccountID: adjustment.ActorAccountID,
		CreatedAt:      now,
		ExpiresAt:      &endsAt,
	}
	if err := tx.Create(&grant).Error; err != nil {
		return nil, err
	}
	return &grant, nil
}

func insertCreditAdjustment(tx *gorm.DB, adjustment CreditBalanceAdjustment, kind string, delta int64, expiresAt *time.Time, now time.Time) (*OrganizationLLMCreditGrant, error) {
	grant := OrganizationLLMCreditGrant{
		ID:             uuid.New(),
		OrganizationID: adjustment.OrganizationID,
		Kind:           kind,
		AmountMicros:   delta,
		Note:           strings.TrimSpace(adjustment.Note),
		ActorAccountID: adjustment.ActorAccountID,
		CreatedAt:      now,
		ExpiresAt:      expiresAt,
	}
	if err := tx.Create(&grant).Error; err != nil {
		return nil, err
	}
	return &grant, nil
}

func trialCreditDeltaForTarget(tx *gorm.DB, orgID uuid.UUID, target int64, now time.Time) (int64, error) {
	grants, err := ListOrganizationLLMCreditGrants(tx, orgID)
	if err != nil {
		return 0, err
	}
	if slices.ContainsFunc(grants, OrganizationLLMCreditGrant.isSponsorship) {
		// A new trial grant cannot take over usage paid by a sponsorship.
		// Recheck the balance after restoring an expired welcome grant.
		credit, err := DescribeOrganizationLLMCredit(tx, orgID)
		if err != nil {
			return 0, err
		}
		return target - credit.WelcomeRemainingMicros, nil
	}
	billed, err := sumHostedBilledMicros(tx, orgID, nil)
	if err != nil {
		return 0, err
	}
	billedAtOrBefore, err := billedMicrosAtExpiredGrants(tx, orgID, grants, now)
	if err != nil {
		return 0, err
	}

	needed, ok := checkedAddMicros(target, liveHostedSpendMicros(grants, billed, billedAtOrBefore, now))
	if !ok {
		return 0, fmt.Errorf("trial credit amount is too large")
	}
	delta, ok := checkedSubMicros(needed, liveWelcomeCapacityMicros(grants, now))
	if !ok {
		return 0, fmt.Errorf("trial credit amount is too large")
	}
	return delta, nil
}

func checkedAddMicros(left, right int64) (int64, bool) {
	if right > 0 && left > math.MaxInt64-right {
		return 0, false
	}
	if right < 0 && left < math.MinInt64-right {
		return 0, false
	}
	return left + right, true
}

func checkedSubMicros(left, right int64) (int64, bool) {
	return checkedAddMicros(left, -right)
}

func findWelcomeGrant(tx *gorm.DB, orgID uuid.UUID) (*OrganizationLLMCreditGrant, error) {
	var welcome OrganizationLLMCreditGrant
	err := tx.Where("organization_id = ? AND kind = ?", orgID, LLMCreditGrantKindWelcome).First(&welcome).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &welcome, nil
}

func welcomeExpiryIsLive(welcome *OrganizationLLMCreditGrant, now time.Time) bool {
	return welcome != nil && welcome.ExpiresAt != nil && welcome.ExpiresAt.After(now)
}

func isOpenNonPolarTrial(plan *OrganizationBillingPlan, now time.Time) bool {
	if plan == nil || !plan.IsOpenTrial(now) {
		return false
	}
	return !OrganizationBillingIsPolarManaged(plan)
}

func AddPolarLLMCreditGrant(tx *gorm.DB, orgID uuid.UUID, amountMicros int64, polarOrderID string) (*OrganizationLLMCreditGrant, error) {
	return AddTopupLLMCreditGrant(tx, orgID, amountMicros, polarOrderID)
}

func AddTopupLLMCreditGrant(tx *gorm.DB, orgID uuid.UUID, amountMicros int64, polarOrderID string) (*OrganizationLLMCreditGrant, error) {
	grant, _, err := EnsureTopupLLMCreditGrant(tx, orgID, amountMicros, polarOrderID)
	return grant, err
}

// EnsureTopupLLMCreditGrant returns the order's grant and whether it was created.
// Concurrent calls for the same order create only one grant.
func EnsureTopupLLMCreditGrant(tx *gorm.DB, orgID uuid.UUID, amountMicros int64, polarOrderID string) (*OrganizationLLMCreditGrant, bool, error) {
	if amountMicros <= 0 {
		return nil, false, ErrCreditGrantNotPositive
	}
	orderID := strings.TrimSpace(polarOrderID)
	if orderID == "" {
		return nil, false, ErrPolarOrderIDRequired
	}

	existing, err := FindLLMCreditGrantByPolarOrderID(tx, orderID)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}

	now := time.Now()
	expiresAt := now.AddDate(0, DefaultTopupGrantMonths, 0)
	grant := OrganizationLLMCreditGrant{
		ID:             uuid.New(),
		OrganizationID: orgID,
		Kind:           LLMCreditGrantKindTopup,
		AmountMicros:   amountMicros,
		PolarOrderID:   &orderID,
		CreatedAt:      now,
		ExpiresAt:      &expiresAt,
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&grant)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 0 {
		existing, err := FindLLMCreditGrantByPolarOrderID(tx, orderID)
		return existing, false, err
	}
	return &grant, true, nil
}

func FindLLMCreditGrantByPolarOrderID(tx *gorm.DB, polarOrderID string) (*OrganizationLLMCreditGrant, error) {
	var grant OrganizationLLMCreditGrant
	err := tx.Where("polar_order_id = ? AND kind IN ?", polarOrderID, []string{
		LLMCreditGrantKindTopup,
		LLMCreditGrantKindIncluded,
	}).First(&grant).Error
	if err != nil {
		return nil, err
	}
	return &grant, nil
}

func AddPolarLLMCreditRefund(tx *gorm.DB, orgID uuid.UUID, amountMicros int64, polarOrderID, polarRefundID string) (*OrganizationLLMCreditGrant, error) {
	if amountMicros <= 0 {
		return nil, ErrCreditGrantNotPositive
	}
	orderID := strings.TrimSpace(polarOrderID)
	if orderID == "" {
		return nil, ErrPolarOrderIDRequired
	}
	refundID := strings.TrimSpace(polarRefundID)
	if refundID == "" {
		return nil, ErrPolarRefundIDRequired
	}

	var existing OrganizationLLMCreditGrant
	err := tx.Where("polar_refund_id = ?", refundID).First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	grant := OrganizationLLMCreditGrant{
		ID:             uuid.New(),
		OrganizationID: orgID,
		Kind:           LLMCreditGrantKindTopupRefund,
		AmountMicros:   -amountMicros,
		PolarOrderID:   &orderID,
		PolarRefundID:  &refundID,
		CreatedAt:      time.Now(),
	}
	if err := tx.Create(&grant).Error; err != nil {
		if strings.Contains(err.Error(), "duplicate key value violates unique constraint") {
			return FindLLMCreditRefundByPolarRefundID(tx, refundID)
		}
		return nil, err
	}
	return &grant, nil
}

func FindLLMCreditRefundByPolarRefundID(tx *gorm.DB, polarRefundID string) (*OrganizationLLMCreditGrant, error) {
	var grant OrganizationLLMCreditGrant
	err := tx.Where("polar_refund_id = ?", polarRefundID).First(&grant).Error
	if err != nil {
		return nil, err
	}
	return &grant, nil
}

func PolarRefundMicrosForOrder(tx *gorm.DB, polarOrderID string) (int64, error) {
	var refundedMicros int64
	err := tx.Model(&OrganizationLLMCreditGrant{}).
		Select("COALESCE(SUM(-amount_micros), 0) AS refunded_micros").
		Where("polar_order_id = ? AND kind = ?", polarOrderID, LLMCreditGrantKindTopupRefund).
		Scan(&refundedMicros).Error
	if err != nil {
		return 0, err
	}
	return refundedMicros, nil
}

// ReversePolarOrderCredit inserts a Polar refund so the reversed total equals
// reverseMicros, and never more than the purchase grant. Concurrent callers
// serialize on the purchase grant row.
func ReversePolarOrderCredit(tx *gorm.DB, orgID uuid.UUID, polarOrderID string, reverseMicros int64, polarRefundID string) error {
	if reverseMicros <= 0 {
		return nil
	}
	return tx.Transaction(func(inner *gorm.DB) error {
		grant, err := FindLLMCreditGrantByPolarOrderID(
			inner.Clauses(clause.Locking{Strength: "UPDATE"}),
			polarOrderID,
		)
		if err != nil {
			return err
		}
		already, err := PolarRefundMicrosForOrder(inner, polarOrderID)
		if err != nil {
			return err
		}
		remaining := grant.AmountMicros - already
		if remaining <= 0 {
			return nil
		}
		additional := reverseMicros - already
		if additional <= 0 {
			return nil
		}
		if additional > remaining {
			additional = remaining
		}
		_, err = AddPolarLLMCreditRefund(inner, orgID, additional, polarOrderID, polarRefundID)
		return err
	})
}

func SetOrganizationPolarCustomerID(tx *gorm.DB, orgID uuid.UUID, customerID string) error {
	customerID = strings.TrimSpace(customerID)
	if customerID == "" {
		return errors.New("billing customer id is required")
	}
	settings := OrganizationLLMSettings{
		OrganizationID:  orgID,
		PolarCustomerID: &customerID,
		UpdatedAt:       time.Now(),
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "organization_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"polar_customer_id", "updated_at"}),
	}).Create(&settings).Error
}

func UpsertOrganizationLLMMarkup(tx *gorm.DB, orgID uuid.UUID, markupBPS *int) error {
	if markupBPS != nil && *markupBPS < 0 {
		return errors.New("markup cannot be negative")
	}

	settings := OrganizationLLMSettings{
		OrganizationID: orgID,
		MarkupBPS:      markupBPS,
		UpdatedAt:      time.Now(),
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "organization_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"markup_bps", "updated_at"}),
	}).Create(&settings).Error
}

func FindOrganizationLLMSettings(tx *gorm.DB, orgID uuid.UUID) (*OrganizationLLMSettings, error) {
	var settings OrganizationLLMSettings
	err := tx.Where("organization_id = ?", orgID).First(&settings).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &settings, nil
}

func ResolveOrganizationMarkupBPS(tx *gorm.DB, orgID uuid.UUID) (int, error) {
	orgSettings, err := FindOrganizationLLMSettings(tx, orgID)
	if err != nil {
		return 0, err
	}
	if orgSettings != nil && orgSettings.MarkupBPS != nil {
		return *orgSettings.MarkupBPS, nil
	}

	plan, err := FindOrganizationBillingPlan(tx, orgID)
	if err != nil {
		return 0, err
	}
	if plan != nil && plan.Catalog.MarkupBPS != nil {
		return *plan.Catalog.MarkupBPS, nil
	}

	installation, err := GetInstallationLLMSettings(tx)
	if err != nil {
		return 0, err
	}
	return installation.MarkupBPS, nil
}

func ListOrganizationLLMCreditGrants(tx *gorm.DB, orgID uuid.UUID) ([]OrganizationLLMCreditGrant, error) {
	var grants []OrganizationLLMCreditGrant
	err := tx.Where("organization_id = ?", orgID).
		Order("created_at DESC").
		Find(&grants).Error
	if err != nil {
		return nil, err
	}
	return grants, nil
}

func CreditGrantActorNames(tx *gorm.DB, grants []OrganizationLLMCreditGrant) (map[uuid.UUID]string, error) {
	ids := uniqueCreditGrantActorIDs(grants)
	if len(ids) == 0 {
		return map[uuid.UUID]string{}, nil
	}

	var accounts []coremodels.Account
	err := tx.Select("id", "name", "email").Where("id IN ?", ids).Find(&accounts).Error
	if err != nil {
		return nil, err
	}

	names := make(map[uuid.UUID]string, len(accounts))
	for _, account := range accounts {
		names[account.ID] = creditGrantActorDisplayName(account)
	}
	return names, nil
}

func uniqueCreditGrantActorIDs(grants []OrganizationLLMCreditGrant) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{})
	ids := make([]uuid.UUID, 0)
	for _, grant := range grants {
		if grant.ActorAccountID == nil || *grant.ActorAccountID == uuid.Nil {
			continue
		}
		if _, ok := seen[*grant.ActorAccountID]; ok {
			continue
		}
		seen[*grant.ActorAccountID] = struct{}{}
		ids = append(ids, *grant.ActorAccountID)
	}
	return ids
}

func creditGrantActorDisplayName(account coremodels.Account) string {
	if name := strings.TrimSpace(account.Name); name != "" {
		return name
	}
	return strings.TrimSpace(account.Email)
}

func DescribeOrganizationLLMCredit(tx *gorm.DB, orgID uuid.UUID) (OrganizationLLMCreditSummary, error) {
	grants, err := ListOrganizationLLMCreditGrants(tx, orgID)
	if err != nil {
		return OrganizationLLMCreditSummary{}, err
	}

	now := time.Now()
	billedMicros, err := sumHostedBilledMicros(tx, orgID, nil)
	if err != nil {
		return OrganizationLLMCreditSummary{}, err
	}

	history, err := billedMicrosAtSpendPairs(tx, grantSpendPairs(grants, now, false))
	if err != nil {
		return OrganizationLLMCreditSummary{}, err
	}
	spend := allocateHostedCreditSpend(grants, billedMicros, history[orgID], now)

	var grantMicros int64
	for _, grant := range grants {
		grantMicros += grant.AmountMicros
	}

	markupBPS, err := ResolveOrganizationMarkupBPS(tx, orgID)
	if err != nil {
		return OrganizationLLMCreditSummary{}, err
	}

	installation, err := GetInstallationLLMSettings(tx)
	if err != nil {
		return OrganizationLLMCreditSummary{}, err
	}

	warning := false
	if grantMicros > 0 {
		threshold := grantMicros * int64(installation.WarningThresholdBPS) / int64(MarkupBaseBPS)
		warning = spend.RemainingMicros <= threshold
	}

	return OrganizationLLMCreditSummary{
		GrantMicros:              grantMicros,
		SuperPlaneGrantMicros:    spend.SuperPlaneGrantMicros,
		PurchasedCreditMicros:    spend.PurchasedCreditMicros,
		BilledMicros:             billedMicros,
		RemainingMicros:          spend.RemainingMicros,
		IncludedRemainingMicros:  spend.IncludedRemainingMicros,
		PurchasedRemainingMicros: spend.PurchasedRemainingMicros,
		WelcomeRemainingMicros:   spend.WelcomeRemainingMicros,
		AdminRemainingMicros:     spend.AdminRemainingMicros,
		MarkupBPS:                markupBPS,
		Warning:                  warning,
		WelcomeCreditExpiresAt:   spend.WelcomeCreditExpiresAt,
	}, nil
}

func sumHostedBilledMicros(tx *gorm.DB, orgID uuid.UUID, atOrBefore *time.Time) (int64, error) {
	query := tx.Model(&coremodels.WorkspaceUsageEvent{}).
		Select("COALESCE(SUM(cost_micros), 0)").
		Where("organization_id = ? AND funding_source = ?", orgID, coremodels.UsageFundingSourceHosted)
	if atOrBefore != nil {
		query = query.Where("occurred_at <= ?", *atOrBefore)
	}

	var billedMicros int64
	err := query.Scan(&billedMicros).Error
	if err != nil {
		return 0, err
	}
	return billedMicros, nil
}

func billedMicrosAtExpiredGrants(tx *gorm.DB, orgID uuid.UUID, grants []OrganizationLLMCreditGrant, now time.Time) (map[int64]int64, error) {
	billedAtOrBefore := map[int64]int64{}
	for _, grant := range grants {
		if !grant.IsExpired(now) || grant.ExpiresAt == nil {
			continue
		}
		key := grant.ExpiresAt.UTC().UnixNano()
		if _, ok := billedAtOrBefore[key]; ok {
			continue
		}
		at := grant.ExpiresAt.UTC()
		billed, err := sumHostedBilledMicros(tx, orgID, &at)
		if err != nil {
			return nil, err
		}
		billedAtOrBefore[key] = billed
	}
	return billedAtOrBefore, nil
}

func AssertHostedCreditAvailable(tx *gorm.DB, orgID uuid.UUID) error {
	summary, err := DescribeOrganizationLLMCredit(tx, orgID)
	if err != nil {
		return err
	}
	if summary.RemainingMicros <= 0 {
		return ErrHostedCreditEmpty
	}
	return nil
}

func AssertFactoryHostedBudgetAvailable(tx *gorm.DB, factory *coremodels.Factory) error {
	if factory == nil {
		return nil
	}
	summary, err := DescribeFactoryHostedBudget(tx, factory)
	if err != nil {
		return err
	}
	if !summary.Capped {
		return nil
	}
	if summary.RemainingMicros <= 0 {
		return ErrFactoryHostedBudgetEmpty
	}
	return nil
}

// AssertHostedRunAllowed rejects a new hosted start when the organization has
// no open trial or active paid plan, remaining credit is empty, or the
// factory hosted budget is exhausted. Pass a committed connection so remaining
// credit includes billed spend from other runs.
func AssertHostedRunAllowed(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID) error {
	if !BillingEnabled() {
		return nil
	}
	if orgID == uuid.Nil {
		return fmt.Errorf("organization is required for hosted LLM credit")
	}
	if err := AssertOrganizationPlanAllowsRuns(tx, orgID); err != nil {
		return err
	}
	if err := AssertHostedCreditAvailable(tx, orgID); err != nil {
		return err
	}
	if factoryID == nil || *factoryID == uuid.Nil {
		return nil
	}
	factory, err := coremodels.FindFactory(tx, orgID, *factoryID)
	if err != nil {
		return err
	}
	return AssertFactoryHostedBudgetAvailable(tx, factory)
}

type IncludedUsageSync struct {
	OrganizationID   uuid.UUID
	SubscriptionID   string
	PeriodEnd        *time.Time
	GrantIncluded    bool
	IsActiveBusiness bool
}

// SyncIncludedLLMCreditGrant grants or expires Business included usage the same
// way Polar subscription webhooks do.
func SyncIncludedLLMCreditGrant(tx *gorm.DB, sync IncludedUsageSync) error {
	if sync.GrantIncluded {
		plan, err := FindOrganizationBillingPlan(tx, sync.OrganizationID)
		if err != nil {
			return err
		}
		// Sponsorships grant credits on the redemption anniversary, independent of subscription periods.
		if plan == nil || (plan.Catalog.Key != "business_legacy" && plan.Catalog.Key != BillingPlanBusinessManual) || plan.Catalog.CreditAmountCents == 0 {
			return nil
		}
		if sync.PeriodEnd == nil {
			return nil
		}
		_, err = AddIncludedLLMCreditGrant(
			tx,
			sync.OrganizationID,
			CentsToMicros(plan.Catalog.CreditAmountCents),
			IncludedGrantKey(sync.SubscriptionID, *sync.PeriodEnd),
			*sync.PeriodEnd,
		)
		return err
	}
	if !sync.IsActiveBusiness {
		return ExpireOpenIncludedGrants(tx, sync.OrganizationID)
	}
	return nil
}

func AddIncludedLLMCreditGrant(tx *gorm.DB, orgID uuid.UUID, amountMicros int64, polarOrderID string, expiresAt time.Time) (*OrganizationLLMCreditGrant, error) {
	if amountMicros <= 0 {
		return nil, ErrCreditGrantNotPositive
	}
	orderID := strings.TrimSpace(polarOrderID)
	if orderID == "" {
		return nil, ErrPolarOrderIDRequired
	}

	existing, err := FindLLMCreditGrantByPolarOrderID(tx, orderID)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	end := expiresAt
	grant := OrganizationLLMCreditGrant{
		ID:             uuid.New(),
		OrganizationID: orgID,
		Kind:           LLMCreditGrantKindIncluded,
		AmountMicros:   amountMicros,
		PolarOrderID:   &orderID,
		CreatedAt:      time.Now(),
		ExpiresAt:      &end,
	}
	if err := tx.Create(&grant).Error; err != nil {
		if strings.Contains(err.Error(), "duplicate key value violates unique constraint") {
			return FindLLMCreditGrantByPolarOrderID(tx, orderID)
		}
		return nil, err
	}
	return &grant, nil
}

func IncludedGrantKey(subscriptionID string, periodEnd time.Time) string {
	return "included:" + strings.TrimSpace(subscriptionID) + ":" + periodEnd.UTC().Format(time.RFC3339)
}

// ExpireOpenIncludedGrants stops leftover Business included dollars from remaining
// spendable after Polar cancels or refunds the subscription. It rewrites the Polar
// order key so a later subscribe can grant a new included allowance.
func ExpireOpenIncludedGrants(tx *gorm.DB, orgID uuid.UUID) error {
	now := time.Now()
	var grants []OrganizationLLMCreditGrant
	err := tx.Where(
		"organization_id = ? AND kind IN ? AND (expires_at IS NULL OR expires_at > ?)",
		orgID,
		[]string{LLMCreditGrantKindIncluded, LLMCreditGrantKindIncludedAdjustment},
		now,
	).Find(&grants).Error
	if err != nil {
		return err
	}
	for _, grant := range grants {
		if grant.isSponsorship() {
			continue
		}
		updates := map[string]any{"expires_at": now}
		if grant.PolarOrderID != nil {
			if canceled := canceledIncludedOrderID(*grant.PolarOrderID, grant.ID); canceled != "" {
				updates["polar_order_id"] = canceled
			}
		}
		if err := tx.Model(&OrganizationLLMCreditGrant{}).Where("id = ?", grant.ID).Updates(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

func canceledIncludedOrderID(polarOrderID string, grantID uuid.UUID) string {
	trimmed := strings.TrimSpace(polarOrderID)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, canceledIncludedGrantPrefix) {
		return trimmed
	}
	return canceledIncludedGrantPrefix + trimmed + ":" + grantID.String()
}

func includedCreditDeltaForTarget(tx *gorm.DB, orgID uuid.UUID, target, current int64, now time.Time) (int64, error) {
	grants, err := ListOrganizationLLMCreditGrants(tx, orgID)
	if err != nil {
		return 0, err
	}
	if slices.ContainsFunc(grants, OrganizationLLMCreditGrant.isSponsorship) {
		// A new adjustment cannot take over usage from earlier sponsorship periods.
		return target - current, nil
	}
	billed, err := sumHostedBilledMicros(tx, orgID, nil)
	if err != nil {
		return 0, err
	}
	atExpiry, err := billedMicrosAtExpiredGrants(tx, orgID, grants, now)
	if err != nil {
		return 0, err
	}
	spend := liveHostedSpendMicros(grants, billed, atExpiry, now)
	_, live := splitCreditGrantsForSpend(grants, now)
	var included, earlier int64
	for _, grant := range live {
		switch grantCreditBucket(grant.Kind) {
		case creditBucketWelcome:
			earlier += grant.AmountMicros
		case creditBucketIncluded:
			included += grant.AmountMicros
		}
	}
	spend = max(int64(0), spend-earlier)
	needed, ok := checkedAddMicros(target, spend)
	if !ok {
		return 0, errors.New("included balance is too large")
	}
	return needed - included, nil
}

func addInitialPlanTrialCredit(tx *gorm.DB, previous, next *OrganizationBillingPlan) error {
	// Starter plans share signup credit; switching plans does not add another grant.
	if next.Catalog.Key == "pay_as_you_go" || next.Catalog.Key == "starter" {
		return nil
	}
	if previous == nil || previous.PlanSource == BillingPlanSourceAdmin || previous.Catalog.Category != "trial" ||
		next.Catalog.Category != "paid" || next.Catalog.Visibility != "public" || next.Catalog.TrialCreditCents == 0 {
		return nil
	}

	granted, err := initialPlanTrialCreditGranted(tx, next.OrganizationID)
	if err != nil {
		return err
	}
	if granted {
		return nil
	}

	welcome, err := findWelcomeGrant(tx, next.OrganizationID)
	if err != nil {
		return err
	}
	now := time.Now()
	if !welcomeExpiryIsLive(welcome, now) {
		return nil
	}
	_, err = insertCreditAdjustment(tx, CreditBalanceAdjustment{
		OrganizationID: next.OrganizationID,
		Note:           initialPlanTrialCreditNote,
	}, LLMCreditGrantKindTrialAdjustment, CentsToMicros(next.Catalog.TrialCreditCents), welcome.ExpiresAt, now)
	return err
}

// initialPlanTrialCreditGranted reports whether the initial paid plan trial
// credit was already added. A canceled subscription can restore an unexpired
// trial, and a later reactivation must not grant the credit again.
func initialPlanTrialCreditGranted(tx *gorm.DB, orgID uuid.UUID) (bool, error) {
	var count int64
	err := tx.Model(&OrganizationLLMCreditGrant{}).
		Where("organization_id = ? AND kind = ? AND note = ?", orgID, LLMCreditGrantKindTrialAdjustment, initialPlanTrialCreditNote).
		Count(&count).Error
	return count > 0, err
}

func grantWelcomeCredit(tx *gorm.DB, orgID, accountID uuid.UUID, settings *BillingPlan) error {
	if accountID == uuid.Nil {
		return errors.New("account is required for welcome credit")
	}

	var account coremodels.Account
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", accountID).
		First(&account).Error
	if err != nil {
		return err
	}
	if account.HasReceivedWelcomeCredit() {
		return nil
	}

	amount := CentsToMicros(settings.TrialCreditCents)
	if amount <= 0 {
		return nil
	}

	now := time.Now()
	var existing OrganizationLLMCreditGrant
	err = tx.Where("organization_id = ? AND kind = ?", orgID, LLMCreditGrantKindWelcome).
		First(&existing).Error
	if err == nil {
		return stampWelcomeCreditGrantedAt(tx, accountID, existing.CreatedAt)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	if _, err := EnsureOrganizationBillingPlan(tx, orgID); err != nil {
		return err
	}

	expiresAt := now.AddDate(0, 0, settings.TrialLengthDays)
	grant := OrganizationLLMCreditGrant{
		ID:             uuid.New(),
		OrganizationID: orgID,
		Kind:           LLMCreditGrantKindWelcome,
		AmountMicros:   amount,
		ActorAccountID: &accountID,
		CreatedAt:      now,
		ExpiresAt:      &expiresAt,
	}
	if err := tx.Create(&grant).Error; err != nil {
		if strings.Contains(err.Error(), "duplicate key value violates unique constraint") {
			return stampWelcomeCreditGrantedAt(tx, accountID, now)
		}
		return err
	}

	return stampWelcomeCreditGrantedAt(tx, accountID, now)
}

func stampWelcomeCreditGrantedAt(tx *gorm.DB, accountID uuid.UUID, grantedAt time.Time) error {
	return tx.Model(&coremodels.Account{}).
		Where("id = ? AND welcome_credit_granted_at IS NULL", accountID).
		Update("welcome_credit_granted_at", grantedAt).Error
}

func grantSubscriptionSignupCredit(tx *gorm.DB, plan *OrganizationBillingPlan) error {
	if !BillingEnabled() || !plan.IsActiveBusiness() {
		return nil
	}
	organization, err := coremodels.FindOrganizationByIDInTransaction(tx, plan.OrganizationID.String())
	if err != nil {
		return err
	}
	if organization.CreatedByAccountID == nil {
		return nil
	}
	var account coremodels.Account
	err = tx.Where("id = ?", *organization.CreatedByAccountID).First(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if account.HasReceivedWelcomeCredit() {
		return nil
	}
	return GrantWelcomeCredit(tx, organization.ID, account.ID)
}
