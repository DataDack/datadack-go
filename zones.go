package datadack

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// Zone is an availability zone. Its Code is what people use; other calls take
// its ID.
type Zone struct {
	ID          string `json:"id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	RegionCode  string `json:"region_code"`
	RegionName  string `json:"region_name"`
	IsAvailable bool   `json:"is_available"`
}

// Zones reads the availability zones.
type Zones struct {
	c    *Client
	mu   sync.Mutex
	rows []Zone
}

// List returns every active zone, ordered by code. The answer is kept, because
// zones rarely change.
func (z *Zones) List(ctx context.Context) ([]Zone, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.rows == nil {
		rows, err := call[[]Zone](ctx, z.c, http.MethodGet, "/api/v1/platform/infra/availability-zones", nil)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(rows, func(a, b Zone) int { return strings.Compare(a.Code, b.Code) })
		z.rows = rows
	}
	return slices.Clone(z.rows), nil
}

// ByCode finds a zone such as "ap-south-3a".
func (z *Zones) ByCode(ctx context.Context, code string) (*Zone, error) {
	return z.find(ctx, "code", code, func(r Zone) bool { return r.Code == code })
}

// ByID finds a zone by its id.
func (z *Zones) ByID(ctx context.Context, id string) (*Zone, error) {
	return z.find(ctx, "id", id, func(r Zone) bool { return r.ID == id })
}

func (z *Zones) find(ctx context.Context, by, value string, match func(Zone) bool) (*Zone, error) {
	rows, err := z.List(ctx)
	if err != nil {
		return nil, err
	}
	var codes []string
	for _, r := range rows {
		if match(r) {
			return &r, nil
		}
		codes = append(codes, r.Code)
	}
	return nil, fmt.Errorf("no availability zone has the %s %q; there are: %s", by, value, strings.Join(codes, ", "))
}
