package postgres

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
	"learnwords/internal/service"
)

// photoLimit mirrors the catalog default of photo_import.
const photoLimit = 10

func TestFeatures_ParallelConsumeNeverExceedsLimit(t *testing.T) {
	f := newMoveFixture(t)
	svc := service.NewFeatureService(NewFeatureRepository(f.pool))
	ctx := context.Background()

	var ok, limited atomic.Int32
	var wg sync.WaitGroup
	for range 2*photoLimit + 5 { // far more tries than the limit
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch _, err := svc.Consume(ctx, f.user, domain.FeaturePhotoImport, 1); {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, domain.ErrDailyLimit):
				limited.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != photoLimit || limited.Load() != photoLimit+5 {
		t.Fatalf("succeeded %d, limited %d; want %d and %d", ok.Load(), limited.Load(), photoLimit, photoLimit+5)
	}
	if st, _ := svc.State(ctx, f.user, domain.FeaturePhotoImport); st.UsedToday != photoLimit || *st.Remaining != 0 {
		t.Errorf("state: %+v", st)
	}
}

func TestFeatures_Postgres_FirstInsertChecksLimit_ResetRefundSet(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 29, 10, 0, 0, 0, time.UTC)
	svc := service.NewFeatureService(NewFeatureRepository(f.pool), service.WithFeatureClock(func() time.Time { return now }))

	// the very first insert may not exceed the limit either
	if _, err := svc.Consume(ctx, f.user, domain.FeaturePhotoImport, photoLimit+1); !errors.Is(err, domain.ErrDailyLimit) {
		t.Fatalf("more than the limit on a fresh day: %v", err)
	}
	if st, _ := svc.State(ctx, f.user, domain.FeaturePhotoImport); st.UsedToday != 0 {
		t.Errorf("nothing may be charged: %+v", st)
	}
	if _, err := svc.Consume(ctx, f.user, domain.FeaturePhotoImport, photoLimit); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Consume(ctx, f.user, domain.FeaturePhotoImport, 1); !errors.Is(err, domain.ErrDailyLimit) {
		t.Fatalf("over: %v", err)
	}

	// refund, floor at 0
	_ = svc.Refund(ctx, f.user, domain.FeaturePhotoImport, domain.ConsumeResult{FromDaily: 1})
	if st, _ := svc.State(ctx, f.user, domain.FeaturePhotoImport); st.UsedToday != photoLimit-1 {
		t.Errorf("after refund: %+v", st)
	}
	_ = svc.Refund(ctx, f.user, domain.FeaturePhotoImport, domain.ConsumeResult{FromDaily: 99})
	if st, _ := svc.State(ctx, f.user, domain.FeaturePhotoImport); st.UsedToday != 0 {
		t.Errorf("refund floor: %+v", st)
	}

	// resets on the next Tashkent day: 19:30 UTC is already the next day there
	_, _ = svc.Consume(ctx, f.user, domain.FeaturePhotoImport, photoLimit)
	now = time.Date(2026, 10, 29, 19, 30, 0, 0, time.UTC)
	if res, err := svc.Consume(ctx, f.user, domain.FeaturePhotoImport, 1); err != nil || *res.DailyRemaining != photoLimit-1 {
		t.Errorf("next day: %+v %v", res, err)
	}

	// override upsert, and an unknown user
	if err := svc.Set(ctx, f.user, domain.FeaturePhotoImport, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.Require(ctx, f.user, domain.FeaturePhotoImport); !errors.Is(err, domain.ErrFeatureDisabled) {
		t.Errorf("disabled: %v", err)
	}
	if err := svc.Set(ctx, uuid.New(), domain.FeaturePhotoImport, true, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown user: %v", err)
	}
}

// photo_vision is a daily count in feature_usage: parallel requests never go over its limit, a
// give-back never takes it below 0, and it is not photo_import's usage. SpendCredits pays from the
// bought balance only.
func TestFeatures_Postgres_DailyCounter_SpendCredits(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	repo := NewFeatureRepository(f.pool)
	svc := service.NewFeatureService(repo)

	var ok, refused atomic.Int32
	var wg sync.WaitGroup
	for range domain.FreeVisionPhotos + 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch _, counted, err := svc.CountDaily(ctx, f.user, domain.PhotoVisionCounter, domain.FreeVisionPhotos); {
			case err != nil:
				t.Error(err)
			case counted:
				ok.Add(1)
			default:
				refused.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != domain.FreeVisionPhotos || refused.Load() != 6 {
		t.Fatalf("counted %d, refused %d; want %d and 6", ok.Load(), refused.Load(), domain.FreeVisionPhotos)
	}
	day := domain.FeatureDay(time.Now())
	usage, err := repo.Usage(ctx, f.user, day)
	if err != nil || usage[domain.PhotoVisionCounter] != domain.FreeVisionPhotos || usage[domain.FeaturePhotoImport] != 0 {
		t.Fatalf("usage %v, %v", usage, err)
	}
	for range domain.FreeVisionPhotos + 3 {
		if err := svc.UncountDaily(ctx, f.user, domain.PhotoVisionCounter, day); err != nil {
			t.Fatal(err)
		}
	}
	if usage, _ := repo.Usage(ctx, f.user, day); usage[domain.PhotoVisionCounter] != 0 {
		t.Errorf("given back below 0: %v", usage)
	}
	if counted, err := repo.CountDaily(ctx, f.user, domain.PhotoVisionCounter, day, 0); counted || err != nil {
		t.Errorf("a limit of 0: %v %v", counted, err)
	}
	if _, err := repo.CountDaily(ctx, uuid.New(), domain.PhotoVisionCounter, day, 2); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown user: %v", err)
	}

	if _, err := svc.SpendCredits(ctx, f.user, domain.FeaturePhotoImport, 1); !errors.Is(err, domain.ErrDailyLimit) {
		t.Fatalf("no balance: %v", err)
	}
	if _, err := repo.AddCredits(ctx, f.user, domain.FeaturePhotoImport, 2, domain.CreditPurchase, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	res, err := svc.SpendCredits(ctx, f.user, domain.FeaturePhotoImport, 1)
	if err != nil || res.FromCredits != 1 || res.FromDaily != 0 || res.Credits != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ := svc.State(ctx, f.user, domain.FeaturePhotoImport); st.UsedToday != 0 || st.Credits != 1 || *st.Remaining != photoLimit {
		t.Errorf("the free photos are untouched: %+v", st)
	}
}
