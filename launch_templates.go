package datadack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

const launchTemplatePath = "/api/v1/compute/autoscaling/launchtemplates"

// LaunchTemplate is one version of a recipe for new VMs. Every version has an
// id of its own, and any of them names the template: calls that take a
// template's id take the id of any version.
type LaunchTemplate struct {
	ID string `json:"id"`
	// Name is what the versions of a template have in common.
	Name    string `json:"name"`
	Version int    `json:"version"`
	// DefaultVersion is what a group launches that asks for no version.
	DefaultVersion     int              `json:"default_version"`
	Description        string           `json:"description"`
	VersionDescription string           `json:"version_description"`
	Region             string           `json:"region"`
	MachineTypeID      string           `json:"machine_type_id"`
	ImageID            string           `json:"image_id"`
	SSHKeyID           string           `json:"ssh_key_id"`
	SecurityGroupIDs   textList         `json:"security_group_ids"`
	UserData           string           `json:"user_data"`
	BootDiskGB         int              `json:"disk_size_gb"`
	DataDisks          []LaunchDataDisk `json:"data_volumes"`
	PublicIPType       string           `json:"public_ip_type"`
	BillingCycle       string           `json:"billing_cycle"`
}

// PublicIP is the kind of public address the VMs get: PublicIPNone,
// PublicIPDynamic or PublicIPStatic.
func (t *LaunchTemplate) PublicIP() string {
	return (&VM{PublicIPType: t.PublicIPType}).PublicIPSort()
}

// LaunchDataDisk is an extra disk that every VM is launched with.
type LaunchDataDisk struct {
	SizeGB int `json:"size_gb"`
	// DeleteWithVM is nil for the API's default, which is to delete it.
	DeleteWithVM *bool `json:"delete_on_termination,omitempty"`
}

// LaunchTemplateInput is the whole of a new template or version: what it leaves
// empty, the version does not have.
type LaunchTemplateInput struct {
	Name             string // cannot change; a new version ignores it
	Description      string
	Region           string
	MachineTypeID    string // may be left to the group
	ImageID          string
	SSHKeyID         string
	SecurityGroupIDs []string
	UserData         string
	BootDiskGB       int
	DataDisks        []LaunchDataDisk
	PublicIP         string // PublicIPNone when empty
	BillingCycle     string // BillingHourly when empty
}

type launchTemplateBody struct {
	Name                string           `json:"name"`
	Description         string           `json:"description,omitempty"`
	Region              string           `json:"region"`
	MachineTypeID       string           `json:"machine_type_id,omitempty"`
	ImageID             string           `json:"image_id,omitempty"`
	SSHKeyID            string           `json:"ssh_key_id,omitempty"`
	SecurityGroupIDs    []string         `json:"security_group_ids,omitempty"`
	UserData            string           `json:"user_data,omitempty"`
	DiskSizeGB          int              `json:"disk_size_gb,omitempty"`
	DataVolumes         []LaunchDataDisk `json:"data_volumes,omitempty"`
	PublicIPType        string           `json:"public_ip_type"`
	BillingCycle        string           `json:"billing_cycle"`
	DeleteOnTermination bool             `json:"delete_on_termination"`
}

func (in LaunchTemplateInput) body() launchTemplateBody {
	b := launchTemplateBody{Name: in.Name, Description: in.Description, Region: in.Region, MachineTypeID: in.MachineTypeID, ImageID: in.ImageID,
		SSHKeyID: in.SSHKeyID, SecurityGroupIDs: in.SecurityGroupIDs, UserData: in.UserData, DiskSizeGB: in.BootDiskGB, DataVolumes: in.DataDisks,
		PublicIPType: in.PublicIP, BillingCycle: in.BillingCycle, DeleteOnTermination: true}
	switch b.PublicIPType {
	case "":
		b.PublicIPType = PublicIPNone
	case PublicIPDynamic:
		b.PublicIPType = launchDynamic
	}
	if b.BillingCycle == "" {
		b.BillingCycle = BillingHourly
	}
	return b
}

// LaunchTemplates manages the recipes that auto scaling groups launch from.
type LaunchTemplates struct{ c *Client }

func launchTemplate(id string) string { return launchTemplatePath + "/" + url.PathEscape(id) }

// Get reads the version with this id.
func (s *LaunchTemplates) Get(ctx context.Context, id string) (*LaunchTemplate, error) {
	return call[*LaunchTemplate](ctx, s.c, http.MethodGet, launchTemplate(id), nil)
}

// List reads every version of every template.
func (s *LaunchTemplates) List(ctx context.Context) ([]LaunchTemplate, error) {
	return list[LaunchTemplate](ctx, s.c, launchTemplatePath, url.Values{})
}

// Versions lists the versions of the template that has this id, newest first.
func (s *LaunchTemplates) Versions(ctx context.Context, id string) ([]LaunchTemplate, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(r LaunchTemplate) bool { return r.Name != t.Name })
	slices.SortFunc(rows, func(a, b LaunchTemplate) int { return b.Version - a.Version })
	return rows, nil
}

// Default reads the version that a group launches when it asks for none.
func (s *LaunchTemplates) Default(ctx context.Context, id string) (*LaunchTemplate, error) {
	t, err := s.Get(ctx, id)
	if err != nil || t.Version == t.DefaultVersion {
		return t, err
	}
	rows, err := s.Versions(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.Version == t.DefaultVersion {
			return &r, nil
		}
	}
	return t, nil // the API then launches this one too
}

// Create makes a template with its version 1.
func (s *LaunchTemplates) Create(ctx context.Context, in LaunchTemplateInput) (*LaunchTemplate, error) {
	return call[*LaunchTemplate](ctx, s.c, http.MethodPost, launchTemplatePath, in.body())
}

// CreateVersion adds a version. SetDefault has groups launch it.
func (s *LaunchTemplates) CreateVersion(ctx context.Context, id string, in LaunchTemplateInput) (*LaunchTemplate, error) {
	return call[*LaunchTemplate](ctx, s.c, http.MethodPost, launchTemplate(id)+"/versions", map[string]any{"template": in.body()})
}

// SetDefault picks the version for groups that ask for none. VMs that run
// already are not touched.
func (s *LaunchTemplates) SetDefault(ctx context.Context, id string, version int) error {
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPut, launchTemplate(id)+"/default-version/"+strconv.Itoa(version), nil)
	return err
}

// DeleteVersion deletes one version. It is refused for the default one and for
// one that a group launches.
func (s *LaunchTemplates) DeleteVersion(ctx context.Context, id string, version int) error {
	return s.c.remove(ctx, launchTemplate(id)+"/versions/"+strconv.Itoa(version))
}

// Delete deletes the template with all its versions. It is refused while a
// group uses it.
func (s *LaunchTemplates) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, launchTemplate(id))
}
