package datadack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const autoScalingPath = "/api/v1/compute/autoscaling"

// StatusActive is the state of an auto scaling group or load balancer that
// works.
const StatusActive = "active"

// Which version of its template a group launches, when it is not a number.
const (
	// LaunchDefault is the template's default version.
	LaunchDefault = 0
	// LaunchLatest is the template's newest version.
	LaunchLatest = -1
)

// What decides whether a group replaces a VM.
const (
	// HealthOfVM looks at whether the VM runs.
	HealthOfVM = "instance"
	// HealthOfTarget also looks at the health checks of the target groups.
	HealthOfTarget = "load_balancer"
)

// AutoScalingGroup keeps a number of VMs running from a launch template.
type AutoScalingGroup struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Region           string `json:"region"`
	Status           string `json:"status"` // active, suspended or deleting
	LaunchTemplateID string `json:"launch_template_id"`
	// LaunchTemplateVersion is a version's number, LaunchDefault or
	// LaunchLatest.
	LaunchTemplateVersion int `json:"launch_template_version"`
	MinSize               int `json:"min_size"`
	MaxSize               int `json:"max_size"`
	// DesiredSize is how many VMs the group should have now. Scaling policies
	// and schedules change it.
	DesiredSize int `json:"desired_capacity"`
	// SubnetIDs is filled in by Get only.
	SubnetIDs           []string `json:"subnet_ids"`
	TargetGroupIDs      []string `json:"target_group_ids"`
	HealthCheckType     string   `json:"health_check_type"`
	HealthCheckGraceS   int      `json:"health_check_grace_period"`
	CooldownS           int      `json:"cooldown_seconds"`
	MaxLifetimeS        *int     `json:"max_instance_lifetime"`
	TerminationPolicies textList `json:"termination_policies"`
	ZoneBalance         string   `json:"az_distribution"`
	// Revision goes up with every change of the group.
	Revision int64 `json:"revision"`
	Mixed    struct {
		Overrides []machineTypeRef `json:"overrides"`
	} `json:"mixed_instances_policy"`
}

type machineTypeRef struct {
	MachineTypeID string `json:"machine_type_id"`
}

// MachineTypeIDs are the group's own machine types, the preferred one first.
// It is empty when the group uses the template's.
func (g *AutoScalingGroup) MachineTypeIDs() []string {
	var out []string
	for _, o := range g.Mixed.Overrides {
		out = append(out, o.MachineTypeID)
	}
	return out
}

func (g *AutoScalingGroup) state() state { return state{g.Status, ""} }

// textList reads a list that the API writes as JSON, as JSON inside a text, or
// as a PostgreSQL array inside a text.
type textList []string

func (l *textList) UnmarshalJSON(b []byte) error {
	var rows []string
	if json.Unmarshal(b, &rows) == nil {
		*l = rows
		return nil
	}
	var text string
	if err := json.Unmarshal(b, &text); err != nil {
		return err
	}
	*l = nil
	switch {
	case text == "" || text == "{}":
		return nil
	case strings.HasPrefix(text, "{") && strings.HasSuffix(text, "}"):
		for _, v := range strings.Split(text[1:len(text)-1], ",") {
			*l = append(*l, strings.Trim(v, `"`))
		}
		return nil
	}
	return json.Unmarshal([]byte(text), (*[]string)(l))
}

// AutoScalingGroupCreate is a new group.
type AutoScalingGroupCreate struct {
	Name                  string   `json:"name"`
	Description           string   `json:"description,omitempty"`
	MinSize               int      `json:"min_size"`
	MaxSize               int      `json:"max_size"`
	DesiredSize           int      `json:"desired_capacity"`
	LaunchTemplateID      string   `json:"launch_template_id"`
	LaunchTemplateVersion int      `json:"launch_template_version,omitempty"`
	SubnetIDs             []string `json:"subnet_ids"`
	// MachineTypeID is used instead of the template's.
	// AutoScaling.SetMachineTypes sets more than one.
	MachineTypeID       string   `json:"machine_type_id,omitempty"`
	TargetGroupIDs      []string `json:"target_group_ids,omitempty"`
	HealthCheckType     string   `json:"health_check_type,omitempty"`
	HealthCheckGraceS   int      `json:"health_check_grace_period,omitempty"`
	CooldownS           int      `json:"cooldown_seconds,omitempty"`
	MaxLifetimeS        *int     `json:"max_instance_lifetime,omitempty"`
	TerminationPolicies []string `json:"termination_policies,omitempty"`
	ZoneBalance         string   `json:"az_distribution,omitempty"`
}

// AutoScalingGroupUpdate changes the fields that are set.
type AutoScalingGroupUpdate struct {
	Description           *string   `json:"description,omitempty"`
	MinSize               *int      `json:"min_size,omitempty"`
	MaxSize               *int      `json:"max_size,omitempty"`
	DesiredSize           *int      `json:"desired_capacity,omitempty"`
	LaunchTemplateID      string    `json:"launch_template_id,omitempty"`
	LaunchTemplateVersion *int      `json:"launch_template_version,omitempty"`
	TargetGroupIDs        *[]string `json:"target_group_ids,omitempty"`
	HealthCheckType       string    `json:"health_check_type,omitempty"`
	HealthCheckGraceS     *int      `json:"health_check_grace_period,omitempty"`
	CooldownS             *int      `json:"cooldown_seconds,omitempty"`
	MaxLifetimeS          *int      `json:"max_instance_lifetime,omitempty"`
	TerminationPolicies   []string  `json:"termination_policies,omitempty"`
	ZoneBalance           string    `json:"az_distribution,omitempty"`
}

// GroupVM is a VM of a group.
type GroupVM struct {
	VMID           string `json:"instance_id"`
	Name           string `json:"name"`
	LifecycleState string `json:"lifecycle_state"`
	Health         string `json:"health_status"`
	Status         string `json:"status"` // the VM's own
	ProvisionError string `json:"provision_error"`
	Zone           string `json:"zone"`
	PrivateIP      string `json:"private_ip"`
	PublicIP       string `json:"public_ip"`
	TemplateName   string `json:"launch_template_name"`
	Version        int    `json:"launch_template_version"`
}

// InService reports whether the VM counts as a working one.
func (v *GroupVM) InService() bool {
	return v.LifecycleState == "InService" || v.LifecycleState == "in_service"
}

// AutoScaling manages auto scaling groups, their policies and their schedules.
type AutoScaling struct{ c *Client }

func autoScalingGroup(id string) string { return autoScalingPath + "/" + url.PathEscape(id) }

// Get reads one group.
func (s *AutoScaling) Get(ctx context.Context, id string) (*AutoScalingGroup, error) {
	return call[*AutoScalingGroup](ctx, s.c, http.MethodGet, autoScalingGroup(id), nil)
}

// List reads the account's groups, without their SubnetIDs.
func (s *AutoScaling) List(ctx context.Context) ([]AutoScalingGroup, error) {
	return list[AutoScalingGroup](ctx, s.c, autoScalingPath, url.Values{})
}

// Create makes a group, which starts to launch its VMs. WaitForVMs waits until
// they run.
func (s *AutoScaling) Create(ctx context.Context, in AutoScalingGroupCreate) (*AutoScalingGroup, error) {
	g, err := call[*AutoScalingGroup](ctx, s.c, http.MethodPost, autoScalingPath, in)
	if err == nil && g.SubnetIDs == nil {
		g.SubnetIDs = in.SubnetIDs
	}
	return g, err
}

// Update changes a group. VMs that run already keep the template and machine
// type they were launched with; StartRefresh replaces them.
//
// When only MinSize or MaxSize is given and the group's DesiredSize falls
// outside the new limits, it moves with them.
func (s *AutoScaling) Update(ctx context.Context, id string, in AutoScalingGroupUpdate) (*AutoScalingGroup, error) {
	return s.revise(ctx, id, func(g *AutoScalingGroup) (*AutoScalingGroup, error) {
		body := struct {
			Revision int64 `json:"revision"`
			AutoScalingGroupUpdate
		}{g.Revision, in}
		low, high := g.MinSize, g.MaxSize
		if in.MinSize != nil {
			low = *in.MinSize
		}
		if in.MaxSize != nil {
			high = *in.MaxSize
		}
		if fit := max(low, min(high, g.DesiredSize)); in.DesiredSize == nil && fit != g.DesiredSize {
			body.DesiredSize = &fit
		}
		_, err := call[*AutoScalingGroup](ctx, s.c, http.MethodPut, autoScalingGroup(id), body)
		if err != nil {
			return nil, err
		}
		return s.Get(ctx, id)
	})
}

// SetMachineTypes sets the machine types the group launches, the preferred one
// first: the next is used when no host has room for the one before. None means
// the template's.
func (s *AutoScaling) SetMachineTypes(ctx context.Context, id string, machineTypeIDs []string) (*AutoScalingGroup, error) {
	rows := []machineTypeRef{}
	for _, t := range machineTypeIDs {
		rows = append(rows, machineTypeRef{t})
	}
	return s.revise(ctx, id, func(*AutoScalingGroup) (*AutoScalingGroup, error) {
		if _, err := call[json.RawMessage](ctx, s.c, http.MethodPut, autoScalingGroup(id)+"/mixed-instances", map[string]any{"overrides": rows}); err != nil {
			return nil, err
		}
		return s.Get(ctx, id)
	})
}

// revise repeats a change when the group itself, scaling, was faster.
func (s *AutoScaling) revise(ctx context.Context, id string, change func(*AutoScalingGroup) (*AutoScalingGroup, error)) (*AutoScalingGroup, error) {
	for try := 1; ; try++ {
		g, err := s.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		out, err := change(g)
		var e *Error
		if try == 5 || !errors.As(err, &e) || !strings.Contains(e.Message, "revision conflict") {
			return out, err
		}
	}
}

// Delete starts to delete a group with all its VMs, also those that are billed
// monthly. WaitGone waits for the end.
func (s *AutoScaling) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, autoScalingGroup(id))
}

// WaitGone waits until a deleted group and its VMs are gone, or ctx ends.
func (s *AutoScaling) WaitGone(ctx context.Context, id string) error {
	return waitGone(ctx, s.c, "auto scaling group", id, s.Get, (*AutoScalingGroup).state)
}

// VMs lists the VMs of a group, without those that are gone.
func (s *AutoScaling) VMs(ctx context.Context, id string) ([]GroupVM, error) {
	rows, err := call[[]GroupVM](ctx, s.c, http.MethodGet, autoScalingGroup(id)+"/instances", nil)
	if err != nil {
		return nil, err
	}
	var out []GroupVM
	for _, v := range rows {
		if v.LifecycleState != "terminated" && v.LifecycleState != "detached" {
			out = append(out, v)
		}
	}
	return out, nil
}

// WaitForVMs waits until as many VMs work as the group should have, or ctx
// ends. The error then says what is wrong with the others.
func (s *AutoScaling) WaitForVMs(ctx context.Context, id string) error {
	progress := "none of its VMs were seen running"
	fail := func(err error) error {
		if ctx.Err() == nil {
			return err
		}
		return fmt.Errorf("%s: %w", progress, waited(ctx, err, "auto scaling group", id, "have its VMs"))
	}
	for {
		g, err := s.Get(ctx, id)
		if err != nil {
			return fail(err)
		}
		vms, err := s.VMs(ctx, id)
		if err != nil {
			return fail(err)
		}
		working, why := 0, ""
		for _, v := range vms {
			if v.InService() {
				working++
			} else if v.ProvisionError != "" {
				why = fmt.Sprintf(", and %s failed: %s", v.Name, v.ProvisionError)
			}
		}
		if working >= g.DesiredSize {
			return nil
		}
		progress = fmt.Sprintf("%d of %d VMs run%s", working, g.DesiredSize, why)
		if err := s.c.sleep(ctx, s.c.cfg.PollInterval); err != nil {
			return fail(err)
		}
	}
}

// RefreshInput says how StartRefresh replaces a group's VMs.
type RefreshInput struct {
	// Version is the number of the template version to launch, which the group
	// keeps: LaunchDefault and LaunchLatest are refused.
	Version int `json:"target_template_version"`
	// MinHealthyPercent of the wanted VMs keep working meanwhile; 90 when 0.
	MinHealthyPercent int `json:"min_healthy_percentage,omitempty"`
	// MaxHealthyPercent above 100 launches new VMs before old ones go; 100 when
	// 0. There is never more than the group's MaxSize.
	MaxHealthyPercent int `json:"max_healthy_percentage,omitempty"`
	// SkipMatching leaves VMs alone that have the version already.
	SkipMatching bool `json:"skip_matching"`
}

// Refresh is the replacement of a group's VMs, one after the other.
type Refresh struct {
	ID      string `json:"id"`
	Status  string `json:"status"` // Pending, InProgress, Successful, Failed, Cancelling or Cancelled
	Version int    `json:"target_template_version"`
	Reason  string `json:"reason"`
}

// Running reports whether the refresh is not finished.
func (r *Refresh) Running() bool {
	return r.Status == "Pending" || r.Status == "InProgress" || r.Status == "Cancelling"
}

// StartRefresh begins to replace a group's VMs. It goes on by itself.
func (s *AutoScaling) StartRefresh(ctx context.Context, id string, in RefreshInput) (*Refresh, error) {
	return call[*Refresh](ctx, s.c, http.MethodPost, autoScalingGroup(id)+"/instance-refreshes", in)
}

// Refreshes lists a group's refreshes, the newest first.
func (s *AutoScaling) Refreshes(ctx context.Context, id string) ([]Refresh, error) {
	return call[[]Refresh](ctx, s.c, http.MethodGet, autoScalingGroup(id)+"/instance-refreshes", nil)
}

// CancelRefresh stops a refresh. VMs that were replaced stay replaced.
func (s *AutoScaling) CancelRefresh(ctx context.Context, id, refreshID string) error {
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPost, autoScalingGroup(id)+"/instance-refreshes/"+url.PathEscape(refreshID)+"/cancel", nil)
	return err
}

// CancelRefreshes cancels every running refresh and waits until none runs,
// because a group cannot get another template, or refresh, before.
func (s *AutoScaling) CancelRefreshes(ctx context.Context, id string) error {
	asked := map[string]bool{}
	for {
		rows, err := s.Refreshes(ctx, id)
		if err != nil {
			return err
		}
		running := false
		for _, r := range rows {
			if !r.Running() {
				continue
			}
			running = true
			if !asked[r.ID] && r.Status != "Cancelling" {
				if err := s.CancelRefresh(ctx, id, r.ID); err != nil {
					return err
				}
				asked[r.ID] = true
			}
		}
		if !running {
			return nil
		}
		if err := s.c.sleep(ctx, s.c.cfg.PollInterval); err != nil {
			return waited(ctx, err, "auto scaling group", id, "stop replacing its VMs")
		}
	}
}

// Kinds of scaling policy.
const (
	// TargetTracking adds and removes VMs to keep the metric at the target.
	TargetTracking = "target_tracking"
	// SimpleScaling adds Adjustment when the metric is above the target, or
	// takes it away, when it is negative, below.
	SimpleScaling = "simple_scaling"
)

// Metrics a scaling policy can follow. Each is the average over the group's
// VMs.
const (
	MetricCPU       = "cpu_used_pct"
	MetricMemory    = "ram_used_pct"
	MetricNetIn     = "net_in_bps"
	MetricNetOut    = "net_out_bps"
	MetricDiskRead  = "disk_read_bps"
	MetricDiskWrite = "disk_write_bps"
)

// ScalingPolicyInput is a new policy. Policies cannot be changed.
type ScalingPolicyInput struct {
	Name        string  `json:"name"`
	Type        string  `json:"policy_type"`
	Metric      string  `json:"metric"`
	TargetValue float64 `json:"target_value"`
	Adjustment  int     `json:"adjustment,omitempty"`
	// ScaleInCooldownS and ScaleOutCooldownS are how long to wait after a
	// change of size before removing, or adding, more VMs. The API picks 300
	// and 60 when they are 0.
	ScaleInCooldownS  int `json:"scale_in_cooldown_s,omitempty"`
	ScaleOutCooldownS int `json:"scale_out_cooldown_s,omitempty"`
}

// ScalingPolicy resizes a group by a metric.
type ScalingPolicy struct {
	ID string `json:"id"`
	ScalingPolicyInput
}

// ScheduleInput is a new schedule. Schedules cannot be changed.
type ScheduleInput struct {
	Name string `json:"name"`
	// Cron has the fields minute, hour, day of the month, month and day of the
	// week.
	Cron     string `json:"cron"`
	Timezone string `json:"timezone"` // such as Asia/Kolkata; UTC when empty
	// The sizes that are set are given to the group at that time.
	MinSize     *int `json:"min_size,omitempty"`
	MaxSize     *int `json:"max_size,omitempty"`
	DesiredSize *int `json:"desired_capacity,omitempty"`
}

// Schedule resizes a group at set times.
type Schedule struct {
	ID string `json:"id"`
	ScheduleInput
	LastRunAt *time.Time `json:"last_run_at"`
}

// Policies lists a group's scaling policies.
func (s *AutoScaling) Policies(ctx context.Context, groupID string) ([]ScalingPolicy, error) {
	return call[[]ScalingPolicy](ctx, s.c, http.MethodGet, autoScalingGroup(groupID)+"/policies", nil)
}

// GetPolicy reads one policy. IsNotFound tells whether it, or its whole group,
// is gone.
func (s *AutoScaling) GetPolicy(ctx context.Context, groupID, id string) (*ScalingPolicy, error) {
	rows, err := s.Policies(ctx, groupID)
	return pick(rows, err, "scaling policy", autoScalingGroup(groupID)+"/policies", func(p ScalingPolicy) bool { return p.ID == id })
}

// CreatePolicy adds a policy to a group.
func (s *AutoScaling) CreatePolicy(ctx context.Context, groupID string, in ScalingPolicyInput) (*ScalingPolicy, error) {
	return call[*ScalingPolicy](ctx, s.c, http.MethodPost, autoScalingGroup(groupID)+"/policies", in)
}

// DeletePolicy deletes a policy. The group keeps the size it has.
func (s *AutoScaling) DeletePolicy(ctx context.Context, groupID, id string) error {
	return s.c.remove(ctx, autoScalingGroup(groupID)+"/policies/"+url.PathEscape(id))
}

// Schedules lists a group's schedules.
func (s *AutoScaling) Schedules(ctx context.Context, groupID string) ([]Schedule, error) {
	return call[[]Schedule](ctx, s.c, http.MethodGet, autoScalingGroup(groupID)+"/scheduled-actions", nil)
}

// GetSchedule reads one schedule. IsNotFound tells whether it, or its whole
// group, is gone.
func (s *AutoScaling) GetSchedule(ctx context.Context, groupID, id string) (*Schedule, error) {
	rows, err := s.Schedules(ctx, groupID)
	return pick(rows, err, "schedule", autoScalingGroup(groupID)+"/scheduled-actions", func(p Schedule) bool { return p.ID == id })
}

// CreateSchedule adds a schedule to a group.
func (s *AutoScaling) CreateSchedule(ctx context.Context, groupID string, in ScheduleInput) (*Schedule, error) {
	return call[*Schedule](ctx, s.c, http.MethodPost, autoScalingGroup(groupID)+"/scheduled-actions", in)
}

// DeleteSchedule deletes a schedule. The group keeps the size it has.
func (s *AutoScaling) DeleteSchedule(ctx context.Context, groupID, id string) error {
	return s.c.remove(ctx, autoScalingGroup(groupID)+"/scheduled-actions/"+url.PathEscape(id))
}

// pick finds one row of a listing, for what the API only lists. A missing one
// is an error that IsNotFound knows.
func pick[T any](rows []T, err error, what, path string, match func(T) bool) (*T, error) {
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if match(r) {
			return &r, nil
		}
	}
	return nil, &Error{Status: http.StatusNotFound, Code: "NotFound", Message: what + " not found", Method: http.MethodGet, Path: path}
}
