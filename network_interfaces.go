package datadack

import (
	"context"
	"net/http"
	"net/url"
)

const networkInterfacePath = "/api/v1/vpc/networkinterfaces"

// NetworkInterface is a network card with an address in a subnet. It can be moved
// from one VM to another.
type NetworkInterface struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	VPCID            string   `json:"vpc_id"`
	SubnetID         string   `json:"subnet_id"`
	PrivateIP        string   `json:"private_ip"`
	MACAddress       string   `json:"mac_address"`
	SecurityGroupIDs []string `json:"security_group_ids"`
	// VMID is the VM it is attached to, or "".
	VMID string `json:"instance_id"`
	// InterfaceType is "primary" for a VM's own interface.
	InterfaceType string `json:"interface_type"`
	// Managed marks one that DataDack made for a load balancer or a gateway.
	Managed bool `json:"requester_managed"`
}

// NetworkInterfaceCreate is a new interface. Only its name and description can
// change later.
type NetworkInterfaceCreate struct {
	Name             string   `json:"name,omitempty"` // "eni-<number>" when empty
	Description      string   `json:"description,omitempty"`
	SubnetID         string   `json:"subnet_id"`
	PrivateIP        string   `json:"private_ip,omitempty"` // a free address when empty
	SecurityGroupIDs []string `json:"security_group_ids,omitempty"`
}

// NetworkInterfaceUpdate changes the fields that are set. A description can be
// replaced but not emptied.
type NetworkInterfaceUpdate struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// NetworkInterfaces manages network interfaces. A VM's own one lives and goes
// with the VM and cannot be changed here.
type NetworkInterfaces struct{ c *Client }

func networkInterface(id string) string { return networkInterfacePath + "/" + url.PathEscape(id) }

// Get reads one interface.
func (s *NetworkInterfaces) Get(ctx context.Context, id string) (*NetworkInterface, error) {
	return call[*NetworkInterface](ctx, s.c, http.MethodGet, networkInterface(id), nil)
}

// List reads the interfaces in a VPC, or in the whole account when vpcID is
// empty, with those of VMs, load balancers and gateways.
func (s *NetworkInterfaces) List(ctx context.Context, vpcID string) ([]NetworkInterface, error) {
	return list[NetworkInterface](ctx, s.c, networkInterfacePath, inVPC(vpcID))
}

// Create makes an interface. It is ready at once.
func (s *NetworkInterfaces) Create(ctx context.Context, in NetworkInterfaceCreate) (*NetworkInterface, error) {
	return call[*NetworkInterface](ctx, s.c, http.MethodPost, networkInterfacePath, in)
}

// Update changes an interface's name or description.
func (s *NetworkInterfaces) Update(ctx context.Context, id string, in NetworkInterfaceUpdate) (*NetworkInterface, error) {
	return call[*NetworkInterface](ctx, s.c, http.MethodPut, networkInterface(id), in)
}

// Attach plugs an interface into a VM of its VPC, which may be running.
func (s *NetworkInterfaces) Attach(ctx context.Context, id, vmID string) (*NetworkInterface, error) {
	return call[*NetworkInterface](ctx, s.c, http.MethodPost, networkInterface(id)+"/attach", map[string]string{"instance_id": vmID})
}

// Detach unplugs an interface from its VM. It keeps its address.
func (s *NetworkInterfaces) Detach(ctx context.Context, id string) (*NetworkInterface, error) {
	return call[*NetworkInterface](ctx, s.c, http.MethodPost, networkInterface(id)+"/detach", nil)
}

// Delete deletes an interface and frees its address. Detach it first: the API
// does not unplug it from its VM.
func (s *NetworkInterfaces) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, networkInterface(id))
}
