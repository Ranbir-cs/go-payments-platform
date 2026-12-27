package webhooks

import (
	"testing"
	"time"
)

func TestSignVerifyRoundTrip(t *testing.T) {
	secret := "whsec_test"
	body := []byte(`{"id":"evt_1","type":"payment_intent.captured"}`)
	header := Sign(secret, time.Now(), body)

	if !Verify(secret, header, body, time.Minute) {
		t.Fatal("valid signature failed to verify")
	}
}

func TestVerifyRejects(t *testing.T) {
	secret := "whsec_test"
	body := []byte(`{"amount":1000}`)
	header := Sign(secret, time.Now(), body)

	cases := []struct {
		name   string
		secret string
		header string
		body   []byte
		tol    time.Duration
	}{
		{"wrong secret", "other", header, body, time.Minute},
		{"tampered body", secret, header, []byte(`{"amount":9999}`), time.Minute},
		{"stale timestamp", secret, Sign(secret, time.Now().Add(-10*time.Minute), body), body, time.Minute},
		{"garbage header", secret, "nonsense", body, time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if Verify(tc.secret, tc.header, tc.body, tc.tol) {
				t.Errorf("expected verification to fail for %s", tc.name)
			}
		})
	}
}

func TestBackoffIsExponentialAndCapped(t *testing.T) {
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{1, 2 * time.Second},
		{2, 4 * time.Second},
		{3, 8 * time.Second},
		{4, 16 * time.Second},
		{100, time.Hour}, // capped
	}
	for _, tc := range cases {
		if got := Backoff(tc.attempt); got != tc.want {
			t.Errorf("Backoff(%d) = %v, want %v", tc.attempt, got, tc.want)
		}
	}
}
