package datadack

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// MachineType is a size of VM. People use its Name; other calls take its ID.
type MachineType struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"` // such as "dd.compute.16"
	Description  string  `json:"description"`
	Family       string  `json:"family"`
	Architecture string  `json:"architecture"`
	VCPUs        int     `json:"vcpus"`
	MemoryGB     float64 `json:"ram_gb"`
	GPUs         int     `json:"gpu_count"`
	// MonthlyPrice is in rupees, before tax.
	MonthlyPrice float64 `json:"price_monthly"`
	// FormerIDs are ids that older VMs still carry for this type.
	FormerIDs []string `json:"merged_ids"`
}

// Is reports whether a VM's machine type id is this type.
func (t *MachineType) Is(id string) bool { return t.ID == id || slices.Contains(t.FormerIDs, id) }

// Image is one version of an operating system that a VM can be created from.
type Image struct {
	ID           string // what VMCreate takes
	OS           string // such as "ubuntu"
	Version      string // such as "24.04"
	Name         string // such as "Ubuntu 24.04 LTS"
	Architecture string
	IsDefault    bool // the version of its OS to use when none is named
}

// Catalog reads machine types and images.
type Catalog struct {
	c     *Client
	mu    sync.Mutex
	types []MachineType
}

// MachineTypes lists the machine types by name. The answer is kept.
func (s *Catalog) MachineTypes(ctx context.Context) ([]MachineType, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.types == nil {
		rows, err := list[MachineType](ctx, s.c, "/api/v1/platform/pricing/vm-prices", url.Values{})
		if err != nil {
			return nil, err
		}
		slices.SortFunc(rows, func(a, b MachineType) int { return strings.Compare(a.Name, b.Name) })
		s.types = rows
	}
	return slices.Clone(s.types), nil
}

// MachineTypeByName finds a type such as "dd.compute.16".
func (s *Catalog) MachineTypeByName(ctx context.Context, name string) (*MachineType, error) {
	return s.machineType(ctx, name, func(t MachineType) bool { return t.Name == name })
}

// MachineTypeByID finds a type by its id, or one it had before.
func (s *Catalog) MachineTypeByID(ctx context.Context, id string) (*MachineType, error) {
	return s.machineType(ctx, id, func(t MachineType) bool { return t.Is(id) })
}

func (s *Catalog) machineType(ctx context.Context, wanted string, match func(MachineType) bool) (*MachineType, error) {
	rows, err := s.MachineTypes(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, t := range rows {
		if match(t) {
			return &t, nil
		}
		names = append(names, t.Name)
	}
	return nil, fmt.Errorf("there is no machine type %q; there are: %s", wanted, strings.Join(names, ", "))
}

// Images lists the images that new VMs can use.
func (s *Catalog) Images(ctx context.Context) ([]Image, error) {
	families, err := call[[]struct {
		Name     string `json:"name"`
		IsActive bool   `json:"is_active"`
		Versions []struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			OSVersion    string `json:"os_version"`
			Architecture string `json:"architecture"`
			IsDefault    bool   `json:"is_default"`
			Status       string `json:"status"`
		} `json:"versions"`
	}](ctx, s.c, http.MethodGet, "/api/v1/platform/infra/catalog/images", nil)
	if err != nil {
		return nil, err
	}
	var out []Image
	for _, f := range families {
		for _, v := range f.Versions {
			if f.IsActive && v.Status == StatusAvailable {
				out = append(out, Image{ID: v.ID, OS: f.Name, Version: v.OSVersion, Name: v.Name, Architecture: v.Architecture, IsDefault: v.IsDefault})
			}
		}
	}
	return out, nil
}
