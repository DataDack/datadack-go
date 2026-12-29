package datadack

import (
	"context"
	"net/url"
)

// Billing cycles.
const (
	BillingHourly  = "hourly"
	BillingMonthly = "monthly"
)

// BillingCycle reads how a VM, disk or static IP is billed: BillingHourly,
// BillingMonthly, or "" when nothing is billed for it (yet).
func (c *Client) BillingCycle(ctx context.Context, resourceID string) (string, error) {
	type subscription struct {
		Cycle  string `json:"cycle"`
		Status string `json:"status"`
	}
	rows, err := list[subscription](ctx, c, "/api/v1/billing/charge/subscriptions", url.Values{"resource_id": {resourceID}})
	if err != nil {
		return "", err
	}
	for _, r := range rows {
		if r.Status != "cancelled" {
			return r.Cycle, nil
		}
	}
	return "", nil
}
