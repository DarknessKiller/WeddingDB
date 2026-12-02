package services

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weddingdb/internal/testutil"

	"github.com/redis/go-redis/v9"
)

func TestAuthRate_IPBurst25PerSecond(t *testing.T) {
	svc, mr := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	// Pre-seed the current per-second bucket just under the limit. Retry if
	// the wall-clock second ticks between seeding and the check.
	ok := false
	for attempt := 0; attempt < 3 && !ok; attempt++ {
		bucket := fmt.Sprintf("ratelimit:auth:ip:1.2.3.4:%d", time.Now().Unix())
		if err := mr.Set(bucket, "24"); err != nil {
			t.Fatalf("seed: %v", err)
		}
		mr.SetTTL(bucket, time.Second)
		err25 := svc.CheckAuthRate(ctx, "1.2.3.4")
		err26 := svc.CheckAuthRate(ctx, "1.2.3.4")
		ok = err25 == nil && err26 != nil
	}
	if !ok {
		t.Fatal("25th request must pass and 26th in the same second must be limited")
	}
	if err := svc.CheckAuthRate(ctx, "5.6.7.8"); err != nil {
		t.Fatalf("other IPs must be unaffected: %v", err)
	}
}

func TestLoginAccountRate_Threshold(t *testing.T) {
	svc, _ := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	email := "victim@example.com"
	for i := 0; i < 25; i++ {
		if err := svc.CheckLoginAccountRate(ctx, email, "1.2.3.4"); err != nil {
			t.Fatalf("failure %d should still be under limit: %v", i+1, err)
		}
	}
	if err := svc.CheckLoginAccountRate(ctx, email, "1.2.3.4"); err == nil {
		t.Fatal("expected account lockout after 25 failures")
	}
	if err := svc.CheckLoginAccountRate(ctx, "other@example.com", "1.2.3.4"); err != nil {
		t.Fatalf("other account must stay unaffected: %v", err)
	}
}

func TestLoginAccountRate_WindowExpiry(t *testing.T) {
	svc, mr := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	for i := 0; i < 25; i++ {
		testutil.NoErr(t, svc.CheckLoginAccountRate(ctx, "w@x.y", "1.2.3.4"))
	}
	if err := svc.CheckLoginAccountRate(ctx, "w@x.y", "1.2.3.4"); err == nil {
		t.Fatal("expected lockout before window expiry")
	}
	mr.FastForward(16 * time.Minute)
	if err := svc.CheckLoginAccountRate(ctx, "w@x.y", "1.2.3.4"); err != nil {
		t.Fatalf("expected unlocked after window: %v", err)
	}
}

func TestAuthRate_FailsOpenWithoutRedis(t *testing.T) {
	bad := redis.NewClient(&redis.Options{Addr: "localhost:1"})
	svc := &AuthService{secret: []byte("x"), redisClient: bad}
	if err := svc.CheckAuthRate(context.Background(), "1.2.3.4"); err != nil {
		t.Fatalf("expected fail-open without Redis, got %v", err)
	}
	if err := svc.CheckLoginAccountRate(context.Background(), "a@b.c", "1.2.3.4"); err != nil {
		t.Fatalf("expected fail-open without Redis, got %v", err)
	}
	svc.ReleaseLoginAccount(context.Background(), "a@b.c", "1.2.3.4") // must not panic
}

func TestRateLimit_KeyAlwaysHasTTL(t *testing.T) {
	svc, mr := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	// Seed both keys with no TTL. Incr-then-Expire-only-if-n==1 (the pre-fix
	// implementation) would leave them permanent; only ExpireNX repairs them.
	if err := mr.Set("ratelimit:login:acct:v@x.y:9.9.9.9", "0"); err != nil {
		t.Fatalf("seed login key: %v", err)
	}
	if err := mr.Set("ratelimit:reg:ip:9.9.9.9", "0"); err != nil {
		t.Fatalf("seed ip key: %v", err)
	}
	testutil.NoErr(t, svc.CheckLoginAccountRate(ctx, "V@x.y ", "9.9.9.9"))
	if ttl := mr.TTL("ratelimit:login:acct:v@x.y:9.9.9.9"); ttl <= 0 {
		t.Fatalf("failure counter TTL = %v, want > 0", ttl)
	}
	if err := svc.CheckCredentialIPRate(ctx, "9.9.9.9"); err != nil {
		t.Fatal(err)
	}
	if ttl := mr.TTL("ratelimit:reg:ip:9.9.9.9"); ttl <= 0 {
		t.Fatalf("ip counter TTL = %v, want > 0", ttl)
	}
}

func TestLoginLockout_ScopedToIP(t *testing.T) {
	svc, _ := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	for range 25 {
		testutil.NoErr(t, svc.CheckLoginAccountRate(ctx, "victim@x.y", "6.6.6.6"))
	}
	if err := svc.CheckLoginAccountRate(ctx, "victim@x.y", "6.6.6.6"); err == nil {
		t.Fatal("attacker IP should be locked out")
	}
	if err := svc.CheckLoginAccountRate(ctx, "victim@x.y", "1.1.1.1"); err != nil {
		t.Fatalf("victim's own IP must not be locked out: %v", err)
	}
}

func TestCredentialIPRate_TenPerMinute(t *testing.T) {
	svc, mr := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	for i := range 10 {
		if err := svc.CheckCredentialIPRate(ctx, "7.7.7.7"); err != nil {
			t.Fatalf("attempt %d limited early: %v", i+1, err)
		}
	}
	if err := svc.CheckCredentialIPRate(ctx, "7.7.7.7"); err == nil {
		t.Fatal("11th attempt in a minute must be limited")
	}
	mr.FastForward(61 * time.Second)
	if err := svc.CheckCredentialIPRate(ctx, "7.7.7.7"); err != nil {
		t.Fatalf("expected reset after window: %v", err)
	}
}

// Logins must not use up the per-IP cap, even while in flight: staff phones
// share one venue IP and sign in together. Only recorded failures count.
func TestLoginIPRate_CountsFailuresOnly(t *testing.T) {
	svc, _ := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	for i := range 20 {
		if err := svc.CheckLoginIPRate(ctx, "8.8.8.8"); err != nil {
			t.Fatalf("check %d without failures limited: %v", i+1, err)
		}
	}
	for range 10 {
		svc.RecordLoginIPFailure(ctx, "8.8.8.8")
	}
	if err := svc.CheckLoginIPRate(ctx, "8.8.8.8"); err == nil {
		t.Fatal("IP must be limited after 10 failures in a minute")
	}
}

// Register attempts must not share the login failure key: staff behind the
// venue NAT would be locked out of login by guests registering.
func TestCredentialIPRate_DoesNotBlockLogin(t *testing.T) {
	svc, _ := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	for range 10 {
		testutil.NoErr(t, svc.CheckCredentialIPRate(ctx, "4.4.4.4"))
	}
	if svc.CheckCredentialIPRate(ctx, "4.4.4.4") == nil {
		t.Fatal("11th register attempt must be limited")
	}
	if err := svc.CheckLoginIPRate(ctx, "4.4.4.4"); err != nil {
		t.Fatalf("register attempts must not limit login: %v", err)
	}
}

func TestPublicRate_200PerSecond(t *testing.T) {
	svc, mr := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	// Retry if the wall-clock second ticks between seeding and the check.
	ok := false
	for attempt := 0; attempt < 3 && !ok; attempt++ {
		bucket := fmt.Sprintf("ratelimit:public:ip:1.2.3.4:%d", time.Now().Unix())
		if err := mr.Set(bucket, "199"); err != nil {
			t.Fatalf("seed: %v", err)
		}
		mr.SetTTL(bucket, time.Second)
		ok = svc.CheckPublicRate(ctx, "1.2.3.4") == nil && svc.CheckPublicRate(ctx, "1.2.3.4") != nil
	}
	if !ok {
		t.Fatal("200th request must pass and 201st in the same second must be limited")
	}
}

// Parallel guesses must not all pass: each check reserves its slot up front.
func TestLoginAccountRate_ConcurrentBurstCapped(t *testing.T) {
	svc, _ := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	var passed atomic.Int64
	var wg sync.WaitGroup
	for range 60 {
		wg.Go(func() {
			if svc.CheckLoginAccountRate(ctx, "b@x.y", "3.3.3.3") == nil {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := passed.Load(); n != 25 {
		t.Fatalf("passed = %d, want 25", n)
	}
}

// A client disconnect cancels the request ctx right after a wrong password;
// the failure must still count, or one IP can spray accounts past the cap.
func TestRecordLoginIPFailure_CanceledContextStillCounts(t *testing.T) {
	svc, _ := newTestAuthService(t, "test-secret")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 10 {
		svc.RecordLoginIPFailure(ctx, "9.9.9.9")
	}
	if err := svc.CheckLoginIPRate(t.Context(), "9.9.9.9"); err == nil {
		t.Fatal("IP must be limited after 10 failures recorded on a cancelled ctx")
	}
}

// Releasing after the window expired must not leave a negative, TTL-less key.
func TestReleaseLoginAccount_ExpiredKeyNotRecreated(t *testing.T) {
	svc, mr := newTestAuthService(t, "test-secret")
	ctx := context.Background()
	testutil.NoErr(t, svc.CheckLoginAccountRate(ctx, "e@x.y", "2.2.2.2"))
	mr.FastForward(16 * time.Minute)
	svc.ReleaseLoginAccount(ctx, "e@x.y", "2.2.2.2")
	if mr.Exists("ratelimit:login:acct:e@x.y:2.2.2.2") {
		t.Fatal("release recreated an expired counter")
	}
}

// A client disconnect cancels the request ctx; the slot must still be released.
func TestReleaseLoginAccount_CanceledContextStillReleases(t *testing.T) {
	svc, mr := newTestAuthService(t, "test-secret")
	testutil.NoErr(t, svc.CheckLoginAccountRate(t.Context(), "c@x.y", "4.4.4.4"))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	svc.ReleaseLoginAccount(ctx, "c@x.y", "4.4.4.4")
	got, err := mr.Get("ratelimit:login:acct:c@x.y:4.4.4.4")
	testutil.NoErr(t, err)
	if got != "0" {
		t.Fatalf("counter = %q, want 0", got)
	}
}
