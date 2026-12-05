package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

type FeatureRepository interface {
	Overrides(ctx context.Context, userID uuid.UUID) (map[string]domain.FeatureOverride, error)
	Usage(ctx context.Context, userID uuid.UUID, day string) (map[string]int, error)
	// Credits returns the purchased balances by feature.
	Credits(ctx context.Context, userID uuid.UUID) (map[string]int, error)
	// Consume takes n units atomically: the day's free units first (up to limit), then purchased
	// credits. ok=false → n does not fit into both together; nothing changed, res.Credits is the balance.
	Consume(ctx context.Context, userID uuid.UUID, feature, day string, n, limit int) (res domain.ConsumeResult, ok bool, err error)
	// Refund gives res back to the sources it was taken from.
	Refund(ctx context.Context, userID uuid.UUID, feature, day string, res domain.ConsumeResult) error
	SetOverride(ctx context.Context, userID uuid.UUID, feature string, enabled bool, dailyLimit *int) error
	// CountDaily adds 1 to the day's count of counter (a usage key that is no feature) if it is
	// below limit; ok=false → at the limit, nothing changed.
	CountDaily(ctx context.Context, userID uuid.UUID, counter, day string, limit int) (ok bool, err error)
	// UncountDaily takes 1 back from the day's count of counter (never below 0).
	UncountDaily(ctx context.Context, userID uuid.UUID, counter, day string) error
}

// FeatureService decides what a user may do: per-user on/off switches and daily limits, with
// purchased credits spent once a day's free units run out.
type FeatureService struct {
	repo FeatureRepository
	now  func() time.Time
}

// FeatureOption customizes a FeatureService.
type FeatureOption func(*FeatureService)

// WithFeatureClock replaces the clock (tests).
func WithFeatureClock(now func() time.Time) FeatureOption {
	return func(s *FeatureService) { s.now = now }
}

func NewFeatureService(repo FeatureRepository, opts ...FeatureOption) *FeatureService {
	s := &FeatureService{repo: repo, now: time.Now}
	for _, o := range opts {
		o(s)
	}
	return s
}

func (s *FeatureService) day() string { return domain.FeatureDay(s.now()) }

func buildState(spec domain.FeatureSpec, ov map[string]domain.FeatureOverride, usage, credits map[string]int) domain.FeatureState {
	st := domain.FeatureState{Feature: spec.Name, Enabled: !spec.DisabledByDefault, DefaultLimit: spec.DefaultLimit, DailyLimit: spec.DefaultLimit,
		UsedToday: usage[spec.Name], Credits: credits[spec.Name]}
	if o, ok := ov[spec.Name]; ok {
		st.Enabled = o.Enabled
		if o.DailyLimit != nil {
			st.LimitOverride = o.DailyLimit
			st.DailyLimit = o.DailyLimit
		}
	}
	if st.DailyLimit != nil {
		rem := max(*st.DailyLimit-st.UsedToday, 0)
		st.Remaining = &rem
	}
	return st
}

// States returns every catalog feature merged with the user's overrides, today's usage and the
// purchased balances.
func (s *FeatureService) States(ctx context.Context, userID uuid.UUID) ([]domain.FeatureState, error) {
	ov, err := s.repo.Overrides(ctx, userID)
	if err != nil {
		return nil, err
	}
	usage, err := s.repo.Usage(ctx, userID, s.day())
	if err != nil {
		return nil, err
	}
	credits, err := s.repo.Credits(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.FeatureState, 0, len(domain.FeatureCatalog))
	for _, spec := range domain.FeatureCatalog {
		out = append(out, buildState(spec, ov, usage, credits))
	}
	return out, nil
}

// State returns one feature's state; an unknown feature is ErrValidation.
func (s *FeatureService) State(ctx context.Context, userID uuid.UUID, feature string) (domain.FeatureState, error) {
	if !domain.IsFeature(feature) {
		return domain.FeatureState{}, fmt.Errorf("%w: unknown feature", domain.ErrValidation)
	}
	states, err := s.States(ctx, userID)
	if err != nil {
		return domain.FeatureState{}, err
	}
	for _, st := range states {
		if st.Feature == feature {
			return st, nil
		}
	}
	return domain.FeatureState{}, domain.ErrNotFound
}

// effective returns whether the feature is on and its limit (nil = unlimited).
func (s *FeatureService) effective(ctx context.Context, userID uuid.UUID, feature string) (limit *int, err error) {
	spec, ok := domain.FeatureByName(feature)
	if !ok {
		return nil, fmt.Errorf("%w: unknown feature", domain.ErrValidation)
	}
	ov, err := s.repo.Overrides(ctx, userID)
	if err != nil {
		return nil, err
	}
	limit = spec.DefaultLimit
	enabled := !spec.DisabledByDefault
	if o, ok := ov[feature]; ok {
		enabled = o.Enabled
		if o.DailyLimit != nil {
			limit = o.DailyLimit
		}
	}
	if !enabled {
		return nil, domain.ErrFeatureDisabled
	}
	return limit, nil
}

// Require: ErrFeatureDisabled when the admin switched the feature off for this user.
func (s *FeatureService) Require(ctx context.Context, userID uuid.UUID, feature string) error {
	_, err := s.effective(ctx, userID, feature)
	return err
}

// Consume uses n units atomically: today's free units first, then purchased credits. An
// unlimited feature records nothing and never touches the credits (res.DailyRemaining is nil).
// When n does not fit into what is left of today plus the credits → ErrDailyLimit (carrying the
// limit and the balance) and nothing is charged.
func (s *FeatureService) Consume(ctx context.Context, userID uuid.UUID, feature string, n int) (domain.ConsumeResult, error) {
	if n <= 0 {
		return domain.ConsumeResult{}, fmt.Errorf("%w: n must be positive", domain.ErrValidation)
	}
	limit, err := s.effective(ctx, userID, feature)
	if err != nil {
		return domain.ConsumeResult{}, err
	}
	if limit == nil {
		credits, err := s.repo.Credits(ctx, userID)
		if err != nil {
			return domain.ConsumeResult{}, err
		}
		return domain.ConsumeResult{Credits: credits[feature]}, nil
	}
	res, ok, err := s.repo.Consume(ctx, userID, feature, s.day(), n, *limit)
	if err != nil {
		return domain.ConsumeResult{}, err
	}
	if !ok {
		return domain.ConsumeResult{}, &domain.DailyLimitError{Limit: *limit, Credits: res.Credits}
	}
	return res, nil
}

// SpendCredits takes n units from the purchased balance only, never from today's free units (a
// photo the free units may not pay for). When the balance is short → ErrDailyLimit carrying it,
// and nothing is charged. res.DailyRemaining is nil: no free unit was looked at.
func (s *FeatureService) SpendCredits(ctx context.Context, userID uuid.UUID, feature string, n int) (domain.ConsumeResult, error) {
	if n <= 0 {
		return domain.ConsumeResult{}, fmt.Errorf("%w: n must be positive", domain.ErrValidation)
	}
	limit, err := s.effective(ctx, userID, feature)
	if err != nil {
		return domain.ConsumeResult{}, err
	}
	res, ok, err := s.repo.Consume(ctx, userID, feature, s.day(), n, 0) // a limit of 0: all from the balance
	if err != nil {
		return domain.ConsumeResult{}, err
	}
	if !ok {
		e := &domain.DailyLimitError{Credits: res.Credits}
		if limit != nil {
			e.Limit = *limit
		}
		return domain.ConsumeResult{}, e
	}
	res.DailyRemaining = nil
	return res, nil
}

// CountDaily counts one use of counter, a daily count that is no feature of the catalog
// (domain.PhotoVisionCounter), if today's count is below limit. ok=false → today's are used up
// and nothing changed. day is the day counted, for UncountDaily.
func (s *FeatureService) CountDaily(ctx context.Context, userID uuid.UUID, counter string, limit int) (day string, ok bool, err error) {
	if domain.IsFeature(counter) { // its usage row is the feature's own
		return "", false, fmt.Errorf("%w: %s is a feature, not a counter", domain.ErrValidation, counter)
	}
	day = s.day()
	ok, err = s.repo.CountDaily(ctx, userID, counter, day, limit)
	return day, ok, err
}

// UncountDaily gives back one use of counter that CountDaily counted on day.
func (s *FeatureService) UncountDaily(ctx context.Context, userID uuid.UUID, counter, day string) error {
	if domain.IsFeature(counter) {
		return fmt.Errorf("%w: %s is a feature, not a counter", domain.ErrValidation, counter)
	}
	return s.repo.UncountDaily(ctx, userID, counter, day)
}

// Refund gives a Consume back (a failed AI call must not cost the user anything): the free units
// to the day they were taken from, the credits to the balance.
func (s *FeatureService) Refund(ctx context.Context, userID uuid.UUID, feature string, res domain.ConsumeResult) error {
	if (res.FromDaily <= 0 && res.FromCredits <= 0) || !domain.IsFeature(feature) {
		return nil
	}
	day := res.Day
	if day == "" {
		day = s.day()
	}
	return s.repo.Refund(ctx, userID, feature, day, res)
}

// Set stores the admin override; dailyLimit nil = use the default limit.
func (s *FeatureService) Set(ctx context.Context, userID uuid.UUID, feature string, enabled bool, dailyLimit *int) error {
	if !domain.IsFeature(feature) {
		return fmt.Errorf("%w: unknown feature", domain.ErrValidation)
	}
	if dailyLimit != nil && *dailyLimit < 0 {
		return fmt.Errorf("%w: daily_limit must be >= 0", domain.ErrValidation)
	}
	return s.repo.SetOverride(ctx, userID, feature, enabled, dailyLimit)
}
