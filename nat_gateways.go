package datadack

import (
	"context"
	"net/http"
	"net/url"
)

const natGatewayPath = "/api/v1/vpc/natgateway"

// Connectivity of a NATGateway.
const (
	NATPublic  = "public"
	NATPrivate = "private"
)

// NATGateway lets the VMs of private subnets reach the internet, or another
// network, without being reachable from there. A subnet uses it when its route
// table sends 0.0.0.0/0 to it: see RouteTables.
type NATGateway struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	VPCID        string `json:"vpc_id"`
	SubnetID     string `json:"subnet_id"`
	Connectivity string `json:"connectivity"`
	StaticIPID   string `json:"static_ip_id"`
	PublicIP     string `json:"public_ip"`
	Enabled      bool   `json:"enabled"`
	Status       string `json:"status"`
	// ProvisionError says why Status is failed.
	ProvisionError string `json:"provision_error"`
}

// NATGatewayCreate is a new gateway. It is billed for every hour it exists.
type NATGatewayCreate struct {
	Name     string `json:"name"`
	SubnetID string `json:"subnet_id"`
	// Connectivity is NATPublic when empty.
	Connectivity string `json:"connectivity,omitempty"`
	// StaticIPID is a free address of the account for a public gateway. When it
	// is empty DataDack takes a new one, and gives it back with the gateway.
	StaticIPID string `json:"static_ip_id,omitempty"`
}

// NATGatewayUpdate changes the fields that are set.
type NATGatewayUpdate struct {
	Name string `json:"name,omitempty"`
	// Enabled false stops the traffic through it but keeps, and bills, the
	// gateway.
	Enabled *bool `json:"enabled,omitempty"`
}

// NATGateways manages NAT gateways.
type NATGateways struct{ c *Client }

func (v *NATGateway) state() state { return state{v.Status, v.ProvisionError} }

func natGateway(id string) string { return natGatewayPath + "/" + url.PathEscape(id) }

// Get reads one gateway.
func (s *NATGateways) Get(ctx context.Context, id string) (*NATGateway, error) {
	return call[*NATGateway](ctx, s.c, http.MethodGet, natGateway(id), nil)
}

// List reads the gateways of a VPC, or of the whole account when vpcID is empty.
func (s *NATGateways) List(ctx context.Context, vpcID string) ([]NATGateway, error) {
	return list[NATGateway](ctx, s.c, natGatewayPath, inVPC(vpcID))
}

// Create asks for a gateway. It works once WaitAvailable returns.
func (s *NATGateways) Create(ctx context.Context, in NATGatewayCreate) (*NATGateway, error) {
	return call[*NATGateway](ctx, s.c, http.MethodPost, natGatewayPath, in)
}

// Update changes a gateway.
func (s *NATGateways) Update(ctx context.Context, id string, in NATGatewayUpdate) (*NATGateway, error) {
	return call[*NATGateway](ctx, s.c, http.MethodPut, natGateway(id), in)
}

// Delete starts to delete a gateway, and ends its billing. It is refused while
// a VPN gateway is reached through it. WaitGone waits for the end, when its
// address is free again.
func (s *NATGateways) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, natGateway(id))
}

// WaitAvailable waits until a new gateway works, or ctx ends.
func (s *NATGateways) WaitAvailable(ctx context.Context, id string) (*NATGateway, error) {
	return waitAvailable(ctx, s.c, "NAT gateway", id, s.Get, (*NATGateway).state)
}

// WaitGone waits until a deleted gateway is gone, or ctx ends.
func (s *NATGateways) WaitGone(ctx context.Context, id string) error {
	return waitGone(ctx, s.c, "NAT gateway", id, s.Get, (*NATGateway).state)
}
