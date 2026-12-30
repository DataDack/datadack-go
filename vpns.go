package datadack

import (
	"context"
	"net/http"
	"net/url"
)

const (
	vpnPath             = "/api/v1/vpc/vpn"
	vpnGatewayPath      = vpnPath + "/gateways"
	customerGatewayPath = vpnPath + "/customer-gateways"
)

// Kinds of a VPNGateway.
const (
	// VPNSiteToSite joins another network to the VPC: see VPNConnection.
	VPNSiteToSite = "site_to_site"
	// VPNWireGuard and VPNOpenVPN let single devices in: see VPNUser.
	VPNWireGuard = "wireguard"
	VPNOpenVPN   = "openvpn"
)

// Internet routing of a VPNUser.
const (
	InternetOn      = "on"
	InternetOff     = "off"
	InternetInherit = "inherit" // as the gateway has it
)

// Routing of a VPNConnection.
const (
	RoutingStatic = "static"
	RoutingBGP    = "bgp"
)

// VPNGateway is the end of a VPN in a VPC. It reaches the whole VPC; security
// groups decide what each VM accepts. A VPC has at most one of each kind.
type VPNGateway struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	VPCID        string `json:"vpc_id"`
	Type         string `json:"type"`
	PublicIP     string `json:"public_ip"` // empty until it is available
	NATGatewayID string `json:"nat_gateway_id"`
	BGPASN       int64  `json:"bgp_asn"`
	// ClientCIDR, ListenPort and Protocol are empty for VPNSiteToSite, and
	// Protocol for VPNWireGuard too.
	ClientCIDR      string `json:"client_cidr"`
	ListenPort      int    `json:"listen_port"`
	Protocol        string `json:"protocol"`
	InternetRouting bool   `json:"internet_routing"`
	Status          string `json:"status"`
	// ProvisionError says why Status is failed.
	ProvisionError string `json:"provision_error"`
}

// VPNGatewayCreate is a new gateway. One for devices is billed for every hour it
// exists.
type VPNGatewayCreate struct {
	Name  string `json:"name"`
	VPCID string `json:"vpc_id"`
	Type  string `json:"type"`
	// NATGatewayID is the NAT gateway on whose address the VPN listens. When it
	// is empty the VPN listens on the address of the VPC's router.
	NATGatewayID string `json:"nat_gateway_id,omitempty"`
	BGPASN       int64  `json:"bgp_asn,omitempty"`     // 64512 when 0
	ClientCIDR   string `json:"client_cidr,omitempty"` // the devices' addresses
	ListenPort   int    `json:"listen_port,omitempty"`
	Protocol     string `json:"protocol,omitempty"` // udp or tcp, for VPNOpenVPN
	// InternetRouting sends all traffic of the devices through the VPN, also
	// what is for the internet. It needs a NAT gateway and is billed by use.
	InternetRouting bool `json:"internet_routing,omitempty"`
}

// VPNGatewayUpdate changes the fields that are set.
type VPNGatewayUpdate struct {
	Name            string `json:"name,omitempty"`
	InternetRouting *bool  `json:"internet_routing,omitempty"`
}

// VPNUser is a device that may connect to a VPN gateway.
type VPNUser struct {
	ID        string `json:"id"`
	GatewayID string `json:"gateway_id"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	PublicKey string `json:"public_key"` // VPNWireGuard only
	Status    string `json:"status"`
	// OwnInternetRouting is nil when the gateway decides.
	OwnInternetRouting *bool `json:"internet_routing"`
}

// InternetRouting is InternetOn, InternetOff or InternetInherit.
func (u *VPNUser) InternetRouting() string {
	switch {
	case u.OwnInternetRouting == nil:
		return InternetInherit
	case *u.OwnInternetRouting:
		return InternetOn
	}
	return InternetOff
}

// VPNUserCreate is a new user. Only the internet routing can change later.
type VPNUserCreate struct {
	Name string `json:"name"`
	// PublicKey is for a WireGuard device that keeps its private key to itself.
	// DataDack makes a pair of keys when it is empty.
	PublicKey       string `json:"public_key,omitempty"`
	InternetRouting string `json:"internet_routing,omitempty"`
}

// CustomerGateway is the router or firewall at the other end of a VPNConnection.
type CustomerGateway struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PublicIP string `json:"public_ip"`
	BGPASN   int64  `json:"bgp_asn"`
}

// CustomerGatewayCreate is a new customer gateway. Only its name can change
// later.
type CustomerGatewayCreate struct {
	Name     string `json:"name"`
	PublicIP string `json:"public_ip"`
	BGPASN   int64  `json:"bgp_asn,omitempty"` // needed for RoutingBGP
}

// VPNConnection is a tunnel between a VPN gateway and a customer gateway.
type VPNConnection struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	VPNGatewayID      string   `json:"vpn_gateway_id"`
	CustomerGatewayID string   `json:"customer_gateway_id"`
	RoutingType       string   `json:"routing_type"`
	RemoteCIDRs       []string `json:"remote_cidrs"`
	Status            string   `json:"status"`
	// ProvisionError says why Status is failed.
	ProvisionError string `json:"provision_error"`
	// SharedSecret is set only in the answer to a create that left it out.
	SharedSecret string `json:"shared_secret"`
	Tunnel       struct {
		// InsideCIDR is the network in the tunnel. DataDack has its first
		// address and the customer gateway its second.
		InsideCIDR string `json:"inside_cidr"`
		Status     string `json:"status"` // up or down
	} `json:"tunnel"`
}

// VPNConnectionCreate is a new connection.
type VPNConnectionCreate struct {
	Name              string `json:"name"`
	VPNGatewayID      string `json:"vpn_gateway_id"`
	CustomerGatewayID string `json:"customer_gateway_id"`
	RoutingType       string `json:"routing_type,omitempty"` // RoutingStatic when empty
	// SharedSecret is made by DataDack when empty.
	SharedSecret string   `json:"shared_secret,omitempty"`
	RemoteCIDRs  []string `json:"remote_cidrs,omitempty"` // for RoutingStatic
}

// VPNConnectionUpdate changes the fields that are set.
type VPNConnectionUpdate struct {
	Name         string   `json:"name,omitempty"`
	SharedSecret string   `json:"shared_secret,omitempty"`
	RemoteCIDRs  []string `json:"remote_cidrs,omitempty"`
}

// VPNs manages VPN gateways, their users and connections, and customer gateways.
type VPNs struct{ c *Client }

func (v *VPNGateway) state() state    { return state{v.Status, v.ProvisionError} }
func (v *VPNConnection) state() state { return state{v.Status, v.ProvisionError} }

func vpnGateway(id string) string { return vpnGatewayPath + "/" + url.PathEscape(id) }
func vpnUser(gateway, id string) string {
	return vpnGateway(gateway) + "/clients/" + url.PathEscape(id)
}
func customerGateway(id string) string { return customerGatewayPath + "/" + url.PathEscape(id) }
func vpnConnection(id string) string   { return vpnPath + "/" + url.PathEscape(id) }

// GetGateway reads one VPN gateway.
func (s *VPNs) GetGateway(ctx context.Context, id string) (*VPNGateway, error) {
	return call[*VPNGateway](ctx, s.c, http.MethodGet, vpnGateway(id), nil)
}

// Gateways reads the VPN gateways of a VPC, or of the whole account when vpcID
// is empty.
func (s *VPNs) Gateways(ctx context.Context, vpcID string) ([]VPNGateway, error) {
	return list[VPNGateway](ctx, s.c, vpnGatewayPath, inVPC(vpcID))
}

// CreateGateway asks for a VPN gateway. It works once WaitGateway returns. It
// never creates a NAT gateway, which the API itself does when it is not told
// where the VPN is to listen.
func (s *VPNs) CreateGateway(ctx context.Context, in VPNGatewayCreate) (*VPNGateway, error) {
	access := "router"
	if in.NATGatewayID != "" {
		access = "nat"
	}
	return call[*VPNGateway](ctx, s.c, http.MethodPost, vpnGatewayPath, struct {
		VPNGatewayCreate
		PublicAccess string `json:"public_access"`
	}{in, access})
}

// UpdateGateway changes a VPN gateway.
func (s *VPNs) UpdateGateway(ctx context.Context, id string, in VPNGatewayUpdate) (*VPNGateway, error) {
	return call[*VPNGateway](ctx, s.c, http.MethodPut, vpnGateway(id), in)
}

// DeleteGateway starts to delete a VPN gateway with its users and connections,
// and ends its billing.
func (s *VPNs) DeleteGateway(ctx context.Context, id string) error {
	return s.c.remove(ctx, vpnGateway(id))
}

// WaitGateway waits until a new VPN gateway works, or ctx ends.
func (s *VPNs) WaitGateway(ctx context.Context, id string) (*VPNGateway, error) {
	return waitAvailable(ctx, s.c, "VPN gateway", id, s.GetGateway, (*VPNGateway).state)
}

// WaitGatewayGone waits until a deleted VPN gateway is gone, or ctx ends.
func (s *VPNs) WaitGatewayGone(ctx context.Context, id string) error {
	return waitGone(ctx, s.c, "VPN gateway", id, s.GetGateway, (*VPNGateway).state)
}

// Users reads the users of a gateway for devices. Those of an OpenVPN gateway
// include the ones whose access was taken away, with the status "revoked".
func (s *VPNs) Users(ctx context.Context, gatewayID string) ([]VPNUser, error) {
	return call[[]VPNUser](ctx, s.c, http.MethodGet, vpnGateway(gatewayID)+"/clients", nil)
}

// GetUser reads one user. IsNotFound tells whether the user has no access any
// more, or the whole gateway is gone.
func (s *VPNs) GetUser(ctx context.Context, gatewayID, id string) (*VPNUser, error) {
	rows, err := s.Users(ctx, gatewayID)
	return pick(rows, err, "VPN user", vpnGateway(gatewayID)+"/clients", func(u VPNUser) bool { return u.ID == id && u.Status != "revoked" })
}

// CreateUser adds a user to a gateway that is available.
func (s *VPNs) CreateUser(ctx context.Context, gatewayID string, in VPNUserCreate) (*VPNUser, error) {
	out, err := call[struct {
		Client *VPNUser `json:"client"`
	}](ctx, s.c, http.MethodPost, vpnGateway(gatewayID)+"/clients", in)
	return out.Client, err
}

// UserConfiguration is the file that the device needs to connect. It holds the
// user's private key, except for one who brought a public key. It changes with
// the user's internet routing.
func (s *VPNs) UserConfiguration(ctx context.Context, gatewayID, id string) (string, error) {
	out, err := call[struct {
		Content string `json:"content"`
	}](ctx, s.c, http.MethodGet, vpnUser(gatewayID, id)+"/configuration", nil)
	return out.Content, err
}

// SetUserInternetRouting changes a user to InternetOn, InternetOff or
// InternetInherit.
func (s *VPNs) SetUserInternetRouting(ctx context.Context, gatewayID, id, to string) (*VPNUser, error) {
	return call[*VPNUser](ctx, s.c, http.MethodPut, vpnUser(gatewayID, id), map[string]string{"internet_routing": to})
}

// DeleteUser takes a user's access away.
func (s *VPNs) DeleteUser(ctx context.Context, gatewayID, id string) error {
	return unlessGone(s.c.remove(ctx, vpnUser(gatewayID, id)), func() error { _, err := s.GetUser(ctx, gatewayID, id); return err })
}

// GetCustomerGateway reads one customer gateway.
func (s *VPNs) GetCustomerGateway(ctx context.Context, id string) (*CustomerGateway, error) {
	return call[*CustomerGateway](ctx, s.c, http.MethodGet, customerGateway(id), nil)
}

// CustomerGateways reads the account's customer gateways.
func (s *VPNs) CustomerGateways(ctx context.Context) ([]CustomerGateway, error) {
	return list[CustomerGateway](ctx, s.c, customerGatewayPath, url.Values{})
}

// CreateCustomerGateway describes the other end of a connection.
func (s *VPNs) CreateCustomerGateway(ctx context.Context, in CustomerGatewayCreate) (*CustomerGateway, error) {
	return call[*CustomerGateway](ctx, s.c, http.MethodPost, customerGatewayPath, in)
}

// RenameCustomerGateway changes a customer gateway's name.
func (s *VPNs) RenameCustomerGateway(ctx context.Context, id, name string) (*CustomerGateway, error) {
	return call[*CustomerGateway](ctx, s.c, http.MethodPut, customerGateway(id), map[string]string{"name": name})
}

// DeleteCustomerGateway deletes a customer gateway that no connection uses.
func (s *VPNs) DeleteCustomerGateway(ctx context.Context, id string) error {
	return s.c.remove(ctx, customerGateway(id))
}

// GetConnection reads one connection.
func (s *VPNs) GetConnection(ctx context.Context, id string) (*VPNConnection, error) {
	return call[*VPNConnection](ctx, s.c, http.MethodGet, vpnConnection(id), nil)
}

// Connections reads the account's connections.
func (s *VPNs) Connections(ctx context.Context) ([]VPNConnection, error) {
	return list[VPNConnection](ctx, s.c, vpnPath, url.Values{})
}

// CreateConnection asks for a connection. DataDack's side is ready once
// WaitConnection returns.
func (s *VPNs) CreateConnection(ctx context.Context, in VPNConnectionCreate) (*VPNConnection, error) {
	return call[*VPNConnection](ctx, s.c, http.MethodPost, vpnPath, in)
}

// UpdateConnection changes a connection. The tunnel restarts for a new secret.
func (s *VPNs) UpdateConnection(ctx context.Context, id string, in VPNConnectionUpdate) (*VPNConnection, error) {
	return call[*VPNConnection](ctx, s.c, http.MethodPut, vpnConnection(id), in)
}

// DeleteConnection starts to delete a connection.
func (s *VPNs) DeleteConnection(ctx context.Context, id string) error {
	return s.c.remove(ctx, vpnConnection(id))
}

// WaitConnection waits until DataDack's side of a connection is set up, or ctx
// ends. The tunnel itself is up once the other side is set up too.
func (s *VPNs) WaitConnection(ctx context.Context, id string) (*VPNConnection, error) {
	return waitAvailable(ctx, s.c, "VPN connection", id, s.GetConnection, (*VPNConnection).state)
}

// WaitConnectionGone waits until a deleted connection is gone, or ctx ends.
func (s *VPNs) WaitConnectionGone(ctx context.Context, id string) error {
	return waitGone(ctx, s.c, "VPN connection", id, s.GetConnection, (*VPNConnection).state)
}
