package payments

import "testing"

func TestCanTransition(t *testing.T) {
	cases := []struct {
		name string
		from Status
		to   Status
		want bool
	}{
		{"created to authorized", StatusCreated, StatusAuthorized, true},
		{"authorized to captured", StatusAuthorized, StatusCaptured, true},
		{"captured to refunded", StatusCaptured, StatusRefunded, true},
		{"created to captured (skip)", StatusCreated, StatusCaptured, false},
		{"created to refunded (skip)", StatusCreated, StatusRefunded, false},
		{"authorized to refunded (skip)", StatusAuthorized, StatusRefunded, false},
		{"refunded is terminal", StatusRefunded, StatusCaptured, false},
		{"no self transition", StatusCaptured, StatusCaptured, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanTransition(tc.from, tc.to); got != tc.want {
				t.Errorf("CanTransition(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
			}
		})
	}
}

func TestNext(t *testing.T) {
	if next, ok := Next(StatusCreated); !ok || next != StatusAuthorized {
		t.Errorf("Next(created) = %s, %v", next, ok)
	}
	if _, ok := Next(StatusRefunded); ok {
		t.Errorf("Next(refunded) should be terminal")
	}
}
