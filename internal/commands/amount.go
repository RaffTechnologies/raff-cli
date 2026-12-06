package commands

import "fmt"

// hiddenAmount is what the CLI prints for a price, cost or cap the API left
// out: the key's role lacks project.billing.view in the resource's project, or
// account.billing.view for an account total.
const hiddenAmount = "hidden"

// amountOr formats an amount the API may leave out.
func amountOr[T float32 | float64](p *T, format string) string {
	if p == nil {
		return hiddenAmount
	}
	return fmt.Sprintf(format, *p)
}

// vmPrice is a server's hourly price, which the API sends as text: "" when it
// was left out.
func vmPrice(price string) string {
	if price == "" {
		return hiddenAmount
	}
	return price
}
