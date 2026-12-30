package datadack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

const routeTablePath = "/api/v1/vpc/routers/tables"

// What a Route sends traffic to.
const (
	// RouteLocal is the VPC itself. Every table has this one route, and it
	// cannot be made, changed or deleted.
	RouteLocal = "local"
	// RouteNATGateway takes only the destination 0.0.0.0/0.
	RouteNATGateway = "nat_gateway"
	RoutePeering    = "vpc_peering"
	// RouteVM is a VM of the VPC that passes traffic on, such as a firewall. It
	// cannot take 0.0.0.0/0.
	RouteVM = "instance"
)

// RouteTable decides where the traffic of its subnets goes. A subnet without a
// table of its own uses the VPC's main one.
type RouteTable struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	VPCID  string  `json:"vpc_id"`
	IsMain bool    `json:"is_main"`
	Routes []Route `json:"routes"`
	// Associations are the subnets that were given this table.
	Associations []struct {
		SubnetID string `json:"subnet_id"`
	} `json:"associations"`
}

// SubnetIDs are the subnets that were given this table.
func (t *RouteTable) SubnetIDs() []string {
	var out []string
	for _, a := range t.Associations {
		out = append(out, a.SubnetID)
	}
	return out
}

// Route sends the traffic for one destination somewhere.
type Route struct {
	ID           string `json:"id"`
	RouteTableID string `json:"route_table_id"`
	Status       string `json:"status"`
	RouteInput
}

// RouteInput is a new route.
type RouteInput struct {
	DestinationCIDR string `json:"destination_cidr"`
	RouteTarget
}

// RouteTarget is where a route sends traffic.
type RouteTarget struct {
	Type string `json:"target_type"`
	ID   string `json:"target_id"`
}

// RouteTableCreate is a new table. It cannot be changed later.
type RouteTableCreate struct {
	Name  string `json:"name"`
	VPCID string `json:"vpc_id"`
}

// RouteTables manages route tables, their routes and their subnets.
type RouteTables struct{ c *Client }

func routeTable(id string) string { return routeTablePath + "/" + url.PathEscape(id) }

// Get reads one table with its routes and subnets.
func (s *RouteTables) Get(ctx context.Context, id string) (*RouteTable, error) {
	return call[*RouteTable](ctx, s.c, http.MethodGet, routeTable(id), nil)
}

// List reads the tables of a VPC, or of the whole account when vpcID is empty.
func (s *RouteTables) List(ctx context.Context, vpcID string) ([]RouteTable, error) {
	return list[RouteTable](ctx, s.c, routeTablePath, inVPC(vpcID))
}

// Create makes a table that has only the local route.
func (s *RouteTables) Create(ctx context.Context, in RouteTableCreate) (*RouteTable, error) {
	return call[*RouteTable](ctx, s.c, http.MethodPost, routeTablePath, in)
}

// SetSubnets makes these the only subnets of a table. They leave the table they
// had, and those left out go back to the VPC's main table.
func (s *RouteTables) SetSubnets(ctx context.Context, id string, subnetIDs []string) error {
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPut, routeTable(id)+"/associations", map[string][]string{"subnet_ids": append([]string{}, subnetIDs...)})
	return err
}

// Delete deletes a table and its routes. Its subnets go back to the VPC's main
// table, which itself cannot be deleted.
func (s *RouteTables) Delete(ctx context.Context, id string) error {
	return unlessGone(s.c.remove(ctx, routeTable(id)+"?force=true"), func() error { _, err := s.Get(ctx, id); return err })
}

// GetRoute reads one route. IsNotFound tells whether the route, or its whole
// table, is gone.
func (s *RouteTables) GetRoute(ctx context.Context, id, routeID string) (*Route, error) {
	rows, err := call[[]Route](ctx, s.c, http.MethodGet, routeTable(id)+"/routes", nil)
	return pick(rows, err, "route", routeTable(id)+"/routes", func(r Route) bool { return r.ID == routeID })
}

// AddRoute adds a route. A table has at most one for a destination.
func (s *RouteTables) AddRoute(ctx context.Context, id string, in RouteInput) (*Route, error) {
	return call[*Route](ctx, s.c, http.MethodPost, routeTable(id)+"/routes", in)
}

// SetRouteTarget makes a route send its traffic somewhere else.
func (s *RouteTables) SetRouteTarget(ctx context.Context, id, routeID string, to RouteTarget) (*Route, error) {
	return call[*Route](ctx, s.c, http.MethodPut, routeTable(id)+"/routes/"+url.PathEscape(routeID), to)
}

// DeleteRoute deletes a route.
func (s *RouteTables) DeleteRoute(ctx context.Context, id, routeID string) error {
	return unlessGone(s.c.remove(ctx, routeTable(id)+"/routes/"+url.PathEscape(routeID)),
		func() error { _, err := s.GetRoute(ctx, id, routeID); return err })
}
