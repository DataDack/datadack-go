package datadack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

const (
	snapshotPath = "/api/v1/compute/snapshots"
	schedulePath = snapshotPath + "/schedules"
)

// How often a SnapshotSchedule runs.
const (
	Hourly = "hourly"
	Daily  = "daily"
	Weekly = "weekly"
)

// States of a SnapshotSchedule.
const (
	ScheduleActive = "active"
	SchedulePaused = "paused"
)

// Snapshot is a copy of all disks of a VM as they were at one moment. It is
// deleted together with the VM.
type Snapshot struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	VMID        string `json:"instance_id"`
	Region      string `json:"region"`
	Zone        string `json:"zone"`
	// SizeGB is the size of the disks, which is what is billed.
	SizeGB int `json:"size_gb"`
	// Kind is "manual", or "scheduled" when the schedule ScheduleID took it.
	Kind       string `json:"kind"`
	ScheduleID string `json:"schedule_id"`
	Status     string `json:"status"`
	// StatusDetail says why Status is error, or why the last delete failed.
	StatusDetail string `json:"status_detail"`
	CreatedAt    string `json:"created_at"`
}

// SnapshotCreate is a new snapshot. It is billed for every hour it exists.
type SnapshotCreate struct {
	VMID        string `json:"instance_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SnapshotUpdate changes the fields that are set.
type SnapshotUpdate struct {
	Name        string  `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

// SnapshotFilter narrows a list. An empty field does not.
type SnapshotFilter struct{ VMID, ScheduleID string }

// SnapshotSchedule takes snapshots of VMs at fixed times and deletes its old
// ones.
type SnapshotSchedule struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Frequency   string `json:"frequency"`
	// IntervalHours is the distance between two runs of an Hourly schedule.
	IntervalHours int `json:"interval_hours"`
	// TimeOfDay is when a Daily or Weekly schedule runs, such as "03:30".
	TimeOfDay string `json:"time_of_day"`
	// DaysOfWeek are the days of a Weekly schedule, such as "mon,thu". See Days.
	DaysOfWeek string `json:"days_of_week"`
	Timezone   string `json:"timezone"`
	// RetentionCount and RetentionDays are how many snapshots of a VM it keeps
	// and for how long. 0 is no limit.
	RetentionCount int    `json:"retention_count"`
	RetentionDays  int    `json:"retention_days"`
	Status         string `json:"status"`
	VMCount        int    `json:"instance_count"`
}

// Days are the days of a Weekly schedule.
func (v *SnapshotSchedule) Days() []string {
	return strings.FieldsFunc(v.DaysOfWeek, func(r rune) bool { return r == ',' })
}

// SnapshotScheduleInput is a whole schedule. The fields that its Frequency does
// not use must be empty, and one of the retentions must be set.
type SnapshotScheduleInput struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Frequency      string   `json:"frequency"`
	IntervalHours  int      `json:"interval_hours,omitempty"`
	TimeOfDay      string   `json:"time_of_day,omitempty"`
	DaysOfWeek     []string `json:"days_of_week,omitempty"`
	Timezone       string   `json:"timezone,omitempty"`
	RetentionCount int      `json:"retention_count"`
	RetentionDays  int      `json:"retention_days"`
}

// Snapshots manages snapshots of VMs and the schedules that take them.
type Snapshots struct{ c *Client }

func (v *Snapshot) state() state { return state{v.Status, v.StatusDetail} }

func snapshot(id string) string         { return snapshotPath + "/" + url.PathEscape(id) }
func snapshotSchedule(id string) string { return schedulePath + "/" + url.PathEscape(id) }

// whenFree repeats a request that is refused while another snapshot of the
// same VM is being taken or deleted.
func (s *Snapshots) whenFree(ctx context.Context, request func() error) error {
	for {
		err := request()
		var e *Error
		if !errors.As(err, &e) || e.Status != http.StatusConflict || !strings.Contains(e.Message, "another snapshot operation is in progress") {
			return err
		}
		if s.c.sleep(ctx, s.c.cfg.PollInterval) != nil {
			return err
		}
	}
}

// Get reads one snapshot.
func (s *Snapshots) Get(ctx context.Context, id string) (*Snapshot, error) {
	return call[*Snapshot](ctx, s.c, http.MethodGet, snapshot(id), nil)
}

// List reads the snapshots that fit the filter.
func (s *Snapshots) List(ctx context.Context, f SnapshotFilter) ([]Snapshot, error) {
	q := ofVM(f.VMID)
	if f.ScheduleID != "" {
		q.Set("schedule_id", f.ScheduleID)
	}
	return list[Snapshot](ctx, s.c, snapshotPath, q)
}

// Create asks for a snapshot of a VM that runs or is stopped. A VM can have 10,
// and one is taken at a time: Create waits for its turn, until ctx ends. The
// snapshot can be used once WaitAvailable returns.
func (s *Snapshots) Create(ctx context.Context, in SnapshotCreate) (v *Snapshot, err error) {
	err = s.whenFree(ctx, func() error {
		v, err = call[*Snapshot](ctx, s.c, http.MethodPost, snapshotPath, in)
		return err
	})
	return v, err
}

// Update changes a snapshot's name or description.
func (s *Snapshots) Update(ctx context.Context, id string, in SnapshotUpdate) (*Snapshot, error) {
	return call[*Snapshot](ctx, s.c, http.MethodPut, snapshot(id), in)
}

// Delete starts to delete a snapshot, once no other of the same VM is being
// taken or deleted. WaitGone waits for the end.
func (s *Snapshots) Delete(ctx context.Context, id string) error {
	return s.whenFree(ctx, func() error { return s.c.remove(ctx, snapshot(id)) })
}

// WaitAvailable waits until a new snapshot is taken, or ctx ends.
func (s *Snapshots) WaitAvailable(ctx context.Context, id string) (*Snapshot, error) {
	return waitFor(ctx, s.c, "snapshot", id, StatusAvailable, []string{"creating"}, s.Get, (*Snapshot).state)
}

// WaitGone waits until a deleted snapshot is gone, or ctx ends.
func (s *Snapshots) WaitGone(ctx context.Context, id string) error {
	return waitGone(ctx, s.c, "snapshot", id, s.Get, (*Snapshot).state)
}

// GetSchedule reads one schedule.
func (s *Snapshots) GetSchedule(ctx context.Context, id string) (*SnapshotSchedule, error) {
	return call[*SnapshotSchedule](ctx, s.c, http.MethodGet, snapshotSchedule(id), nil)
}

// Schedules reads all schedules of the account.
func (s *Snapshots) Schedules(ctx context.Context) ([]SnapshotSchedule, error) {
	return list[SnapshotSchedule](ctx, s.c, schedulePath, url.Values{})
}

// CreateSchedule makes a schedule that is active.
func (s *Snapshots) CreateSchedule(ctx context.Context, in SnapshotScheduleInput) (*SnapshotSchedule, error) {
	return call[*SnapshotSchedule](ctx, s.c, http.MethodPost, schedulePath, in)
}

// UpdateSchedule changes a schedule, and moves its VMs to the new times.
func (s *Snapshots) UpdateSchedule(ctx context.Context, id string, in SnapshotScheduleInput) (*SnapshotSchedule, error) {
	return call[*SnapshotSchedule](ctx, s.c, http.MethodPut, snapshotSchedule(id), in)
}

// SetScheduleStatus pauses a schedule or makes it active again. Runs that were
// missed are not made up for.
func (s *Snapshots) SetScheduleStatus(ctx context.Context, id, status string) (*SnapshotSchedule, error) {
	return call[*SnapshotSchedule](ctx, s.c, http.MethodPut, snapshotSchedule(id), map[string]string{"status": status})
}

// DeleteSchedule deletes a schedule that no VM uses. Its snapshots stay.
func (s *Snapshots) DeleteSchedule(ctx context.Context, id string) error {
	return s.c.remove(ctx, snapshotSchedule(id))
}

// ScheduleOf reads the id of a VM's schedule. It is "" when the VM has none or
// does not exist.
func (s *Snapshots) ScheduleOf(ctx context.Context, vmID string) (string, error) {
	raw, err := call[json.RawMessage](ctx, s.c, http.MethodGet, scheduleOf(vmID), nil)
	if err != nil || raw == nil { // no schedule is an empty answer
		return "", err
	}
	var v struct {
		Schedule SnapshotSchedule `json:"schedule"`
	}
	err = json.Unmarshal(raw, &v)
	return v.Schedule.ID, err
}

func scheduleOf(vmID string) string {
	return snapshotPath + "/instances/" + url.PathEscape(vmID) + "/schedule"
}

// AttachSchedule gives a VM its schedule. A VM can have one.
//
// The API takes no retry key here, so when a repeated request is refused, the
// VM says whether the first one worked.
func (s *Snapshots) AttachSchedule(ctx context.Context, id, vmID string) error {
	had, err := s.ScheduleOf(ctx, vmID)
	if err != nil {
		return err
	}
	_, err = call[struct{}](ctx, s.c, http.MethodPost, snapshotSchedule(id)+"/instances", map[string]string{"instance_id": vmID})
	if IsConflict(err) && had == "" {
		if now, readErr := s.ScheduleOf(ctx, vmID); readErr == nil && now == id {
			return nil
		}
	}
	return err
}

// DetachSchedule takes a VM off its schedule. The snapshots stay.
func (s *Snapshots) DetachSchedule(ctx context.Context, vmID string) error {
	return s.c.remove(ctx, scheduleOf(vmID))
}
