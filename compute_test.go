package datadack_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

func launch(t *testing.T, c *datadack.Client, ctx context.Context, edit func(*datadack.VMCreate)) *datadack.VM {
	t.Helper()
	mt := must[*datadack.MachineType](t)(c.Catalog.MachineTypeByName(ctx, datadacktest.MachineSmall))
	in := datadack.VMCreate{Name: "web", Region: datadacktest.Region, Zone: datadacktest.ZoneA, MachineTypeID: mt.ID, ImageID: datadacktest.ImageUbuntu2404, BootDiskGB: 30}
	if edit != nil {
		edit(&in)
	}
	v := must[*datadack.VM](t)(c.VMs.Create(ctx, in))
	return must[*datadack.VM](t)(c.VMs.WaitRunning(ctx, v.ID))
}

func dataDisk(t *testing.T, c *datadack.Client, ctx context.Context) *datadack.Disk {
	t.Helper()
	return must[*datadack.Disk](t)(c.Disks.Create(ctx, datadack.DiskCreate{Name: "data", SizeGB: 10, Region: datadacktest.Region, Zone: datadacktest.ZoneA, BillingCycle: datadack.BillingMonthly}))
}

func TestHourlyVM(t *testing.T) {
	s, c, ctx := connect(t)
	v := launch(t, c, ctx, func(in *datadack.VMCreate) { in.BillingCycle = datadack.BillingHourly })
	d := dataDisk(t, c, ctx)
	must[*datadack.Disk](t)(c.Disks.Attach(ctx, d.ID, v.ID))
	billing := func(kind, id string) any {
		for _, o := range s.All(kind) {
			if o["id"] == id {
				return o["billing_cycle"]
			}
		}
		return nil
	}
	if got := billing("vm", v.ID); got != "hourly" {
		t.Errorf("billing is %v", got)
	}
	for _, cycle := range []string{datadack.BillingHourly, datadack.BillingMonthly, datadack.BillingMonthly, datadack.BillingHourly} {
		if err := c.VMs.SetBillingCycle(ctx, v.ID, cycle); err != nil {
			t.Error(err)
		}
		if got := billing("vm", v.ID); got != cycle {
			t.Errorf("billing is %v, want %s", got, cycle)
		}
		if got, err := c.BillingCycle(ctx, d.ID); err != nil || got != cycle {
			t.Errorf("the disk's billing is %q %v, want %s", got, err, cycle)
		}
	}
	if got := billing("disk", d.ID); got != "hourly" {
		t.Errorf("the disk's billing is %v", got)
	}
	if got, err := c.BillingCycle(ctx, "0193b1c2-0000-7000-8000-000000000001"); err != nil || got != "" {
		t.Errorf("something that is not billed: %q %v", got, err)
	}
	if err := c.VMs.SetBillingCycle(ctx, v.ID, "yearly"); err == nil {
		t.Error("yearly billing was accepted")
	}
}

func TestVMLifecycle(t *testing.T) {
	s, c, ctx := connect(t)
	v := launch(t, c, ctx, nil)
	if v.BootDiskGB != 30 || v.PublicIPSort() != datadack.PublicIPNone {
		t.Errorf("%+v", v)
	}
	if vm := s.All("vm")[0]; vm["billing_cycle"] != "monthly" {
		t.Errorf("billing is %v", vm["billing_cycle"])
	}
	large := must[*datadack.MachineType](t)(c.Catalog.MachineTypeByName(ctx, datadacktest.MachineLarge))
	if _, err := c.VMs.SetMachineType(ctx, v.ID, large.ID); err == nil {
		t.Error("a running VM was resized")
	}
	must[*datadack.VM](t)(c.VMs.Stop(ctx, v.ID))
	must[*datadack.VM](t)(c.VMs.SetMachineType(ctx, v.ID, large.ID))
	if err := c.VMs.ResizeBootDisk(ctx, v.ID, 50); err != nil {
		t.Error(err)
	}
	if v = must[*datadack.VM](t)(c.VMs.Start(ctx, v.ID)); v.MachineTypeID != large.ID || v.BootDiskGB != 50 || v.Status != datadack.StatusRunning {
		t.Errorf("%+v", v)
	}
	on, off := true, false
	must[*datadack.VM](t)(c.VMs.Update(ctx, v.ID, datadack.VMUpdate{Name: "front", TerminationProtection: &on}))
	if err := c.VMs.Delete(ctx, v.ID); err == nil {
		t.Error("a protected VM was deleted")
	}
	must[*datadack.VM](t)(c.VMs.Update(ctx, v.ID, datadack.VMUpdate{TerminationProtection: &off}))
	if err := errors.Join(c.VMs.Delete(ctx, v.ID), c.VMs.WaitGone(ctx, v.ID)); err != nil {
		t.Error(err)
	}
	if left := s.All("disk"); len(left) > 0 {
		t.Errorf("the boot disk was left: %v", left)
	}
}

func TestPublicIPOfAVM(t *testing.T) {
	_, c, ctx := connect(t)
	v := launch(t, c, ctx, func(in *datadack.VMCreate) { in.PublicIP = datadack.PublicIPDynamic })
	address := v.PublicIP
	if address == "" || v.PublicIPSort() != datadack.PublicIPDynamic {
		t.Fatalf("%+v", v)
	}
	if v = must[*datadack.VM](t)(c.VMs.SetPublicIP(ctx, v.ID, datadack.PublicIPStatic)); v.PublicIP != address {
		t.Errorf("a running VM keeps its address: %s, then %s", address, v.PublicIP)
	}
	must[*datadack.VM](t)(c.VMs.SetPublicIP(ctx, v.ID, datadack.PublicIPDynamic))
	if _, err := c.VMs.SetPublicIP(ctx, v.ID, datadack.PublicIPNone); err == nil {
		t.Error("a running VM lost its address")
	}
	must[*datadack.VM](t)(c.VMs.Stop(ctx, v.ID))
	for _, kind := range []string{datadack.PublicIPStatic, datadack.PublicIPNone, datadack.PublicIPDynamic, datadack.PublicIPNone} {
		if v = must[*datadack.VM](t)(c.VMs.SetPublicIP(ctx, v.ID, kind)); v.PublicIPSort() != kind {
			t.Errorf("%s, want %s", v.PublicIPSort(), kind)
		}
	}
	ip := must[*datadack.StaticIP](t)(c.StaticIPs.Create(ctx, datadack.StaticIPCreate{Name: "front", Region: datadacktest.Region, BillingCycle: datadack.BillingMonthly}))
	if ip = must[*datadack.StaticIP](t)(c.StaticIPs.Attach(ctx, ip.ID, v.ID)); ip.VMID() != v.ID {
		t.Errorf("%+v", ip)
	}
	if _, err := c.VMs.SetPublicIP(ctx, v.ID, datadack.PublicIPNone); err == nil || !strings.Contains(err.Error(), "detach it first") {
		t.Errorf("%v", err)
	}
	if ip = must[*datadack.StaticIP](t)(c.StaticIPs.Detach(ctx, ip.ID)); ip.VMID() != "" {
		t.Errorf("%+v", ip)
	}
	if err := c.StaticIPs.Delete(ctx, ip.ID); err != nil {
		t.Error(err)
	}
}

// Attaching takes no retry key, so it is sent once and the disk is asked.
func TestLostAnswerToAttach(t *testing.T) {
	s, c, ctx := connect(t)
	v, d := launch(t, c, ctx, nil), dataDisk(t, c, ctx)
	path := "/api/v1/compute/diskstorage/" + d.ID + "/attach"
	s.Requests()
	s.Inject(datadacktest.Fault{Method: "POST", Path: path, Lose: true})
	if d = must[*datadack.Disk](t)(c.Disks.Attach(ctx, d.ID, v.ID)); d.VMID != v.ID {
		t.Errorf("%+v", d)
	}
	if sent := s.Requests(); strings.Count(strings.Join(sent, "\n"), "POST") != 1 {
		t.Errorf("attach was not sent once: %v", sent)
	}
	must[*datadack.Disk](t)(c.Disks.Detach(ctx, d.ID))
	s.Inject(datadacktest.Fault{Method: "POST", Path: path, Status: 502, Message: "the host did not answer"})
	if _, err := c.Disks.Attach(ctx, d.ID, v.ID); err == nil {
		t.Error("a failed attach was reported as done")
	}
}

func TestMonthlyVMStaysUntilItsMonthEnds(t *testing.T) {
	s, c, ctx := connect(t)
	s.HoldMonthlyVMs(true)
	v := launch(t, c, ctx, nil)
	if err := c.VMs.DeleteAfterDisks(ctx, v.ID); !datadack.IsInBillingMonth(err) || datadack.IsHoldingDisks(err) {
		t.Errorf("%v", err)
	}
	if got := must[*datadack.VM](t)(c.VMs.ScheduleDeletion(ctx, v.ID)); got.DeleteAt == nil {
		t.Error("no date")
	}
	if got := must[*datadack.VM](t)(c.VMs.CancelDeletion(ctx, v.ID)); got.DeleteAt != nil {
		t.Errorf("still set for %v", got.DeleteAt)
	}
	hourly := launch(t, c, ctx, func(in *datadack.VMCreate) { in.Name, in.BillingCycle = "hourly", datadack.BillingHourly })
	if err := errors.Join(c.VMs.Delete(ctx, hourly.ID), c.VMs.WaitGone(ctx, hourly.ID)); err != nil {
		t.Error(err)
	}
}

func TestVMHoldsTheDataOfADetachedDisk(t *testing.T) {
	_, c, ctx := connect(t)
	v, d := launch(t, c, ctx, nil), dataDisk(t, c, ctx)
	must[*datadack.Disk](t)(c.Disks.Attach(ctx, d.ID, v.ID))
	if err := c.Disks.Delete(ctx, d.ID); err == nil {
		t.Error("an attached disk was deleted")
	}
	must[*datadack.Disk](t)(c.Disks.Detach(ctx, d.ID))
	if err := c.VMs.Delete(ctx, v.ID); !datadack.IsHoldingDisks(err) {
		t.Errorf("%v", err)
	}
	if err := c.VMs.DeleteAfterDisks(ctx, v.ID); !datadack.IsHoldingDisks(err) {
		t.Errorf("it should give up in the end: %v", err)
	}
	done := make(chan error)
	go func() { done <- c.VMs.DeleteAfterDisks(ctx, v.ID) }()
	if err := errors.Join(c.Disks.Delete(ctx, d.ID), <-done); err != nil {
		t.Error(err)
	}
}

func TestContentsOfAVM(t *testing.T) {
	s, c, ctx := connect(t)
	v := launch(t, c, ctx, nil)
	if got := must[[]datadack.Content](t)(c.VMs.Contents(ctx, v.ID)); len(got) != 0 {
		t.Errorf("%v", got)
	}
	s.Put("snapshot", datadacktest.Object{"name": "before-upgrade", "instance_id": v.ID, "kind": "manual"})
	s.Put("disk", datadacktest.Object{"name": "scratch", "instance_id": v.ID, "delete_on_termination": true, "is_boot": false})
	got := must[[]datadack.Content](t)(c.VMs.Contents(ctx, v.ID))
	if len(got) != 2 || !strings.HasPrefix(got[0].String(), "snapshot before-upgrade") || !strings.HasPrefix(got[1].String(), "disk scratch") {
		t.Errorf("%v", got)
	}
}

func TestSecurityGroupsOfAVM(t *testing.T) {
	s, c, ctx := connect(t)
	group := func(name string) string {
		return must[*datadack.SecurityGroup](t)(c.SecurityGroups.Create(ctx, datadack.SecurityGroupCreate{Name: name})).ID
	}
	one, two, three := group("one"), group("two"), group("three")
	v := launch(t, c, ctx, func(in *datadack.VMCreate) { in.SecurityGroupIDs = []string{one, two} })
	for _, path := range []string{"POST /api/v1/compute/instances/" + v.ID + "/securitygroups", "DELETE /api/v1/compute/instances/" + v.ID + "/securitygroups/"} {
		method, path, _ := strings.Cut(path, " ")
		s.Inject(datadacktest.Fault{Method: method, Path: path, Lose: true})
	}
	if err := c.VMs.SetSecurityGroups(ctx, v.ID, []string{three}); err != nil {
		t.Fatal(err)
	}
	if got := must[[]string](t)(c.VMs.SecurityGroups(ctx, v.ID)); !slices.Equal(got, []string{three}) {
		t.Errorf("%v", got)
	}
	if err := c.SecurityGroups.Delete(ctx, three); err == nil {
		t.Error("a group in use was deleted")
	}
}

func TestSSHKeys(t *testing.T) {
	_, c, ctx := connect(t)
	in := datadack.SSHKeyCreate{Name: "laptop", PublicKey: "ssh-ed25519 AAAA me"}
	k := must[*datadack.SSHKey](t)(c.SSHKeys.Create(ctx, in))
	if got := must[*datadack.SSHKey](t)(c.SSHKeys.Get(ctx, k.ID)); got.PublicKey != in.PublicKey {
		t.Errorf("%+v", got)
	}
	if _, err := c.SSHKeys.Create(ctx, in); !datadack.IsConflict(err) || !strings.Contains(err.Error(), k.ID) {
		t.Errorf("a key that is saved already: %v", err)
	}
	if err := c.SSHKeys.Delete(ctx, k.ID); err != nil {
		t.Error(err)
	}
	if rows := must[[]datadack.SSHKey](t)(c.SSHKeys.List(ctx)); len(rows) != 0 {
		t.Errorf("%v", rows)
	}
	if _, err := c.SSHKeys.Create(ctx, in); err != nil {
		t.Errorf("a deleted key can be saved again: %v", err)
	}
}

func TestCatalog(t *testing.T) {
	_, c, ctx := connect(t)
	if mt := must[*datadack.MachineType](t)(c.Catalog.MachineTypeByID(ctx, datadacktest.MachineLargeFormerID)); mt.Name != datadacktest.MachineLarge {
		t.Errorf("%+v", mt)
	}
	if _, err := c.Catalog.MachineTypeByName(ctx, "huge"); err == nil || !strings.Contains(err.Error(), datadacktest.MachineSmall) {
		t.Errorf("the error should list the types: %v", err)
	}
	images := must[[]datadack.Image](t)(c.Catalog.Images(ctx))
	if len(images) != 3 || images[0].OS != "ubuntu" || !images[0].IsDefault {
		t.Errorf("%+v", images)
	}
}
