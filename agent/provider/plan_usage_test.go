package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/types/accounting"
)

func savedPlanAccount(t *testing.T, server *httptest.Server) (*AccountManager, func() *Provider) {
	t.Helper()
	base := server.URL + "/backend-api/codex"
	conn := DefaultTemplates()["chatgpt"]
	conn.ProviderURL = base
	account := Account{ID: "one", ProviderID: "chatgpt", Connection: conn, OAuth: codexPlanProvider(t, base).OAuth()}
	manager := NewAccountManager(map[string]Account{"one": account}, nil)
	return manager, func() *Provider {
		t.Helper()
		p := FromPreset("chatgpt", "", base)
		if err := manager.Bind(p, account.ID); err != nil {
			t.Fatal(err)
		}
		return p
	}
}

func TestPlanReadsShareOneRequestPerSavedSignIn(t *testing.T) {
	var reads, offers atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/backend-api/wham/usage":
			reads.Add(1)
			fmt.Fprint(w, `{"rate_limit":{"primary_window":{"used_percent":42}},"rate_limit_reset_credits":{"available_count":1}}`)
		case "/backend-api/wham/rate-limit-reset-credits":
			offers.Add(1)
			fmt.Fprint(w, `{"available_count":1,"credits":[{"id":"reset","status":"available"}]}`)
		case "/backend-api/wham/rate-limit-reset-credits/consume":
			fmt.Fprint(w, `{"code":"reset","windows_reset":1}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	manager, bind := savedPlanAccount(t, server)
	// Each shell and each workspace builds its own connection provider.
	var wg sync.WaitGroup
	for i := range 64 {
		p := bind()
		wg.Go(func() {
			kind := accounting.PlanBackground
			if i%2 == 0 {
				kind = accounting.PlanSummary
			}
			u, err := p.PlanUsage(t.Context(), kind)
			if err != nil || len(u.Windows) != 1 || u.Windows[0].UsedPercent != 42 {
				t.Errorf("missing usage: %+v, %v", u, err)
				return
			}
			u.Windows[0].UsedPercent = 0 // never edit another shell's copy
		})
	}
	wg.Wait()
	if reads.Load() != 1 || offers.Load() != 0 {
		t.Fatalf("concurrent headers made %d reads and %d offer queries", reads.Load(), offers.Load())
	}
	p := bind()
	for range 3 {
		u, err := bind().PlanUsage(t.Context(), accounting.PlanDetails)
		if err != nil || len(u.Resets.Offers) != 1 || u.Resets.Offers[0].ID != "reset" {
			t.Fatalf("Settings did not get the reset list: %+v, %v", u, err)
		}
		u.Resets.Offers[0].ID = ""
	}
	if reads.Load() != 1 || offers.Load() != 1 {
		t.Fatal("opening Settings repeated the usage read or the offer query")
	}
	// Expire the interactive freshness window but not the background one.
	p.binding.slot.plan.usage.ReadAt = time.Now().Add(-time.Minute)
	if _, err := p.PlanUsage(t.Context(), accounting.PlanBackground); err != nil || reads.Load() != 1 {
		t.Fatalf("a new shell polled an account early: %v", err)
	}
	if _, err := p.PlanUsage(t.Context(), accounting.PlanSummary); err != nil || reads.Load() != 2 {
		t.Fatalf("the menu did not refresh older usage: %v", err)
	}
	if _, err := p.RedeemPlanReset(t.Context(), "request", "reset"); err != nil {
		t.Fatal(err)
	}
	if _, err := bind().PlanUsage(t.Context(), accounting.PlanBackground); err != nil || reads.Load() != 3 {
		t.Fatalf("reset did not invalidate the cached read: %v", err)
	}
	accounts := manager.Snapshot()
	accounts["one"].OAuth.AccessToken = "reconnected"
	manager.Replace(accounts)
	if _, err := p.PlanUsage(t.Context(), accounting.PlanBackground); !errors.Is(err, errPlanSignIn) {
		t.Fatalf("revoked binding reused a previous sign-in: %v", err)
	}
	if _, err := bind().PlanUsage(t.Context(), accounting.PlanBackground); err != nil || reads.Load() != 4 {
		t.Fatalf("reconnected sign-in reused the previous reading: %v", err)
	}
}

func TestPlanReadBackpressureAndCancellation(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		w.Header().Set("Retry-After", "180")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	_, bind := savedPlanAccount(t, server)
	first, second := bind(), bind()
	done := make(chan error, 1)
	go func() {
		_, err := first.PlanUsage(t.Context(), accounting.PlanBackground)
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("request did not reach the server: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := second.PlanUsage(ctx, accounting.PlanSummary)
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled waiter: %v", err)
	}
	initial := <-done
	if initial == nil || time.Until(first.binding.slot.plan.recheck) < 175*time.Second {
		t.Fatalf("did not respect Retry-After: %v", initial)
	}
	for _, read := range []accounting.PlanRead{accounting.PlanDetails, accounting.PlanSummary, accounting.PlanBackground} {
		if _, err := bind().PlanUsage(t.Context(), read); !errors.Is(err, initial) {
			t.Fatalf("%s missed the shared rate limit: %v", read, err)
		}
	}
	key := FromPreset("chatgpt", "key", server.URL)
	if _, err := key.PlanUsage(t.Context(), accounting.PlanBackground); err == nil || calls.Load() != 1 {
		t.Fatalf("rate-limited or key-only account made another request: %d", calls.Load())
	}
}

func TestPlanReadsRefreshUsageCreditsAndExpiringOffers(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/backend-api/wham/usage":
			n := calls.Add(1)
			fmt.Fprintf(w, `{"credits":{"balance":"%d"},"rate_limit_reset_credits":{"available_count":1}}`, n)
		case "/backend-api/wham/rate-limit-reset-credits":
			fmt.Fprintf(w, `{"available_count":1,"credits":[{"id":"reset-%d","status":"available"}]}`, calls.Load())
		}
	}))
	defer server.Close()
	_, bind := savedPlanAccount(t, server)
	p := bind()
	check := func(n int) {
		t.Helper()
		u, err := p.PlanUsage(t.Context(), accounting.PlanDetails)
		if err != nil || u.Credits == nil || u.Credits.Balance != fmt.Sprint(n) ||
			len(u.Resets.Offers) != 1 || u.Resets.Offers[0].ID != fmt.Sprintf("reset-%d", n) {
			t.Fatalf("expected credit and offer #%d, got %+v: %v", n, u, err)
		}
	}
	check(1)
	check(1)
	s := &p.binding.slot.plan
	s.usage.ReadAt = time.Now().Add(-10 * time.Second)
	check(2) // Settings refreshes sooner than the passive menu
	s.usage.ReadAt = time.Now().Add(-10 * time.Second)
	s.usage.Resets.Offers[0].ExpiresAt = time.Now().Add(-time.Second)
	if _, err := p.PlanUsage(t.Context(), accounting.PlanBackground); err != nil || calls.Load() != 3 {
		t.Fatalf("expiry did not refresh the shared plan: %v", err)
	}
	check(3) // use the new balance but fetch the new offers in Settings
}
