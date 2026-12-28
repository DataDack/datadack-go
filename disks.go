package datadack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

const diskPath = "/api/v1/compute/diskstorage"

// Disk is a block storage volume.
type Disk struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Description         string `json:"description"`
	SizeGB              int    `json:"size_gb"`
	Region              string `json:"region"`
	Zone                string `json:"zone"` // a zone's code
	Status              string `json:"status"`
	IsBoot              bool   `json:"is_boot"`
	DeleteOnTermination bool   `json:"delete_on_termination"`
	// VMID is the VM the disk is attached to, or "".
	VMID string `json:"instance_id"`
}

// DiskCreate is a new disk.
type DiskCreate struct {
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	SizeGB       int    `json:"size_gb"`
	Region       string `json:"region"`
	Zone         string `json:"zone"`
	BillingCycle string `json:"billing_cycle"`
}

// DiskUpdate changes the fields that are set. Resize changes the size.
type DiskUpdate struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// Disks manages data disks.
type Disks struct{ c *Client }

func disk(id string) string { return diskPath + "/" + url.PathEscape(id) }

// Get reads one disk.
func (s *Disks) Get(ctx context.Context, id string) (*Disk, error) {
	return call[*Disk](ctx, s.c, http.MethodGet, disk(id), nil)
}

// List reads the disks attached to a VM, its boot disk included, or all disks
// of the account when vmID is empty.
func (s *Disks) List(ctx context.Context, vmID string) ([]Disk, error) {
	return list[Disk](ctx, s.c, diskPath, ofVM(vmID))
}

func ofVM(id string) url.Values {
	if id == "" {
		return url.Values{}
	}
	return url.Values{"instance_id": {id}}
}

// Create makes a disk. It is ready at once.
func (s *Disks) Create(ctx context.Context, in DiskCreate) (*Disk, error) {
	return call[*Disk](ctx, s.c, http.MethodPost, diskPath, in)
}

// Update changes a disk's name or description.
func (s *Disks) Update(ctx context.Context, id string, in DiskUpdate) (*Disk, error) {
	return call[*Disk](ctx, s.c, http.MethodPut, disk(id), in)
}

// Resize grows a disk. It cannot shrink, and the VM it is attached to must be
// stopped.
func (s *Disks) Resize(ctx context.Context, id string, sizeGB int) (*Disk, error) {
	return call[*Disk](ctx, s.c, http.MethodPost, disk(id)+"/resize", map[string]int{"size_gb": sizeGB})
}

// Attach plugs a disk into a VM, which must have been launched.
//
// The API takes no retry key here, so the request is sent once. When its
// answer is lost, the disk says whether it worked.
func (s *Disks) Attach(ctx context.Context, id, vmID string) (*Disk, error) {
	account, err := s.c.Account(ctx)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]string{"instance_id": vmID})
	if err != nil {
		return nil, err
	}
	_, err = s.c.Do(ctx, Request{Method: http.MethodPost, Path: disk(id) + "/attach", Account: account, Body: body, Write: true})
	if err != nil && !IsUnsure(err) {
		return nil, err
	}
	d, readErr := s.Get(ctx, id)
	switch {
	case readErr != nil && err == nil:
		return nil, readErr
	case readErr != nil || d.VMID != vmID && err != nil:
		return nil, err
	}
	return d, nil
}

// Detach unplugs a disk from its VM. Its data stays on the VM's host, so that
// VM can be deleted only after the disk.
func (s *Disks) Detach(ctx context.Context, id string) (*Disk, error) {
	return call[*Disk](ctx, s.c, http.MethodPost, disk(id)+"/detach", nil)
}

// Delete deletes a detached disk and its data.
func (s *Disks) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, disk(id))
}
