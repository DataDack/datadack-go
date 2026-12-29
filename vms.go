package datadack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const vmPath = "/api/v1/compute/instances"

// Kinds of public address of a VM.
const (
	PublicIPNone = "none"
	// PublicIPDynamic is free, and changes when the VM stops and starts.
	PublicIPDynamic = "dynamic"
	// PublicIPStatic is kept as long as the VM exists, and billed with it.
	PublicIPStatic = "static"
	// PublicIPReserved belongs to a StaticIP that is attached to the VM.
	PublicIPReserved = "reserved"
)

// VM is a virtual machine.
type VM struct {
	ID                    string `json:"id"`
	Name                  string `json:"name"`
	Description           string `json:"description"`
	Status                string `json:"status"`
	ProvisionError        string `json:"provision_error"` // says why Status is failed
	Region                string `json:"region"`
	Zone                  string `json:"zone"` // a zone's code
	MachineTypeID         string `json:"machine_type_id"`
	ImageID               string `json:"image_id"`
	VPCID                 string `json:"vpc_id"`
	SubnetID              string `json:"subnet_id"`
	SSHKeyID              string `json:"ssh_key_id"`
	ResourceGroupID       string `json:"resource_group_id"`
	UserData              string `json:"user_data"`
	Hostname              string `json:"hostname"`
	PrivateIP             string `json:"private_ip"`
	PublicIP              string `json:"public_ip"`
	BootDiskGB            int    `json:"disk_size_gb"`
	TerminationProtection bool   `json:"termination_protection"`
	// PublicIPKind is one of the PublicIP constants. PublicIPType is an older
	// field that does not tell a reserved address from a static one.
	PublicIPKind string `json:"public_ip_kind"`
	PublicIPType string `json:"public_ip_type"`
	// MonthlyTerm says that the VM stays until its billing month ends while it
	// is billed monthly.
	MonthlyTerm bool `json:"monthly_term"`
	// DeleteAt is when the VM will be deleted, after ScheduleDeletion.
	DeleteAt *time.Time `json:"delete_at"`
}

// PublicIPSort is the kind of the VM's public address: one of the PublicIP
// constants.
func (v *VM) PublicIPSort() string {
	switch {
	case v.PublicIPKind != "":
		return v.PublicIPKind
	case v.PublicIPType == launchDynamic:
		return PublicIPDynamic
	case v.PublicIPType == "":
		return PublicIPNone
	}
	return v.PublicIPType
}

// launchDynamic is what a launch calls PublicIPDynamic.
const launchDynamic = "ephemeral"

// VMCreate is a new VM.
type VMCreate struct {
	Name             string
	Description      string
	Region           string
	Zone             string // a zone's code; the subnet's when it has one
	MachineTypeID    string
	ImageID          string
	SubnetID         string
	SecurityGroupIDs []string // the VPC's default group when empty
	SSHKeyID         string
	ResourceGroupID  string
	UserData         string
	PrivateIP        string // picked from the subnet when empty
	BootDiskGB       int
	PublicIP         string // PublicIPNone, PublicIPDynamic or PublicIPStatic
	// TerminationProtection makes the API refuse to delete the VM.
	TerminationProtection bool
	// BillingCycle is BillingMonthly when empty. A monthly VM stays until its
	// billing month ends, unless support deletes it earlier; an hourly one can
	// be deleted at any time.
	BillingCycle string
}

type vmCreate struct {
	Name                  string   `json:"name"`
	Description           string   `json:"description,omitempty"`
	Region                string   `json:"region"`
	Zone                  string   `json:"zone,omitempty"`
	MachineTypeID         string   `json:"machine_type_id"`
	ImageID               string   `json:"image_id"`
	SubnetID              string   `json:"subnet_id,omitempty"`
	SecurityGroupIDs      []string `json:"security_group_ids,omitempty"`
	SSHKeyID              string   `json:"ssh_key_id,omitempty"`
	ResourceGroupID       string   `json:"resource_group_id,omitempty"`
	UserData              string   `json:"user_data,omitempty"`
	PrivateIP             string   `json:"private_ip,omitempty"`
	DiskSizeGB            int      `json:"disk_size_gb,omitempty"`
	PublicIPType          string   `json:"public_ip_type"`
	TerminationProtection bool     `json:"termination_protection"`
	DeleteOnTermination   bool     `json:"delete_on_termination"`
	BillingCycle          string   `json:"billing_cycle"`
}

// VMUpdate changes the fields that are set.
type VMUpdate struct {
	Name                  string `json:"name,omitempty"`
	Description           string `json:"description,omitempty"`
	TerminationProtection *bool  `json:"termination_protection,omitempty"`
}

// VMs manages virtual machines.
type VMs struct{ c *Client }

func vm(id string) string { return vmPath + "/" + url.PathEscape(id) }

func (v *VM) state() state { return state{v.Status, v.ProvisionError} }

// Get reads one VM.
func (s *VMs) Get(ctx context.Context, id string) (*VM, error) {
	return call[*VM](ctx, s.c, http.MethodGet, vm(id), nil)
}

// List reads the account's VMs.
func (s *VMs) List(ctx context.Context) ([]VM, error) {
	return list[VM](ctx, s.c, vmPath, url.Values{})
}

// Create launches a VM. WaitRunning waits until it runs. With monthly billing
// the month is charged then. With hourly billing the wallet must hold enough
// for the first 24 hours. Not every account may use hourly billing.
func (s *VMs) Create(ctx context.Context, in VMCreate) (*VM, error) {
	billing := in.BillingCycle
	if billing == "" {
		billing = BillingMonthly
	}
	address := in.PublicIP
	switch address {
	case "":
		address = PublicIPNone
	case PublicIPDynamic:
		address = launchDynamic
	}
	return call[*VM](ctx, s.c, http.MethodPost, vmPath, vmCreate{
		Name: in.Name, Description: in.Description, Region: in.Region, Zone: in.Zone, MachineTypeID: in.MachineTypeID, ImageID: in.ImageID,
		SubnetID: in.SubnetID, SecurityGroupIDs: in.SecurityGroupIDs, SSHKeyID: in.SSHKeyID, ResourceGroupID: in.ResourceGroupID,
		UserData: in.UserData, PrivateIP: in.PrivateIP, DiskSizeGB: in.BootDiskGB, PublicIPType: address,
		TerminationProtection: in.TerminationProtection, DeleteOnTermination: true, BillingCycle: billing,
	})
}

// Update changes a VM's name, description or protection.
func (s *VMs) Update(ctx context.Context, id string, in VMUpdate) (*VM, error) {
	return call[*VM](ctx, s.c, http.MethodPut, vm(id), in)
}

// Delete starts to delete a VM with its boot disk and everything in Contents.
// WaitGone waits for the end.
//
// It is refused (see IsHoldingDisks) while the VM's host still has the data of
// a disk that is, or last was, attached to it, and (see IsInBillingMonth) while
// the month of a VM that is billed monthly is not over.
func (s *VMs) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, vm(id))
}

// IsInBillingMonth reports whether a VM was not deleted because it is billed
// monthly and its month is not over. ScheduleDeletion has it deleted then, and
// DataDack support can delete it earlier.
func IsInBillingMonth(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == "BillingMonthNotOver"
}

// ScheduleDeletion has a VM deleted at the end of its billing month, before the
// next month is charged.
func (s *VMs) ScheduleDeletion(ctx context.Context, id string) (*VM, error) {
	return call[*VM](ctx, s.c, http.MethodPost, vm(id)+"/scheduled-deletion", struct{}{})
}

// CancelDeletion takes back a ScheduleDeletion.
func (s *VMs) CancelDeletion(ctx context.Context, id string) (*VM, error) {
	return call[*VM](ctx, s.c, http.MethodDelete, vm(id)+"/scheduled-deletion", nil)
}

// DeleteAfterDisks is Delete for a caller that deletes the VM's disks at the
// same time: while disks hold it up, it tries again for about two minutes.
func (s *VMs) DeleteAfterDisks(ctx context.Context, id string) error {
	const tries = 40
	for i := 1; ; i++ {
		err := s.Delete(ctx, id)
		if !IsHoldingDisks(err) || i == tries || s.c.sleep(ctx, s.c.cfg.PollInterval) != nil {
			return err
		}
	}
}

// IsHoldingDisks reports whether a VM was not deleted because the data of a
// disk would be lost with it.
func IsHoldingDisks(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusConflict && strings.Contains(e.Message, "holds data disks")
}

// Contents lists what is deleted together with a VM although it is a resource
// of its own: its snapshots, and the data disks that are set to go with it.
func (s *VMs) Contents(ctx context.Context, id string) ([]Content, error) {
	snapshots, err := list[Content](ctx, s.c, "/api/v1/compute/snapshots", ofVM(id))
	if err != nil {
		return nil, err
	}
	for i := range snapshots {
		snapshots[i].Kind = "snapshots"
	}
	disks, err := s.c.Disks.List(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, d := range disks {
		if !d.IsBoot && d.DeleteOnTermination {
			snapshots = append(snapshots, Content{Kind: "disks", ID: d.ID, Name: d.Name})
		}
	}
	return snapshots, nil
}

// WaitRunning waits until a new or started VM runs, or ctx ends.
func (s *VMs) WaitRunning(ctx context.Context, id string) (*VM, error) {
	return waitFor(ctx, s.c, "VM", id, StatusRunning, []string{StatusPending, StatusProvisioning, StatusStarting}, s.Get, (*VM).state)
}

// WaitGone waits until a deleted VM is gone, or ctx ends.
func (s *VMs) WaitGone(ctx context.Context, id string) error {
	return waitGone(ctx, s.c, "VM", id, s.Get, (*VM).state)
}

// Stop stops a VM and waits until it has stopped. A dynamic public address is
// given back.
func (s *VMs) Stop(ctx context.Context, id string) (*VM, error) {
	if _, err := call[*VM](ctx, s.c, http.MethodPost, vm(id)+"/actions/stop", nil); err != nil {
		return nil, err
	}
	return waitFor(ctx, s.c, "VM", id, StatusStopped, []string{StatusStopping}, s.Get, (*VM).state)
}

// Start starts a VM and waits until it runs.
func (s *VMs) Start(ctx context.Context, id string) (*VM, error) {
	if _, err := call[*VM](ctx, s.c, http.MethodPost, vm(id)+"/actions/start", nil); err != nil {
		return nil, err
	}
	return s.WaitRunning(ctx, id)
}

// SetMachineType changes the size of a stopped VM.
func (s *VMs) SetMachineType(ctx context.Context, id, machineTypeID string) (*VM, error) {
	return call[*VM](ctx, s.c, http.MethodPost, vm(id)+"/machine-type", map[string]string{"machine_type_id": machineTypeID})
}

// SetBillingCycle moves a running or stopped VM to BillingHourly or
// BillingMonthly, with the disks and static IPs attached to it. Moving to
// monthly charges a month at once. Moving to hourly gives back what is left of
// the month. It is no error when the VM has that billing already.
// Client.BillingCycle reads it.
func (s *VMs) SetBillingCycle(ctx context.Context, id, cycle string) error {
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPost, vm(id)+"/billing-cycle", map[string]string{"billing_cycle": cycle})
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusConflict && strings.Contains(e.Message, "already billed on that cycle") {
		return nil
	}
	return err
}

// ResizeBootDisk grows the boot disk of a stopped VM.
func (s *VMs) ResizeBootDisk(ctx context.Context, id string, sizeGB int) error {
	disks, err := s.c.Disks.List(ctx, id)
	if err != nil {
		return err
	}
	for _, d := range disks {
		if d.IsBoot {
			_, err := s.c.Disks.Resize(ctx, d.ID, sizeGB)
			return err
		}
	}
	return fmt.Errorf("VM %s has no boot disk", id)
}

// NeedsStop reports whether SetPublicIP works only on a stopped VM.
func NeedsStop(from, to string) bool {
	return from != to && (from == PublicIPNone || to == PublicIPNone)
}

// SetPublicIP changes the kind of a VM's own public address to PublicIPNone,
// PublicIPDynamic or PublicIPStatic. A reserved address must be detached first.
func (s *VMs) SetPublicIP(ctx context.Context, id, kind string) (*VM, error) {
	v, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	have := v.PublicIPSort()
	post := func(path string, body any) (*VM, error) {
		return call[*VM](ctx, s.c, http.MethodPost, vm(id)+"/public-ip"+path, body)
	}
	switch {
	case have == kind:
		return v, nil
	case have == PublicIPReserved:
		return nil, fmt.Errorf("VM %s has a reserved static IP; detach it first", id)
	case !NeedsStop(have, kind) && v.PublicIP != "":
		return post("/type", map[string]string{"type": kind}) // keeps the address
	}
	// A stopped VM with a dynamic address has none to keep.
	if have != PublicIPNone {
		if v, err = post("/release", map[string]bool{"keep_reservation": true}); err != nil || kind == PublicIPNone {
			return v, err
		}
	}
	return post("", map[string]string{"type": kind})
}

// SecurityGroups reads the ids of the groups attached to a VM, in order.
func (s *VMs) SecurityGroups(ctx context.Context, id string) ([]string, error) {
	groups, err := call[[]SecurityGroup](ctx, s.c, http.MethodGet, vm(id)+"/securitygroups", nil)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(groups))
	for _, g := range groups {
		ids = append(ids, g.ID)
	}
	slices.Sort(ids)
	return ids, nil
}

// SetSecurityGroups attaches and detaches groups until the VM has exactly
// these. New ones come first, so the VM is never without rules. The API keeps
// at least one.
func (s *VMs) SetSecurityGroups(ctx context.Context, id string, want []string) error {
	have, err := s.SecurityGroups(ctx, id)
	if err != nil {
		return err
	}
	for _, g := range want {
		if slices.Contains(have, g) {
			continue
		}
		if err := s.send(ctx, http.MethodPost, vm(id)+"/securitygroups", map[string]string{"security_group_id": g}); err != nil {
			return err
		}
	}
	for _, g := range have {
		if slices.Contains(want, g) {
			continue
		}
		if err := s.send(ctx, http.MethodDelete, vm(id)+"/securitygroups/"+url.PathEscape(g), nil); err != nil {
			// Repeating a detach whose answer was lost says "not attached".
			if now, readErr := s.SecurityGroups(ctx, id); readErr != nil || slices.Contains(now, g) {
				return err
			}
		}
	}
	return nil
}

// send makes a change whose answer holds nothing.
func (s *VMs) send(ctx context.Context, method, path string, body any) error {
	_, err := call[json.RawMessage](ctx, s.c, method, path, body)
	return err
}
