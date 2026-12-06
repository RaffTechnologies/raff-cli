package commands

import "testing"

// An amount the API left out prints as "hidden", never as $0.00.
func TestAmountOr(t *testing.T) {
	var cost *float64
	if got := amountOr(cost, "$%.2f"); got != "hidden" {
		t.Errorf("nil = %q, want hidden", got)
	}
	zero := 0.0
	if got := amountOr(&zero, "$%.2f"); got != "$0.00" {
		t.Errorf("0 = %q, want $0.00", got)
	}
	price := float32(7.99)
	if got := amountOr(&price, "$%.2f/mo"); got != "$7.99/mo" {
		t.Errorf("7.99 = %q", got)
	}
	if got := vmPrice(""); got != "hidden" {
		t.Errorf(`vmPrice("") = %q, want hidden`, got)
	}
	if got := vmPrice("0.027764"); got != "0.027764" {
		t.Errorf("vmPrice = %q", got)
	}
}
