package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrAccountBanned     = errors.New("permanent ban requires operator intervention")
	ErrInvalidAbuseEvent = errors.New("incident is not eligible for confirmation")
)

type AccountAbuseRules struct {
	Requests           int `json:"requests"`
	FailedEndpoints    int `json:"failedEndpoints"`
	AdminAttempts      int `json:"adminAttempts"`
	InternalAttempts   int `json:"internalAttempts"`
	Signals            int `json:"signals"`
	ConfirmedIncidents int `json:"confirmedIncidents"`
	WindowSeconds      int `json:"windowSeconds"`
	ThrottleSeconds    int `json:"throttleSeconds"`
	RestrictSeconds    int `json:"restrictSeconds"`
	SuspendSeconds     int `json:"suspendSeconds"`
	SignalSeconds      int `json:"signalSeconds"`
}

type AbuseObservation struct {
	Request         bool
	FailedEndpoint  string
	Admin, Internal bool
}

type accountAbuseState struct {
	AccountID uuid.UUID     `gorm:"primaryKey"`
	Activity  abuseActivity `gorm:"serializer:json;type:jsonb"`
}

type abuseActivity struct {
	Requests, Admin, Internal []int64
	Failures                  map[string]int64
	Signals                   map[string]int64
	LimitedUntil              time.Time
}

type AccountAbuseEvent struct {
	ID                       uuid.UUID `gorm:"primaryKey;default:uuid_generate_v4()"`
	AccountID                uuid.UUID
	Action, Evidence         string
	CreatedAt                time.Time
	ConfirmedBy              *uuid.UUID
	ConfirmedAt, NotifyAfter *time.Time
}

func ParseAccountAbuseRules(raw string) (*AccountAbuseRules, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	rules := &AccountAbuseRules{
		Requests: 300, FailedEndpoints: 50, AdminAttempts: 3, InternalAttempts: 3,
		Signals: 2, ConfirmedIncidents: 2, WindowSeconds: 60, ThrottleSeconds: 300,
		RestrictSeconds: 3600, SuspendSeconds: 3600, SignalSeconds: 86400,
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rules); err != nil {
		return nil, fmt.Errorf("invalid ACCOUNT_ABUSE_RULES: %w", err)
	}
	if rules == nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("ACCOUNT_ABUSE_RULES must be one JSON object")
	}
	for _, limit := range []int{rules.Requests, rules.FailedEndpoints, rules.AdminAttempts, rules.InternalAttempts} {
		if limit < 1 || limit > 10000 {
			return nil, errors.New("request limits must be between 1 and 10000")
		}
	}
	for _, seconds := range []int{rules.WindowSeconds, rules.ThrottleSeconds, rules.RestrictSeconds, rules.SuspendSeconds, rules.SignalSeconds} {
		if seconds < 1 || seconds > 31536000 {
			return nil, errors.New("abuse durations must be between 1 second and 1 year")
		}
	}
	if rules.Signals < 2 || rules.Signals > 4 || rules.ConfirmedIncidents < 2 {
		return nil, errors.New("require 2 to 4 independent signals and at least 2 confirmed incidents")
	}
	return rules, nil
}

// Record serializes decisions across API replicas. Never hold a lock while serving the request.
func (rules *AccountAbuseRules) Record(db *gorm.DB, id uuid.UUID, observation AbuseObservation, now time.Time) (time.Time, error) {
	var until time.Time
	var suspended bool
	err := db.Transaction(func(tx *gorm.DB) error {
		account, err := LockAccount(tx, id)
		if err != nil {
			return err
		}
		if account.IsBlocked() {
			return ErrAccountBlocked
		}
		state := accountAbuseState{AccountID: id}
		if err := tx.First(&state).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		a := &state.Activity
		if observation.Request && now.Before(a.LimitedUntil) {
			until = a.LimitedUntil
			return nil
		}
		signal := a.observe(rules, observation, now)
		if signal != "" {
			if err := a.enforce(tx, account, rules, signal, now); err != nil {
				return err
			}
		}
		suspended = account.IsBlocked()
		until = a.LimitedUntil
		return tx.Save(&state).Error
	})
	if err == nil && suspended && observation.Request {
		return until, ErrAccountBlocked
	}
	return until, err
}

func (a *abuseActivity) observe(r *AccountAbuseRules, o AbuseObservation, now time.Time) string {
	cutoff := now.UnixMilli() - int64(r.WindowSeconds)*1000
	recent := func(times []int64) []int64 {
		return slices.DeleteFunc(times, func(t int64) bool { return t <= cutoff })
	}
	a.Requests = recent(a.Requests)
	a.Admin = recent(a.Admin)
	a.Internal = recent(a.Internal)
	maps.DeleteFunc(a.Failures, func(_ string, t int64) bool { return t <= cutoff })
	switch {
	case o.Request:
		a.Requests = append(a.Requests, now.UnixMilli())
		if len(a.Requests) > r.Requests {
			return "request volume"
		}
	case o.Internal:
		a.Internal = append(a.Internal, now.UnixMilli())
		if len(a.Internal) >= r.InternalAttempts {
			return "internal network"
		}
	case o.Admin:
		a.Admin = append(a.Admin, now.UnixMilli())
		if len(a.Admin) >= r.AdminAttempts {
			a.Admin = a.Admin[len(a.Admin)-r.AdminAttempts:]
			if a.Signals["admin access"] <= cutoff {
				return "admin access"
			}
		}
	case o.FailedEndpoint != "":
		if a.Failures == nil {
			a.Failures = make(map[string]int64)
		}
		a.Failures[o.FailedEndpoint] = now.UnixMilli()
		if len(a.Failures) >= r.FailedEndpoints {
			return "distinct failures"
		}
	}
	return ""
}

func (a *abuseActivity) enforce(tx *gorm.DB, account *Account, r *AccountAbuseRules, signal string, now time.Time) error {
	if a.Signals == nil {
		a.Signals = make(map[string]int64)
	}
	maps.DeleteFunc(a.Signals, func(_ string, t int64) bool { return t <= now.UnixMilli()-int64(r.SignalSeconds)*1000 })
	a.Signals[signal] = now.UnixMilli()
	evidence := fmt.Sprintf("%s in %ds. Requests %d, distinct failures %d, denied admin attempts %d, blocked destinations %d. Signals in %ds: %s",
		signal, r.WindowSeconds, len(a.Requests), len(a.Failures), len(a.Admin), len(a.Internal),
		r.SignalSeconds, strings.Join(slices.Sorted(maps.Keys(a.Signals)), ", "))
	after := func(seconds int) time.Time { return now.Add(time.Duration(seconds) * time.Second) }
	action := "investigation"
	switch {
	case len(a.Signals) >= r.Signals:
		action = "pending review"
		if err := account.Block(tx, now); err != nil {
			return err
		}
	case signal == "internal network":
		action = "temporary suspension"
		expiry := after(r.SuspendSeconds)
		if err := account.suspend(tx, now, &expiry); err != nil {
			return err
		}
		evidence += " Until " + expiry.UTC().Format(time.RFC3339)
	case signal == "distinct failures":
		action = "restriction"
		a.LimitedUntil = after(r.RestrictSeconds)
		a.Failures = nil
	case signal == "request volume":
		action = "throttle"
		a.LimitedUntil = after(r.ThrottleSeconds)
		a.Requests = nil
	}
	if account.IsBlocked() {
		*a = abuseActivity{Signals: a.Signals}
	}
	if a.LimitedUntil.After(now) {
		evidence += " Restricted until " + a.LimitedUntil.UTC().Format(time.RFC3339)
	}
	return recordAbuseEvent(tx, account.ID, action, evidence, now)
}

func recordAbuseEvent(tx *gorm.DB, id uuid.UUID, action, evidence string, now time.Time) error {
	return tx.Create(&AccountAbuseEvent{AccountID: id, Action: action, Evidence: evidence, CreatedAt: now, NotifyAfter: &now}).Error
}

// Review requires an explicit incident ID. Only incidents after the previous review can count again.
func (rules *AccountAbuseRules) Review(db *gorm.DB, id, admin, incident uuid.UUID) error {
	return db.Transaction(func(tx *gorm.DB) error {
		account, err := LockAccount(tx, id)
		if err != nil {
			return err
		}
		now := time.Now()
		if account.BannedAt != nil {
			return ErrAccountBanned
		}
		if incident == uuid.Nil {
			if account.BlockedAt != nil {
				return nil
			}
			if err := account.Block(tx, now); err != nil {
				return err
			}
			return recordAbuseEvent(tx, id, "administrator suspension", "Blocked by administrator "+admin.String(), now)
		}
		if rules == nil {
			return ErrInvalidAbuseEvent
		}
		confirmed := tx.Model(&AccountAbuseEvent{}).Where("account_id = ? AND confirmed_at IS NOT NULL", id)
		result := tx.Model(&AccountAbuseEvent{}).Where("id = ? AND account_id = ? AND confirmed_at IS NULL", incident, id).
			Where("action IN ?", []string{"temporary suspension", "pending review", "investigation", "restriction", "throttle"}).
			Where("created_at > COALESCE((?), '-infinity'::timestamptz)", confirmed.Select("max(confirmed_at)")).
			Updates(map[string]any{"confirmed_at": now, "confirmed_by": admin})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInvalidAbuseEvent
		}
		var count int64
		if err := tx.Model(&AccountAbuseEvent{}).Where("account_id = ? AND confirmed_at IS NOT NULL", id).Count(&count).Error; err != nil {
			return err
		}
		if err := account.Block(tx, now); err != nil {
			return err
		}
		action := "confirmed abuse"
		if count >= int64(rules.ConfirmedIncidents) {
			action = "permanent ban"
			if err := tx.Model(account).Update("banned_at", now).Error; err != nil {
				return err
			}
		}
		return recordAbuseEvent(tx, id, action, fmt.Sprintf("Administrator %s confirmed incident %s. Confirmed incidents %d.", admin, incident, count), now)
	})
}

// ClaimAbuseAlert leases one alert so a failed delivery or process restart cannot lose it.
func ClaimAbuseAlert(db *gorm.DB, now time.Time) (*AccountAbuseEvent, error) {
	var event AccountAbuseEvent
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Where("notify_after <= ?", now).Order("notify_after").First(&event).Error; err != nil {
			return err
		}
		return tx.Model(&event).Update("notify_after", now.Add(time.Minute)).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &event, err
}

func (e *AccountAbuseEvent) MarkDelivered(db *gorm.DB) error {
	return db.Model(e).Update("notify_after", nil).Error
}
