package datadack

import (
	"context"
	"net/http"
	"net/url"
)

const staticIPPath = "/api/v1/vpc/staticips"

// AttachedToVM is the kind of a static IP that is attached to a VM.
const AttachedToVM = "instance"

// Billing cycles.
const (
	BillingHourly  = "hourly"
	BillingMonthly = "monthly"
)

// StaticIP is a public address that the account keeps until it is released.
type StaticIP struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IPAddress string `json:"ip_address"`
	Region    string `json:"region"`
	Status    string `json:"status"`
	// AttachedType is AttachedToVM, "load_balancer", "nat_gateway" or another
	// kind, and AttachedID its id. Both are empty when it is free.
	AttachedType string `json:"association_type"`
	AttachedID   string `json:"association_id"`
}

// VMID is the VM the address is attached to, or "".
func (v *StaticIP) VMID() string {
	if v.AttachedType != AttachedToVM {
		return ""
	}
	return v.AttachedID
}

// StaticIPCreate is a new address. It cannot be changed later.
type StaticIPCreate struct {
	Name         string `json:"name"`
	Region       string `json:"region"`
	BillingCycle string `json:"billing_cycle"`
}

// StaticIPs manages reserved public addresses.
type StaticIPs struct{ c *Client }

func staticIP(id string) string { return staticIPPath + "/" + url.PathEscape(id) }

// Get reads one address.
func (s *StaticIPs) Get(ctx context.Context, id string) (*StaticIP, error) {
	return call[*StaticIP](ctx, s.c, http.MethodGet, staticIP(id), nil)
}

// List reads the account's addresses. It includes those that DataDack took for
// a VM or a gateway, whose names can repeat.
func (s *StaticIPs) List(ctx context.Context) ([]StaticIP, error) {
	return list[StaticIP](ctx, s.c, staticIPPath, url.Values{})
}

// Create reserves an address. Monthly billing charges the month at once.
func (s *StaticIPs) Create(ctx context.Context, in StaticIPCreate) (*StaticIP, error) {
	return call[*StaticIP](ctx, s.c, http.MethodPost, staticIPPath, in)
}

// Attach gives the address to a VM, which must be stopped. It replaces the
// address the VM had.
func (s *StaticIPs) Attach(ctx context.Context, id, vmID string) (*StaticIP, error) {
	return call[*StaticIP](ctx, s.c, http.MethodPost, staticIP(id)+"/assign", map[string]string{"instance_id": vmID})
}

// Detach takes the address off its VM, which must be stopped.
func (s *StaticIPs) Detach(ctx context.Context, id string) (*StaticIP, error) {
	return call[*StaticIP](ctx, s.c, http.MethodPost, staticIP(id)+"/unassign", nil)
}

// Delete gives the address back for good.
func (s *StaticIPs) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, staticIP(id))
}
