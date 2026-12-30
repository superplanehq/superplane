package models_test

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func sponsorshipPlan(t *testing.T, db *gorm.DB) billingmodels.BillingPlan {
	t.Helper()
	plan := billingmodels.BillingPlan{
		Key: "oss_" + uuid.NewString()[:8], Name: "OSS", Visibility: "private", Category: "paid",
		CreditAmountCents: 5000, CreditFrequency: "billing_period", CreditExpiration: "period_end",
	}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	return plan
}

func TestSponsorshipRedemption(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	plan := sponsorshipPlan(t, db)
	s, token, err := billingmodels.CreateSponsorship(db, "project", plan.ID, 0, r.Account.ID)
	require.NoError(t, err)
	require.Equal(t, 6, s.Months)
	preview, err := billingmodels.PreviewSponsorship(db, token)
	require.NoError(t, err)
	require.Equal(t, plan.ID, preview.Plan.ID)
	checkout := claimBillingCheckout(t, orgID, "pending", nil)
	_, err = billingmodels.RedeemSponsorship(db, token, orgID, r.Account.ID)
	require.ErrorIs(t, err, billingmodels.ErrSponsorshipOrganizationIneligible)
	require.NoError(t, checkout.Release(db, "closed"))

	support.AssignOpenSystemTrial(t, orgID)
	s, err = billingmodels.RedeemSponsorship(db, token, orgID, r.Account.ID)
	require.NoError(t, err)
	require.Equal(t, "active", s.Status(time.Now()))
	require.Equal(t, billingmodels.CentsToMicros(plan.CreditAmountCents), describeCredit(t, db, orgID).IncludedRemainingMicros)
	list, err := billingmodels.ListSponsorships(db)
	require.NoError(t, err)
	require.Equal(t, r.Organization.Name, list[0].OrganizationName)
	require.Equal(t, r.Account.Email, list[0].RedeemedByEmail)
	require.Equal(t, s.ID, list[0].ID)
	_, err = billingmodels.RevokeSponsorship(db, s.ID)
	require.ErrorIs(t, err, billingmodels.ErrSponsorshipUnavailable)
	_, err = billingmodels.EndSponsorship(db, s.ID)
	require.NoError(t, err)
	_, err = billingmodels.ExtendSponsorship(db, s.ID, 1)
	require.ErrorIs(t, err, billingmodels.ErrSponsorshipUnavailable)
	_, err = billingmodels.RedeemSponsorship(db, token, orgID, r.Account.ID)
	require.ErrorIs(t, err, billingmodels.ErrSponsorshipUnavailable)
	require.Equal(t, billingmodels.CentsToMicros(plan.CreditAmountCents), describeCredit(t, db, orgID).IncludedRemainingMicros)
	current, err := billingmodels.ResolveOrganizationBillingPlan(db, orgID)
	require.NoError(t, err)
	require.Equal(t, plan.ID, current.PlanID)
	require.True(t, current.AllowsCreditPurchase())
}

func TestSponsorshipEligibility(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	plan := sponsorshipPlan(t, db)
	s, token, err := billingmodels.CreateSponsorship(db, "", plan.ID, 1, r.Account.ID)
	require.NoError(t, err)
	plan.RequirePaymentMethod = true
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, _, err = billingmodels.CreateSponsorship(db, "", plan.ID, 1, r.Account.ID)
	require.ErrorIs(t, err, billingmodels.ErrInvalidSponsorship)
	_, err = billingmodels.RedeemSponsorship(db, token, r.Organization.ID, r.Account.ID)
	require.ErrorIs(t, err, billingmodels.ErrSponsorshipUnavailable)
	plan.RequirePaymentMethod = false
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, err = billingmodels.RevokeSponsorship(db, s.ID)
	require.NoError(t, err)
	_, err = billingmodels.PreviewSponsorship(db, token)
	require.ErrorIs(t, err, billingmodels.ErrSponsorshipUnavailable)

	orgID := r.Organization.ID
	plan.Visibility, plan.CreditAmountCents = "public", 0
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, err = billingmodels.ActivateOrganizationBillingPlan(db, orgID, plan.Key)
	require.NoError(t, err)
	ids, err := billingmodels.EligibleSponsorshipOrganizations(db, []uuid.UUID{orgID})
	require.NoError(t, err)
	require.Contains(t, ids, orgID)
	require.NoError(t, db.Model(&billingmodels.OrganizationBillingPlan{}).Where("organization_id = ?", orgID).
		Updates(map[string]any{"plan_source": "polar", "polar_subscription_id": "sub", "polar_subscription_status": "paused"}).Error)
	ids, err = billingmodels.EligibleSponsorshipOrganizations(db, []uuid.UUID{orgID})
	require.NoError(t, err)
	require.Empty(t, ids)
}

func TestConcurrentSponsorshipRedemption(t *testing.T) {
	for _, sameLink := range []bool{false, true} {
		r := support.Setup(t)
		db := database.DB(t.Context())
		plan := sponsorshipPlan(t, db)
		_, first, err := billingmodels.CreateSponsorship(db, "", plan.ID, 6, r.Account.ID)
		require.NoError(t, err)
		other, err := models.CreateAccount("Other", uuid.NewString()+"@example.com")
		require.NoError(t, err)
		accounts := []uuid.UUID{r.Account.ID, other.ID}
		second := first
		orgIDs := []uuid.UUID{r.Organization.ID, r.Organization.ID}
		want := billingmodels.ErrSponsorshipUnavailable
		if sameLink {
			orgIDs[1] = support.CreateOrganization(t, r, r.User).ID
		} else {
			_, second, err = billingmodels.CreateSponsorship(db, "", plan.ID, 6, r.Account.ID)
			require.NoError(t, err)
			want = billingmodels.ErrSponsorshipOrganizationIneligible
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var errs [2]error
		for i, token := range []string{first, second} {
			wg.Go(func() {
				<-start
				_, errs[i] = billingmodels.RedeemSponsorship(db, token, orgIDs[i], accounts[i])
			})
		}
		close(start)
		wg.Wait()
		if errs[0] != nil {
			errs[0], errs[1] = errs[1], errs[0]
		}
		require.NoError(t, errs[0])
		require.ErrorIs(t, errs[1], want)
		if !sameLink {
			list, err := billingmodels.ListSponsorships(db)
			require.NoError(t, err)
			require.Contains(t, []string{list[0].Status(time.Now()), list[1].Status(time.Now())}, "pending")
		}
	}
}

func TestSponsorshipRefresh(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	plan := sponsorshipPlan(t, db)
	_, token, err := billingmodels.CreateSponsorship(db, "", plan.ID, 2, r.Account.ID)
	require.NoError(t, err)
	s, err := billingmodels.RedeemSponsorship(db, token, r.Organization.ID, r.Account.ID)
	require.NoError(t, err)
	s, err = billingmodels.ExtendSponsorship(db, s.ID, 1)
	require.NoError(t, err)
	require.Equal(t, 3, s.Months)
	plan.RequirePaymentMethod = true
	require.ErrorIs(t, billingmodels.SaveBillingPlan(db, &plan), billingmodels.ErrCatalogPlan)
	plan.RequirePaymentMethod = false
	plan.CreditAmountCents = 7000
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	require.Equal(t, billingmodels.CentsToMicros(5000), describeCredit(t, db, r.Organization.ID).IncludedRemainingMicros)
	// A January 31 redemption has a short February but returns to the 31st in March.
	now := time.Now().UTC().Truncate(time.Microsecond)
	january := now.AddDate(0, 0, 31-now.YearDay()).AddDate(-1, 0, 0)
	february := january.AddDate(0, 2, -31)
	march := january.AddDate(0, 2, 0)
	april := january.AddDate(0, 3, -1)
	require.NoError(t, db.Model(s).Updates(map[string]any{
		"redeemed_at": january, "next_grant_at": february, "ends_at": april,
	}).Error)
	require.NoError(t, db.Model(&billingmodels.OrganizationLLMCreditGrant{}).
		Where("organization_id = ? AND kind = 'included'", r.Organization.ID).
		Updates(map[string]any{"created_at": january, "expires_at": february}).Error)
	var wg sync.WaitGroup
	var errs [2]error
	for i := range errs {
		wg.Go(func() {
			errs[i] = billingmodels.SyncSponsorshipGrants(db, february)
		})
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.NoError(t, billingmodels.SyncSponsorshipGrants(db, march))
	require.NoError(t, billingmodels.SyncSponsorshipGrants(db, april))
	var grants []billingmodels.OrganizationLLMCreditGrant
	require.NoError(t, db.Where("organization_id = ? AND kind = 'included'", r.Organization.ID).Order("expires_at").Find(&grants).Error)
	require.Len(t, grants, 3)
	require.Equal(t, billingmodels.CentsToMicros(7000), grants[1].AmountMicros)
	require.True(t, grants[1].ExpiresAt.Equal(march))
	require.True(t, grants[2].ExpiresAt.Equal(april))
	_, err = billingmodels.ExtendSponsorship(db, s.ID, 1)
	require.ErrorIs(t, err, billingmodels.ErrSponsorshipUnavailable)
	current, err := billingmodels.ResolveOrganizationBillingPlan(db, r.Organization.ID)
	require.NoError(t, err)
	require.Equal(t, plan.ID, current.PlanID)
	require.True(t, current.AllowsCreditPurchase())
	_, renewal, err := billingmodels.CreateSponsorship(db, "", plan.ID, 1, r.Account.ID)
	require.NoError(t, err)
	_, err = billingmodels.RedeemSponsorship(db, renewal, r.Organization.ID, r.Account.ID)
	require.NoError(t, err)
	require.Equal(t, billingmodels.CentsToMicros(7000), describeCredit(t, db, r.Organization.ID).IncludedRemainingMicros)
}

func TestSponsorshipPreservesUsedTopup(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	expireWelcomeGrant(t, db, orgID)
	_, err := billingmodels.AddTopupLLMCreditGrant(db, orgID, billingmodels.CentsToMicros(10000), uuid.NewString())
	require.NoError(t, err)
	execution := dispatchWorkOrderExecution(t, r)
	recordHostedPromptUsage(t, db, orgID, requireExecutionRunID(t, execution))
	before := describeCredit(t, db, orgID)
	require.Positive(t, before.BilledMicros)
	plan := sponsorshipPlan(t, db)
	_, token, err := billingmodels.CreateSponsorship(db, "", plan.ID, 6, r.Account.ID)
	require.NoError(t, err)
	_, err = billingmodels.RedeemSponsorship(db, token, orgID, r.Account.ID)
	require.NoError(t, err)
	after := describeCredit(t, db, orgID)
	require.Equal(t, before.PurchasedRemainingMicros, after.PurchasedRemainingMicros)
	require.Equal(t, billingmodels.CentsToMicros(plan.CreditAmountCents), after.IncludedRemainingMicros)
	recordHostedPromptUsage(t, db, orgID, requireExecutionRunID(t, execution))
	require.NoError(t, db.Model(&billingmodels.OrganizationLLMCreditGrant{}).
		Where("organization_id = ? AND kind = 'included'", orgID).Update("expires_at", time.Now()).Error)
	expired := describeCredit(t, db, orgID)
	require.Equal(t, before.PurchasedRemainingMicros, expired.PurchasedRemainingMicros)
	require.Zero(t, expired.IncludedRemainingMicros)
	balances, err := billingmodels.RemainingHostedCreditMicros(db, []uuid.UUID{orgID})
	require.NoError(t, err)
	require.Equal(t, before.PurchasedRemainingMicros, balances[orgID])
}

func TestSponsorshipCreditAdjustments(t *testing.T) {
	for _, scenario := range []string{"redeem after adjustment", "reduce remaining credit", "set trial credit"} {
		t.Run(scenario, func(t *testing.T) {
			restoreInstallationLLMSettings(t)
			r := support.Setup(t)
			db := database.DB(t.Context())
			orgID := r.Organization.ID
			require.NoError(t, db.Where("organization_id = ? AND kind = ?", orgID, billingmodels.LLMCreditGrantKindWelcome).
				Delete(&billingmodels.OrganizationLLMCreditGrant{}).Error)
			purchased := billingmodels.CentsToMicros(10000)
			_, err := billingmodels.AddTopupLLMCreditGrant(db, orgID, purchased, uuid.NewString())
			require.NoError(t, err)
			plan := sponsorshipPlan(t, db)
			_, token, err := billingmodels.CreateSponsorship(db, "", plan.ID, 6, r.Account.ID)
			require.NoError(t, err)
			redeem := func() {
				t.Helper()
				_, err := billingmodels.RedeemSponsorship(db, token, orgID, r.Account.ID)
				require.NoError(t, err)
			}
			adjust := func(bucket string, current, target int64) {
				t.Helper()
				_, err := billingmodels.AdjustOrganizationLLMCreditBalance(db, billingmodels.CreditBalanceAdjustment{
					OrganizationID: orgID, Bucket: bucket, ExpectedMicros: current, TargetMicros: target,
					ExpirationChoice: new("at"), ExpiresAt: new(time.Now().Add(time.Hour)), ActorAccountID: &r.Account.ID,
				})
				require.NoError(t, err)
			}
			if scenario != "redeem after adjustment" {
				redeem()
			}
			execution := dispatchWorkOrderExecution(t, r)
			recordHostedPromptUsage(t, db, orgID, requireExecutionRunID(t, execution))
			before := describeCredit(t, db, orgID)
			require.Positive(t, before.BilledMicros)
			extra := before.BilledMicros / 2
			included := billingmodels.CentsToMicros(plan.CreditAmountCents) - before.BilledMicros
			var trial int64
			switch scenario {
			case "redeem after adjustment":
				adjust(billingmodels.CreditBalanceBucketIncluded, 0, extra)
				require.Equal(t, purchased, describeCredit(t, db, orgID).PurchasedRemainingMicros)
				redeem()
				included = billingmodels.CentsToMicros(plan.CreditAmountCents) + extra
			case "reduce remaining credit":
				adjust(billingmodels.CreditBalanceBucketIncluded, included, included+extra)
				require.Equal(t, included+extra, describeCredit(t, db, orgID).IncludedRemainingMicros)
				adjust(billingmodels.CreditBalanceBucketIncluded, included+extra, 0)
				included = 0
			case "set trial credit":
				_, err = billingmodels.SetAdminOrganizationPlan(db, orgID, billingmodels.BillingPlanTrial, nil)
				require.NoError(t, err)
				trial = billingmodels.CentsToMicros(1000)
				adjust(billingmodels.CreditBalanceBucketTrial, 0, trial)
			}
			after := describeCredit(t, db, orgID)
			require.Equal(t, purchased, after.PurchasedRemainingMicros)
			require.Equal(t, included, after.IncludedRemainingMicros)
			require.Equal(t, trial, after.WelcomeRemainingMicros)
			balances, err := billingmodels.RemainingHostedCreditMicros(db, []uuid.UUID{orgID})
			require.NoError(t, err)
			require.Equal(t, purchased+included+trial, balances[orgID])
		})
	}
}

func TestSponsorshipPreservesSpendWhenTrialReopens(t *testing.T) {
	restoreInstallationLLMSettings(t)
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	welcome := requireWelcomeGrant(t, db, orgID)
	expireWelcomeGrant(t, db, orgID)
	plan := sponsorshipPlan(t, db)
	_, token, err := billingmodels.CreateSponsorship(db, "", plan.ID, 6, r.Account.ID)
	require.NoError(t, err)
	_, err = billingmodels.RedeemSponsorship(db, token, orgID, r.Account.ID)
	require.NoError(t, err)

	execution := dispatchWorkOrderExecution(t, r)
	recordHostedPromptUsage(t, db, orgID, requireExecutionRunID(t, execution))
	before := describeCredit(t, db, orgID)
	require.Positive(t, before.BilledMicros)
	require.Equal(t, billingmodels.CentsToMicros(plan.CreditAmountCents)-before.BilledMicros, before.IncludedRemainingMicros)

	trialEnd := time.Now().AddDate(0, 0, 14)
	_, err = billingmodels.SetAdminOrganizationPlan(db, orgID, billingmodels.BillingPlanTrial, &trialEnd)
	require.NoError(t, err)
	after := describeCredit(t, db, orgID)
	require.Equal(t, before.IncludedRemainingMicros, after.IncludedRemainingMicros)
	require.Equal(t, welcome.AmountMicros, after.WelcomeRemainingMicros)

	trialTarget := billingmodels.CentsToMicros(1500)
	_, err = billingmodels.AdjustOrganizationLLMCreditBalance(db, billingmodels.CreditBalanceAdjustment{
		OrganizationID: orgID, Bucket: billingmodels.CreditBalanceBucketTrial,
		ExpectedMicros: after.WelcomeRemainingMicros, TargetMicros: trialTarget,
	})
	require.NoError(t, err)
	after = describeCredit(t, db, orgID)
	require.Equal(t, before.IncludedRemainingMicros, after.IncludedRemainingMicros)
	require.Equal(t, trialTarget, after.WelcomeRemainingMicros)

	recordHostedPromptUsage(t, db, orgID, requireExecutionRunID(t, execution))
	final := describeCredit(t, db, orgID)
	newSpend := final.BilledMicros - before.BilledMicros
	require.Positive(t, newSpend)
	require.Equal(t, trialTarget-newSpend, final.WelcomeRemainingMicros)
	require.Equal(t, before.IncludedRemainingMicros, final.IncludedRemainingMicros)
	balances, err := billingmodels.RemainingHostedCreditMicros(db, []uuid.UUID{orgID})
	require.NoError(t, err)
	require.Equal(t, final.RemainingMicros, balances[orgID])
}
