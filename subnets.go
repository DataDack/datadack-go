package datadack

import (
	"context"
	"net/http"
	"net/url"
)

const subnetPath = "/api/v1/vpc/subnets"

// Subnet is a part of a VPC's address range, in one availability zone.
type Subnet struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	VPCID              string `json:"vpc_id"`
	CIDR               string `json:"cidr"`
	Region             string `json:"region"`
	AvailabilityZoneID string `json:"availability_zone_id"`
	IsPublic           bool   `json:"is_public"`
	GatewayIP          string `json:"gateway_ip"`
	Status             string `json:"status"`
	// ProvisionError says why Status is failed.
	ProvisionError string `json:"provision_error"`
}

// SubnetCreate is a new subnet. Only its name can change later.
type SubnetCreate struct {
	Name               string `json:"name,omitempty"` // "subnet-<number>" when empty
	VPCID              string `json:"vpc_id"`
	CIDR               string `json:"cidr"`
	Region             string `json:"region"` // the VPC's
	AvailabilityZoneID string `json:"availability_zone_id"`
	IsPublic           bool   `json:"is_public"`
}

// SubnetUpdate changes the fields that are set.
type SubnetUpdate struct {
	Name string `json:"name,omitempty"`
}

// Subnets manages the subnets of VPCs.
type Subnets struct{ c *Client }

func (v *Subnet) state() state { return state{v.Status, v.ProvisionError} }

// Get reads one subnet.
func (s *Subnets) Get(ctx context.Context, id string) (*Subnet, error) {
	return call[*Subnet](ctx, s.c, http.MethodGet, subnetPath+"/"+url.PathEscape(id), nil)
}

// List reads the subnets of a VPC, or of the whole account when vpcID is empty.
func (s *Subnets) List(ctx context.Context, vpcID string) ([]Subnet, error) {
	return list[Subnet](ctx, s.c, subnetPath, inVPC(vpcID))
}

func inVPC(id string) url.Values {
	if id == "" {
		return url.Values{}
	}
	return url.Values{"vpc_id": {id}}
}

// Create asks for a subnet. It is usable once WaitAvailable returns.
func (s *Subnets) Create(ctx context.Context, in SubnetCreate) (*Subnet, error) {
	return call[*Subnet](ctx, s.c, http.MethodPost, subnetPath, in)
}

// Update changes a subnet.
func (s *Subnets) Update(ctx context.Context, id string, in SubnetUpdate) (*Subnet, error) {
	return call[*Subnet](ctx, s.c, http.MethodPut, subnetPath+"/"+url.PathEscape(id), in)
}

// Delete starts to delete a subnet, with the unattached network interfaces in
// it. It is refused while VMs, load balancers or NAT gateways use the subnet.
// WaitGone waits for the end.
func (s *Subnets) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, subnetPath+"/"+url.PathEscape(id))
}

// Contents lists what people have put in a subnet.
func (s *Subnets) Contents(ctx context.Context, id string) ([]Content, error) {
	imp, err := call[impact](ctx, s.c, http.MethodGet, subnetPath+"/"+url.PathEscape(id)+"/delete-impact", nil)
	return imp.contents(), err
}

// WaitAvailable waits until a new subnet is ready, or ctx ends.
func (s *Subnets) WaitAvailable(ctx context.Context, id string) (*Subnet, error) {
	return waitAvailable(ctx, s.c, "subnet", id, s.Get, (*Subnet).state)
}

// WaitGone waits until a deleted subnet is gone, or ctx ends.
func (s *Subnets) WaitGone(ctx context.Context, id string) error {
	return waitGone(ctx, s.c, "subnet", id, s.Get, (*Subnet).state)
}
