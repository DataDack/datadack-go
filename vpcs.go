package datadack

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const vpcPath = "/api/v1/vpc/networks"

// VPC is a private network in one region.
type VPC struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	CIDR            string `json:"cidr"`
	Region          string `json:"region"`
	EnableDNS       bool   `json:"enable_dns"`
	NetworkACLs     bool   `json:"firewall_two_chain"` // see SetNetworkACLs
	IsDefault       bool   `json:"is_default"`
	ResourceGroupID string `json:"resource_group_id"`
	Status          string `json:"status"`
	// ProvisionError says why Status is failed.
	ProvisionError string `json:"provision_error"`
}

// VPCCreate is a new VPC. Its address range and region cannot change later.
type VPCCreate struct {
	Name            string `json:"name,omitempty"` // "vpc-<number>" when empty
	CIDR            string `json:"cidr"`
	Region          string `json:"region"`
	ResourceGroupID string `json:"resource_group_id,omitempty"`
}

// VPCUpdate changes the fields that are set.
type VPCUpdate struct {
	Name      string `json:"name,omitempty"`
	EnableDNS *bool  `json:"enable_dns,omitempty"`
	// ResourceGroupID moves the VPC; "" takes it out of its group.
	ResourceGroupID *string `json:"resource_group_id,omitempty"`
}

// VPCs manages private networks.
type VPCs struct{ c *Client }

func (v *VPC) state() state { return state{v.Status, v.ProvisionError} }

// Get reads one VPC.
func (s *VPCs) Get(ctx context.Context, id string) (*VPC, error) {
	return call[*VPC](ctx, s.c, http.MethodGet, vpcPath+"/"+url.PathEscape(id), nil)
}

// List reads the account's VPCs.
func (s *VPCs) List(ctx context.Context) ([]VPC, error) {
	return list[VPC](ctx, s.c, vpcPath, url.Values{})
}

// Create asks for a VPC. It is usable once WaitAvailable returns.
func (s *VPCs) Create(ctx context.Context, in VPCCreate) (*VPC, error) {
	out, err := call[struct {
		Network *VPC `json:"network"`
	}](ctx, s.c, http.MethodPost, vpcPath, in)
	if err != nil {
		return nil, err
	}
	if out.Network == nil || out.Network.ID == "" {
		return nil, fmt.Errorf("POST %s: the answer held no VPC", vpcPath)
	}
	return out.Network, nil
}

// Update changes a VPC.
func (s *VPCs) Update(ctx context.Context, id string, in VPCUpdate) (*VPC, error) {
	return call[*VPC](ctx, s.c, http.MethodPut, vpcPath+"/"+url.PathEscape(id), in)
}

// Delete starts to delete a VPC and everything in it: see Contents. It is
// refused while VMs, load balancers or apps use the VPC. WaitGone waits for
// the end.
func (s *VPCs) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, vpcPath+"/"+url.PathEscape(id))
}

// WaitAvailable waits until a new VPC is ready, or ctx ends.
func (s *VPCs) WaitAvailable(ctx context.Context, id string) (*VPC, error) {
	return waitAvailable(ctx, s.c, "VPC", id, s.Get, (*VPC).state)
}

// WaitGone waits until a deleted VPC is gone, or ctx ends.
func (s *VPCs) WaitGone(ctx context.Context, id string) error {
	return waitGone(ctx, s.c, "VPC", id, s.Get, (*VPC).state)
}

// Content is something that is deleted together with its network, or that
// prevents the deletion.
type Content struct {
	// Kind is the API's name for it, such as "security_groups".
	Kind, ID, Name string
}

func (c Content) String() string {
	return strings.TrimSuffix(strings.ReplaceAll(c.Kind, "_", " "), "s") + " " + c.Name + " (" + c.ID + ")"
}

type impact struct {
	Removed             map[string][]Content `json:"removed"`
	Blockers            map[string][]Content `json:"blockers"`
	Instances           []Content            `json:"instances"`
	UnpluggedInterfaces []struct {
		ID           string `json:"id"`
		InstanceName string `json:"instance_name"`
	} `json:"unplugged_interfaces"`
}

func (i impact) contents() []Content {
	var out []Content
	for _, m := range []map[string][]Content{i.Blockers, i.Removed, {"vms": i.Instances}} {
		for kind, rows := range m {
			for _, r := range rows {
				r.Kind = kind
				out = append(out, r)
			}
		}
	}
	for _, n := range i.UnpluggedInterfaces {
		out = append(out, Content{Kind: "network_interfaces", ID: n.ID, Name: "of VM " + n.InstanceName})
	}
	slices.SortFunc(out, func(a, b Content) int { return strings.Compare(a.Kind+a.Name+a.ID, b.Kind+b.Name+b.ID) })
	return out
}

// Contents lists what people have put in a VPC. Deleting the VPC deletes these
// too, except VMs, load balancers and apps, which prevent it. What DataDack
// itself puts in every VPC (its router, main route table and default security
// group) is left out.
func (s *VPCs) Contents(ctx context.Context, id string) ([]Content, error) {
	imp, err := call[impact](ctx, s.c, http.MethodGet, vpcPath+"/"+url.PathEscape(id)+"/delete-impact", nil)
	if err != nil {
		return nil, err
	}
	delete(imp.Removed, "routers") // each VPC has the one it was made with
	var out []Content
	for _, item := range imp.contents() {
		builtIn, err := s.builtIn(ctx, item)
		if err != nil && !IsNotFound(err) {
			return nil, err
		}
		if !builtIn && err == nil {
			out = append(out, item)
		}
	}
	return out, nil
}

func (s *VPCs) builtIn(ctx context.Context, item Content) (bool, error) {
	switch item.Kind {
	case "security_groups":
		g, err := s.c.SecurityGroups.Get(ctx, item.ID)
		return err == nil && g.IsDefault, err
	case "route_tables":
		t, err := call[struct {
			IsMain bool `json:"is_main"`
		}](ctx, s.c, http.MethodGet, "/api/v1/vpc/routers/tables/"+url.PathEscape(item.ID), nil)
		return t.IsMain, err
	}
	return false, nil
}

// SetNetworkACLs turns network ACLs on or off for a VPC. Security groups are
// then checked at each VM only, so the API refuses to turn it on while a VM of
// the VPC has no security group.
func (s *VPCs) SetNetworkACLs(ctx context.Context, id string, on bool) error {
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPut, vpcPath+"/"+url.PathEscape(id)+"/two-chain", map[string]bool{"enabled": on})
	return err
}
