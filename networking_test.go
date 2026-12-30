package datadack_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

func TestNetworkACL(t *testing.T) {
	_, c, ctx := connect(t)
	v := network(t, c, ctx)
	sub := subnetIn(t, c, ctx, v.ID, "10.0.1.0/24")
	acl := must[*datadack.NetworkACL](t)(c.NetworkACLs.Create(ctx, datadack.NetworkACLCreate{Name: "edge", VPCID: v.ID}))
	if acl = must[*datadack.NetworkACL](t)(c.NetworkACLs.Rename(ctx, acl.ID, "border")); acl.Name != "border" {
		t.Errorf("%+v", acl)
	}
	in := datadack.NetworkACLRuleInput{Number: 100, Direction: datadack.Inbound, Action: datadack.ActionAllow, CIDR: "0.0.0.0/0", Protocol: "tcp", PortFrom: 443, PortTo: 443}
	rule := must[*datadack.NetworkACLRule](t)(c.NetworkACLs.AddRule(ctx, acl.ID, in))
	if rule.NetworkACLRuleInput != in {
		t.Errorf("%+v", rule)
	}
	if _, err := c.NetworkACLs.AddRule(ctx, acl.ID, in); err == nil {
		t.Error("a number was used twice")
	}
	if got := must[*datadack.NetworkACLRule](t)(c.NetworkACLs.GetRule(ctx, acl.ID, rule.ID)); *got != *rule {
		t.Errorf("%+v", got)
	}

	if err := c.NetworkACLs.Associate(ctx, acl.ID, sub); err == nil {
		t.Error("associated in a VPC whose network ACLs are off")
	}
	if err := errors.Join(c.VPCs.SetNetworkACLs(ctx, v.ID, true), c.NetworkACLs.Associate(ctx, acl.ID, sub)); err != nil {
		t.Fatal(err)
	}
	if v := must[*datadack.VPC](t)(c.VPCs.Get(ctx, v.ID)); !v.NetworkACLs {
		t.Errorf("%+v", v)
	}
	if on := must[bool](t)(c.NetworkACLs.Associated(ctx, acl.ID, sub)); !on {
		t.Error("not associated")
	}

	// Deleting twice is a success, although the API then answers 400.
	for range 2 {
		if err := errors.Join(c.NetworkACLs.DeleteRule(ctx, acl.ID, rule.ID), c.NetworkACLs.Disassociate(ctx, acl.ID, sub)); err != nil {
			t.Error(err)
		}
	}
	for range 2 {
		if err := errors.Join(c.NetworkACLs.Delete(ctx, acl.ID), c.NetworkACLs.DeleteRule(ctx, acl.ID, rule.ID), c.NetworkACLs.Disassociate(ctx, acl.ID, sub)); err != nil {
			t.Error(err)
		}
	}
	if _, err := c.NetworkACLs.GetRule(ctx, acl.ID, rule.ID); !datadack.IsNotFound(err) {
		t.Errorf("%v", err)
	}
}

func TestNetworkACLDeleteKeepsRealErrors(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	acl := must[*datadack.NetworkACL](t)(c.NetworkACLs.Create(ctx, datadack.NetworkACLCreate{Name: "edge", VPCID: v.ID}))
	s.Inject(datadacktest.Fault{Method: "DELETE", Path: "/api/v1/vpc/nacls/", Status: 400, Message: "no"})
	if err := c.NetworkACLs.Delete(ctx, acl.ID); err == nil {
		t.Error("a refused delete looked like a success")
	}
}

func TestNetworkACLsStayOffForUnguardedVMs(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	s.Put("vm", datadacktest.Object{"name": "open", "vpc_id": v.ID})
	if err := c.VPCs.SetNetworkACLs(ctx, v.ID, true); err == nil {
		t.Error("turned on although a VM would be left open")
	}
}

func TestIPSet(t *testing.T) {
	_, c, ctx := connect(t)
	set := must[*datadack.IPSet](t)(c.IPSets.Create(ctx, datadack.IPSetCreate{Name: "office", IPVersion: datadack.IPv4}))
	if err := c.IPSets.AddEntries(ctx, set.ID, []datadack.IPSetEntry{{CIDR: "192.0.2.0/24", Comment: "Pune"}, {CIDR: "198.51.100.7/32"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.IPSets.AddEntries(ctx, set.ID, []datadack.IPSetEntry{{CIDR: "203.0.113.0/24"}, {CIDR: "2001:db8::/32"}}); err == nil || !strings.Contains(err.Error(), "2001:db8::/32") {
		t.Errorf("%v", err)
	}
	set = must[*datadack.IPSet](t)(c.IPSets.Update(ctx, set.ID, datadack.IPSetUpdate{Description: "Our offices"}))
	if len(set.Entries) != 3 || set.Entries[0].Comment != "Pune" || set.Name != "office" || set.Description != "Our offices" {
		t.Errorf("%+v", set)
	}
	if err := c.IPSets.DeleteEntry(ctx, set.ID, set.Entries[0].ID); err != nil {
		t.Error(err)
	}
	if rows := must[[]datadack.IPSet](t)(c.IPSets.List(ctx)); len(rows) != 1 || len(rows[0].Entries) != 2 {
		t.Errorf("%+v", rows)
	}
	if rows := must[[]datadack.ManagedIPSet](t)(c.IPSets.Managed(ctx)); len(rows) != 1 || rows[0].Slug != datadacktest.ManagedIPSetSlug {
		t.Errorf("%+v", rows)
	}

	g := must[*datadack.SecurityGroup](t)(c.SecurityGroups.Create(ctx, datadack.SecurityGroupCreate{Name: "web"}))
	rule := must[*datadack.SecurityGroupRule](t)(c.SecurityGroups.AddRule(ctx, g.ID, datadack.SecurityGroupRuleInput{Direction: datadack.Inbound, Protocol: "all",
		Peer: datadack.Peer{Type: datadack.PeerIPSet, IPSetID: set.ID}, Action: datadack.ActionAllow}))
	if err := c.IPSets.Delete(ctx, set.ID); !datadack.IsConflict(err) {
		t.Errorf("a set in use: %v", err)
	}
	if err := errors.Join(c.SecurityGroups.DeleteRule(ctx, g.ID, rule.ID), c.IPSets.Delete(ctx, set.ID)); err != nil {
		t.Error(err)
	}
}

func TestNetworkInterface(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	g := must[*datadack.SecurityGroup](t)(c.SecurityGroups.Create(ctx, datadack.SecurityGroupCreate{Name: "web", VPCID: v.ID}))
	n := must[*datadack.NetworkInterface](t)(c.NetworkInterfaces.Create(ctx, datadack.NetworkInterfaceCreate{
		SubnetID: subnetIn(t, c, ctx, v.ID, "10.0.1.0/24"), PrivateIP: "10.0.1.50", SecurityGroupIDs: []string{g.ID}}))
	if n.Name == "" || n.PrivateIP != "10.0.1.50" || n.VPCID != v.ID || n.VMID != "" || n.MACAddress == "" || !slices.Equal(n.SecurityGroupIDs, []string{g.ID}) {
		t.Errorf("%+v", n)
	}
	if n = must[*datadack.NetworkInterface](t)(c.NetworkInterfaces.Update(ctx, n.ID, datadack.NetworkInterfaceUpdate{Name: "backup"})); n.Name != "backup" {
		t.Errorf("%+v", n)
	}
	inside, outside := s.Put("vm", datadacktest.Object{"name": "a", "vpc_id": v.ID}), s.Put("vm", datadacktest.Object{"name": "b", "vpc_id": nil})
	if _, err := c.NetworkInterfaces.Attach(ctx, n.ID, outside); err == nil {
		t.Error("attached to a VM outside the VPC")
	}
	if n = must[*datadack.NetworkInterface](t)(c.NetworkInterfaces.Attach(ctx, n.ID, inside)); n.VMID != inside {
		t.Errorf("%+v", n)
	}
	if n = must[*datadack.NetworkInterface](t)(c.NetworkInterfaces.Detach(ctx, n.ID)); n.VMID != "" {
		t.Errorf("%+v", n)
	}
	if err := c.NetworkInterfaces.Delete(ctx, n.ID); err != nil {
		t.Error(err)
	}
	if rows := must[[]datadack.NetworkInterface](t)(c.NetworkInterfaces.List(ctx, v.ID)); len(rows) != 0 {
		t.Errorf("%+v", rows)
	}
}

func TestPeering(t *testing.T) {
	_, c, ctx := connect(t)
	a := network(t, c, ctx)
	b := must[*datadack.VPC](t)(c.VPCs.Create(ctx, datadack.VPCCreate{CIDR: "10.1.0.0/16", Region: datadacktest.Region}))
	p, code, err := c.Peerings.Create(ctx, datadack.PeeringCreate{RequesterVPCID: a.ID, AccepterVPCID: b.ID})
	if err != nil || code != "" || p.Status != datadack.PeeringPending {
		t.Fatalf("%+v %q %v", p, code, err)
	}
	if p = must[*datadack.Peering](t)(c.Peerings.Accept(ctx, p.ID)); p.Status != datadack.PeeringActive {
		t.Errorf("%+v", p)
	}
	if err := errors.Join(c.Peerings.Delete(ctx, p.ID), c.Peerings.Delete(ctx, p.ID)); err != nil {
		t.Error(err)
	}

	p, code, err = c.Peerings.Create(ctx, datadack.PeeringCreate{RequesterVPCID: a.ID, AccepterVPCID: "0a000000-0000-7000-8000-0000000000ff"})
	if err != nil || code == "" {
		t.Fatalf("%+v %q %v", p, code, err)
	}
	if _, err := c.Peerings.Accept(ctx, p.ID); err == nil {
		t.Error("another account's peering was accepted without its code")
	}
	if p = must[*datadack.Peering](t)(c.Peerings.AcceptWithCode(ctx, code)); p.Status != datadack.PeeringActive {
		t.Errorf("%+v", p)
	}
	if got := must[*datadack.Peering](t)(c.Peerings.Get(ctx, p.ID)); *got != *p {
		t.Errorf("%+v", got)
	}
}
