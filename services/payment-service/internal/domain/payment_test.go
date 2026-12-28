package domain

import "testing"

func TestApply(t *testing.T) {
	t.Parallel()
	exact, less := Money{100, "IDR"}, Money{99, "IDR"}
	none := Change{}
	all := []Status{Pending, Failed, Expired, Succeeded, ReviewRequired, RefundPending, Refunded}
	for _, status := range all {
		waiting := status == Pending || status == Failed || status == Expired
		for name, tt := range map[string]struct {
			result Result
			other  bool
			want   Change
		}{
			"paid":                   {Result{Outcome: OutcomePaid, Received: exact}, false, Change{To: Succeeded}},
			"paid too little":        {Result{Outcome: OutcomePaid, Received: less}, false, Change{To: ReviewRequired}},
			"other currency":         {Result{Outcome: OutcomePaid, Received: Money{100, "USD"}}, false, Change{To: ReviewRequired}},
			"paid twice":             {Result{Outcome: OutcomePaid, Received: exact}, true, Change{RefundPending, DuplicatePayment}},
			"paid twice, too little": {Result{Outcome: OutcomePaid, Received: less}, true, Change{RefundPending, DuplicatePayment}},
			"open":                   {Result{Outcome: OutcomeOpen}, false, none},
			"unknown":                {Result{Received: exact}, false, none},
		} {
			want := tt.want
			if !waiting {
				want = none
			}
			got, ok := Payment{Amount: 100, Currency: "IDR", Status: status}.Apply(tt.result, tt.other)
			if ok != (want != none) || (ok && got != want) {
				t.Errorf("%s, %s: %+v, %v", status, name, got, ok)
			}
		}
		for outcome, to := range map[Outcome]Status{OutcomeFailed: Failed, OutcomeExpired: Expired} {
			got, ok := Payment{Status: status}.Apply(Result{Outcome: outcome}, false)
			if ok != (status == Pending) || (ok && got.To != to) {
				t.Errorf("%s, %s: %+v, %v", status, to, got, ok)
			}
		}
	}
}
