package datadack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
)

const (
	loadBalancerPath = "/api/v1/compute/loadbalancer"
	targetGroupPath  = loadBalancerPath + "/targetgroups"
)

// Kinds of load balancer.
const (
	// LoadBalancerApplication takes ProtocolHTTP and ProtocolHTTPS listeners.
	LoadBalancerApplication = "application"
	// LoadBalancerNetwork takes ProtocolTCP and ProtocolTLS listeners.
	LoadBalancerNetwork = "network"
)

// Protocols of a listener. A target group speaks ProtocolHTTP or ProtocolTCP.
const (
	ProtocolHTTP  = "HTTP"
	ProtocolHTTPS = "HTTPS"
	ProtocolTCP   = "TCP"
	ProtocolTLS   = "TLS"
)

// LoadBalancer spreads traffic from one public address over the targets of its
// listeners' target groups.
type LoadBalancer struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	Status          string `json:"status"`
	ProvisionError  string `json:"provision_error"`
	VPCID           string `json:"vpc_id"`
	SubnetID        string `json:"subnet_id"` // the first one, which stays
	DNSName         string `json:"dns_name"`
	PublicIP        string `json:"public_ip"`
	PrivateIP       string `json:"private_ip"`
	ResourceGroupID string `json:"resource_group_id"`
}

func (l *LoadBalancer) state() state { return state{l.Status, l.ProvisionError} }

// LoadBalancerCreate is a new load balancer.
type LoadBalancerCreate struct {
	Name string
	Type string
	// SubnetIDs are where it can reach targets. The first cannot be detached.
	SubnetIDs []string
	// SecurityGroupIDs decide who reaches the listeners. With none, nobody does.
	SecurityGroupIDs []string
	BillingCycle     string // BillingMonthly when empty
	ResourceGroupID  string
}

type loadBalancerSubnet struct {
	SubnetID string `json:"subnet_id"`
}

type loadBalancerCreate struct {
	Name             string               `json:"name"`
	Type             string               `json:"type"`
	Scheme           string               `json:"scheme"`
	Subnets          []loadBalancerSubnet `json:"subnets"`
	SecurityGroupIDs []string             `json:"security_group_ids,omitempty"`
	BillingCycle     string               `json:"billing_cycle"`
	ResourceGroupID  string               `json:"resource_group_id,omitempty"`
}

// LoadBalancerUpdate changes the fields that are set. The DNS name stays when
// the name changes.
type LoadBalancerUpdate struct {
	Name            string `json:"name,omitempty"`
	ResourceGroupID string `json:"resource_group_id,omitempty"`
}

// LoadBalancers manages load balancers with their listeners and rules.
type LoadBalancers struct{ c *Client }

func loadBalancer(id string) string { return loadBalancerPath + "/" + url.PathEscape(id) }

// Get reads one load balancer.
func (s *LoadBalancers) Get(ctx context.Context, id string) (*LoadBalancer, error) {
	return call[*LoadBalancer](ctx, s.c, http.MethodGet, loadBalancer(id), nil)
}

// List reads the account's load balancers.
func (s *LoadBalancers) List(ctx context.Context) ([]LoadBalancer, error) {
	return list[LoadBalancer](ctx, s.c, loadBalancerPath, url.Values{})
}

// Create makes a load balancer that is reached from the internet. WaitActive
// waits until it works. Monthly billing charges the month at once.
func (s *LoadBalancers) Create(ctx context.Context, in LoadBalancerCreate) (*LoadBalancer, error) {
	body := loadBalancerCreate{Name: in.Name, Type: in.Type, Scheme: "internet_facing", SecurityGroupIDs: in.SecurityGroupIDs,
		BillingCycle: in.BillingCycle, ResourceGroupID: in.ResourceGroupID}
	if body.BillingCycle == "" {
		body.BillingCycle = BillingMonthly
	}
	for _, id := range in.SubnetIDs {
		body.Subnets = append(body.Subnets, loadBalancerSubnet{id})
	}
	return call[*LoadBalancer](ctx, s.c, http.MethodPost, loadBalancerPath, body)
}

// Update changes a load balancer's name or resource group.
func (s *LoadBalancers) Update(ctx context.Context, id string, in LoadBalancerUpdate) (*LoadBalancer, error) {
	return call[*LoadBalancer](ctx, s.c, http.MethodPut, loadBalancer(id), in)
}

// Delete starts to delete a load balancer with its listeners and their rules.
// Target groups stay. WaitGone waits for the end.
func (s *LoadBalancers) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, loadBalancer(id))
}

// WaitActive waits until a new load balancer works, or ctx ends.
func (s *LoadBalancers) WaitActive(ctx context.Context, id string) (*LoadBalancer, error) {
	return waitFor(ctx, s.c, "load balancer", id, StatusActive, []string{StatusPending, StatusProvisioning}, s.Get, (*LoadBalancer).state)
}

// WaitGone waits until a deleted load balancer is gone, or ctx ends.
func (s *LoadBalancers) WaitGone(ctx context.Context, id string) error {
	return waitGone(ctx, s.c, "load balancer", id, s.Get, (*LoadBalancer).state)
}

// Subnets lists the ids of the subnets it is in.
func (s *LoadBalancers) Subnets(ctx context.Context, id string) ([]string, error) {
	rows, err := call[[]loadBalancerSubnet](ctx, s.c, http.MethodGet, loadBalancer(id)+"/subnets", nil)
	var out []string
	for _, r := range rows {
		out = append(out, r.SubnetID)
	}
	return out, err
}

// AttachSubnet puts a load balancer into one more subnet.
func (s *LoadBalancers) AttachSubnet(ctx context.Context, id, subnetID string) error {
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPost, loadBalancer(id)+"/subnets", loadBalancerSubnet{subnetID})
	return err
}

// DetachSubnet takes it out of a subnet. It is refused for the first one, and
// while targets are reached through it.
func (s *LoadBalancers) DetachSubnet(ctx context.Context, id, subnetID string) error {
	return s.c.remove(ctx, loadBalancer(id)+"/subnets/"+url.PathEscape(subnetID))
}

// SecurityGroups lists the ids of its security groups.
func (s *LoadBalancers) SecurityGroups(ctx context.Context, id string) ([]string, error) {
	rows, err := call[[]SecurityGroup](ctx, s.c, http.MethodGet, loadBalancer(id)+"/securitygroups", nil)
	var out []string
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out, err
}

// AttachSecurityGroup adds a security group.
func (s *LoadBalancers) AttachSecurityGroup(ctx context.Context, id, groupID string) error {
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPost, loadBalancer(id)+"/securitygroups", map[string]string{"security_group_id": groupID})
	return err
}

// DetachSecurityGroup takes a security group off. Without any, nobody reaches
// the listeners.
func (s *LoadBalancers) DetachSecurityGroup(ctx context.Context, id, groupID string) error {
	return s.c.remove(ctx, loadBalancer(id)+"/securitygroups/"+url.PathEscape(groupID))
}

// SetSecurityGroups makes these the load balancer's security groups.
func (s *LoadBalancers) SetSecurityGroups(ctx context.Context, id string, want []string) error {
	return become(want, func() ([]string, error) { return s.SecurityGroups(ctx, id) },
		func(g string) error { return s.AttachSecurityGroup(ctx, id, g) }, func(g string) error { return s.DetachSecurityGroup(ctx, id, g) })
}

// SetSubnets makes these the load balancer's subnets. The first one it has must
// be among them.
func (s *LoadBalancers) SetSubnets(ctx context.Context, id string, want []string) error {
	return become(want, func() ([]string, error) { return s.Subnets(ctx, id) },
		func(v string) error { return s.AttachSubnet(ctx, id, v) }, func(v string) error { return s.DetachSubnet(ctx, id, v) })
}

// become attaches what is missing, then detaches what is not wanted.
func become(want []string, read func() ([]string, error), attach, detach func(string) error) error {
	have, err := read()
	if err != nil {
		return err
	}
	for _, v := range want {
		if !slices.Contains(have, v) {
			if err := attach(v); err != nil {
				return err
			}
		}
	}
	for _, v := range have {
		if slices.Contains(want, v) {
			continue
		}
		if err := detach(v); err != nil {
			// Repeating a detach whose answer was lost says "not attached".
			if now, readErr := read(); readErr != nil || slices.Contains(now, v) {
				return err
			}
		}
	}
	return nil
}

// Listener is a port of a load balancer.
type Listener struct {
	ID             string `json:"id"`
	LoadBalancerID string `json:"load_balancer_id"`
	Protocol       string `json:"protocol"`
	Port           int    `json:"port"`
	TargetGroupID  string `json:"default_target_group_id"`
	CertificateID  string `json:"ssl_certificate_id"`
}

// ListenerCreate is a new listener. Protocol and port cannot be changed later.
type ListenerCreate struct {
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	// TargetGroupID gets the traffic that no rule matches.
	TargetGroupID string `json:"default_target_group_id"`
	// CertificateID is for ProtocolHTTPS and ProtocolTLS, which need one.
	CertificateID string `json:"ssl_certificate_id,omitempty"`
}

// ListenerUpdate changes the fields that are set.
type ListenerUpdate struct {
	TargetGroupID string `json:"default_target_group_id,omitempty"`
	CertificateID string `json:"ssl_certificate_id,omitempty"`
}

func listener(lbID, id string) string {
	return loadBalancer(lbID) + "/listeners/" + url.PathEscape(id)
}

// Listeners lists a load balancer's listeners.
func (s *LoadBalancers) Listeners(ctx context.Context, lbID string) ([]Listener, error) {
	return call[[]Listener](ctx, s.c, http.MethodGet, loadBalancer(lbID)+"/listeners", nil)
}

// GetListener reads one listener. IsNotFound tells whether it, or its whole
// load balancer, is gone.
func (s *LoadBalancers) GetListener(ctx context.Context, lbID, id string) (*Listener, error) {
	rows, err := s.Listeners(ctx, lbID)
	return pick(rows, err, "listener", loadBalancer(lbID)+"/listeners", func(l Listener) bool { return l.ID == id })
}

// CreateListener opens a port.
func (s *LoadBalancers) CreateListener(ctx context.Context, lbID string, in ListenerCreate) (*Listener, error) {
	return call[*Listener](ctx, s.c, http.MethodPost, loadBalancer(lbID)+"/listeners", in)
}

// UpdateListener changes a listener's target group or certificate, without a
// break in the traffic.
func (s *LoadBalancers) UpdateListener(ctx context.Context, lbID, id string, in ListenerUpdate) (*Listener, error) {
	return call[*Listener](ctx, s.c, http.MethodPut, listener(lbID, id), in)
}

// DeleteListener closes a port and deletes its rules.
func (s *LoadBalancers) DeleteListener(ctx context.Context, lbID, id string) error {
	return s.c.remove(ctx, listener(lbID, id))
}

// ListenerRuleInput is the whole of a new or changed rule.
type ListenerRuleInput struct {
	// Priority orders the rules; the lowest is tried first. 1 to 50000, and
	// each only once.
	Priority int `json:"priority"`
	// Hosts are 1 to 5 names, such as shop.example.com or *.example.com.
	Hosts         []string `json:"hosts"`
	TargetGroupID string   `json:"target_group_id"`
}

// ListenerRule sends traffic for some host names to another target group.
type ListenerRule struct {
	ID         string `json:"id"`
	ListenerID string `json:"listener_id"`
	ListenerRuleInput
}

// Rules lists a listener's rules by priority.
func (s *LoadBalancers) Rules(ctx context.Context, lbID, listenerID string) ([]ListenerRule, error) {
	return call[[]ListenerRule](ctx, s.c, http.MethodGet, listener(lbID, listenerID)+"/rules", nil)
}

// GetRule reads one rule. IsNotFound tells whether it, its listener or its load
// balancer is gone.
func (s *LoadBalancers) GetRule(ctx context.Context, lbID, listenerID, id string) (*ListenerRule, error) {
	rows, err := s.Rules(ctx, lbID, listenerID)
	return pick(rows, err, "rule", listener(lbID, listenerID)+"/rules", func(r ListenerRule) bool { return r.ID == id })
}

// CreateRule adds a rule to a listener.
func (s *LoadBalancers) CreateRule(ctx context.Context, lbID, listenerID string, in ListenerRuleInput) (*ListenerRule, error) {
	return call[*ListenerRule](ctx, s.c, http.MethodPost, listener(lbID, listenerID)+"/rules", in)
}

// UpdateRule replaces a rule and keeps its id.
func (s *LoadBalancers) UpdateRule(ctx context.Context, lbID, listenerID, id string, in ListenerRuleInput) (*ListenerRule, error) {
	return call[*ListenerRule](ctx, s.c, http.MethodPut, listener(lbID, listenerID)+"/rules/"+url.PathEscape(id), in)
}

// DeleteRule deletes a rule.
func (s *LoadBalancers) DeleteRule(ctx context.Context, lbID, listenerID, id string) error {
	return s.c.remove(ctx, listener(lbID, listenerID)+"/rules/"+url.PathEscape(id))
}

// Ways to pick a target for a connection.
const (
	RoundRobin       = "round_robin"
	LeastConnections = "least_connections"
	SourceIP         = "ip_hash" // the same client reaches the same target
)

// TargetGroup is a set of places that listeners send traffic to.
type TargetGroup struct {
	ID string `json:"id"`
	TargetGroupCreate
}

// TargetGroupCreate is a new target group. VPC, protocol and port cannot be
// changed later. The API picks what is empty.
type TargetGroupCreate struct {
	Name     string `json:"name"`
	VPCID    string `json:"vpc_id"`
	Protocol string `json:"protocol,omitempty"`
	Port     int    `json:"port"`
	TargetGroupSettings
}

// TargetGroupSettings is what can be changed on a target group.
type TargetGroupSettings struct {
	Algorithm string `json:"algorithm,omitempty"`
	// HealthCheckPath is asked for on groups that speak HTTP.
	HealthCheckPath      string `json:"health_check_path,omitempty"`
	HealthCheckIntervalS int    `json:"health_check_interval_s,omitempty"`
	HealthyThreshold     int    `json:"healthy_threshold,omitempty"`
	UnhealthyThreshold   int    `json:"unhealthy_threshold,omitempty"`
	// ProxyProtocol is "v2" to tell the targets each client's address, or
	// "none". The API answers "" for none.
	ProxyProtocol string `json:"proxy_protocol,omitempty"`
}

// TargetGroups manages target groups and their targets.
type TargetGroups struct{ c *Client }

func targetGroup(id string) string { return targetGroupPath + "/" + url.PathEscape(id) }

// Get reads one target group.
func (s *TargetGroups) Get(ctx context.Context, id string) (*TargetGroup, error) {
	return call[*TargetGroup](ctx, s.c, http.MethodGet, targetGroup(id), nil)
}

// List reads the account's target groups.
func (s *TargetGroups) List(ctx context.Context) ([]TargetGroup, error) {
	return list[TargetGroup](ctx, s.c, targetGroupPath, url.Values{})
}

// Create makes a target group. It is ready at once.
func (s *TargetGroups) Create(ctx context.Context, in TargetGroupCreate) (*TargetGroup, error) {
	return call[*TargetGroup](ctx, s.c, http.MethodPost, targetGroupPath, in)
}

// Update changes the name, when it is not empty, and the settings that are set.
func (s *TargetGroups) Update(ctx context.Context, id, name string, in TargetGroupSettings) (*TargetGroup, error) {
	body := struct {
		Name string `json:"name,omitempty"`
		TargetGroupSettings
	}{name, in}
	return call[*TargetGroup](ctx, s.c, http.MethodPut, targetGroup(id), body)
}

// Delete deletes a target group. It is refused while a listener or rule uses
// it.
func (s *TargetGroups) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, targetGroup(id))
}

// Target is one place a target group sends traffic to: a VM, or an address.
type Target struct {
	ID        string `json:"id"`
	VMID      string `json:"instance_id"`
	IPAddress string `json:"ip_address"`
	Port      int    `json:"port"`
	Health    string `json:"health_status"` // initial, healthy, unhealthy, draining or unused
}

// TargetInput is a new target: VMID or IPAddress. Targets cannot be changed.
type TargetInput struct {
	VMID      string // must be in a subnet
	IPAddress string
	Port      int // the group's when 0
}

// Targets lists a group's targets, with those that an auto scaling group
// registered.
func (s *TargetGroups) Targets(ctx context.Context, groupID string) ([]Target, error) {
	return call[[]Target](ctx, s.c, http.MethodGet, targetGroup(groupID)+"/targets", nil)
}

// GetTarget reads one target. IsNotFound tells whether it, or its whole group,
// is gone.
func (s *TargetGroups) GetTarget(ctx context.Context, groupID, id string) (*Target, error) {
	rows, err := s.Targets(ctx, groupID)
	return pick(rows, err, "target", targetGroup(groupID)+"/targets", func(t Target) bool { return t.ID == id })
}

// AddTarget adds a target to a group.
func (s *TargetGroups) AddTarget(ctx context.Context, groupID string, in TargetInput) (*Target, error) {
	body := map[string]any{"target_type": "instance", "instance_id": in.VMID}
	if in.IPAddress != "" {
		body = map[string]any{"target_type": "ip", "ip_address": in.IPAddress}
	}
	if in.Port != 0 {
		body["port"] = in.Port
	}
	return call[*Target](ctx, s.c, http.MethodPost, targetGroup(groupID)+"/targets", body)
}

// RemoveTarget takes a target out of a group.
func (s *TargetGroups) RemoveTarget(ctx context.Context, groupID, id string) error {
	return s.c.remove(ctx, targetGroup(groupID)+"/targets/"+url.PathEscape(id))
}
