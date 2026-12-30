package datadack_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

func TestSnapshots(t *testing.T) {
	s, c, ctx := connect(t)
	vm := s.Put("vm", datadacktest.Object{"name": "web", "status": "running", "region": "ap-south-3", "zone": "ap-south-3a"})
	s.Put("disk", datadacktest.Object{"name": "boot", "size_gb": 30, "instance_id": vm})
	first := must[*datadack.Snapshot](t)(c.Snapshots.Create(ctx, datadack.SnapshotCreate{VMID: vm, Name: "before"}))
	// The second one waits for the first.
	second := must[*datadack.Snapshot](t)(c.Snapshots.Create(ctx, datadack.SnapshotCreate{VMID: vm, Name: "after"}))
	if v := must[*datadack.Snapshot](t)(c.Snapshots.WaitAvailable(ctx, second.ID)); v.SizeGB != 30 || v.Kind != "manual" {
		t.Errorf("got %+v", v)
	}
	text := "Before the upgrade"
	if v := must[*datadack.Snapshot](t)(c.Snapshots.Update(ctx, first.ID, datadack.SnapshotUpdate{Description: &text})); v.Description != text || v.Name != "before" {
		t.Errorf("got %+v", v)
	}
	for _, id := range []string{first.ID, second.ID} {
		if err := c.Snapshots.Delete(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Snapshots.WaitGone(ctx, second.ID); err != nil {
		t.Error(err)
	}
	s.FailProvisioning("the snapshot could not be taken on the host")
	v := must[*datadack.Snapshot](t)(c.Snapshots.Create(ctx, datadack.SnapshotCreate{VMID: vm, Name: "broken"}))
	var state *datadack.StateError
	if _, err := c.Snapshots.WaitAvailable(ctx, v.ID); !errors.As(err, &state) || state.Status != "error" || !strings.Contains(state.Reason, "on the host") {
		t.Errorf("got %v", err)
	}
}

func TestSnapshotSchedules(t *testing.T) {
	s, c, ctx := connect(t)
	in := datadack.SnapshotScheduleInput{Name: "nightly", Frequency: datadack.Weekly, TimeOfDay: "03:30", DaysOfWeek: []string{"thu", "mon"}, RetentionCount: 7}
	v := must[*datadack.SnapshotSchedule](t)(c.Snapshots.CreateSchedule(ctx, in))
	if !slices.Equal(v.Days(), []string{"mon", "thu"}) || v.Timezone != "Asia/Kolkata" || v.Status != datadack.ScheduleActive {
		t.Errorf("got %+v", v)
	}
	in = datadack.SnapshotScheduleInput{Name: "often", Frequency: datadack.Hourly, IntervalHours: 6, RetentionDays: 3}
	v = must[*datadack.SnapshotSchedule](t)(c.Snapshots.UpdateSchedule(ctx, v.ID, in))
	if v.IntervalHours != 6 || v.TimeOfDay != "" || len(v.Days()) != 0 || v.RetentionCount != 0 || v.RetentionDays != 3 {
		t.Errorf("got %+v", v)
	}
	if v = must[*datadack.SnapshotSchedule](t)(c.Snapshots.SetScheduleStatus(ctx, v.ID, datadack.SchedulePaused)); v.Status != "paused" || v.Name != "often" {
		t.Errorf("got %+v", v)
	}

	vm := s.Put("vm", datadacktest.Object{"name": "web", "status": "running"})
	if id := must[string](t)(c.Snapshots.ScheduleOf(ctx, vm)); id != "" {
		t.Errorf("the VM has the schedule %s", id)
	}
	// A lost answer: the repeated request is refused, although it worked.
	s.Inject(datadacktest.Fault{Method: "POST", Path: "/api/v1/compute/snapshots/schedules/" + v.ID + "/instances", Lose: true})
	if err := c.Snapshots.AttachSchedule(ctx, v.ID, vm); err != nil {
		t.Error(err)
	}
	if err := c.Snapshots.AttachSchedule(ctx, v.ID, vm); !datadack.IsConflict(err) {
		t.Errorf("a second schedule gave %v", err)
	}
	if err := c.Snapshots.DeleteSchedule(ctx, v.ID); !datadack.IsConflict(err) {
		t.Errorf("deleting a used schedule gave %v", err)
	}
	s.Put("snapshot", datadacktest.Object{"name": "auto", "instance_id": vm, "schedule_id": v.ID})
	s.Put("snapshot", datadacktest.Object{"name": "mine", "instance_id": vm})
	if rows := must[[]datadack.Snapshot](t)(c.Snapshots.List(ctx, datadack.SnapshotFilter{VMID: vm, ScheduleID: v.ID})); len(rows) != 1 || rows[0].Name != "auto" {
		t.Errorf("got %+v", rows)
	}
	if rows := must[[]datadack.SnapshotSchedule](t)(c.Snapshots.Schedules(ctx)); len(rows) != 1 {
		t.Errorf("got %+v", rows)
	}
	for range 2 {
		if err := c.Snapshots.DetachSchedule(ctx, vm); err != nil {
			t.Error(err)
		}
	}
	if err := c.Snapshots.DeleteSchedule(ctx, v.ID); err != nil {
		t.Error(err)
	}
}

func TestDomains(t *testing.T) {
	s, c, ctx := connect(t)
	v := must[*datadack.Domain](t)(c.Domains.Create(ctx, "example.com"))
	if v.Status != datadack.StatusPending || v.Verification.Type != "TXT" || v.Verification.Name == "" || v.Routing.CNAMETarget == "" {
		t.Errorf("got %+v", v)
	}
	s.Inject(datadacktest.Fault{Method: "POST", Path: "/api/v1/domains/registrar/example.com/verify", Status: 429, Message: "this domain was just checked"})
	if v = must[*datadack.Domain](t)(c.Domains.WaitVerified(ctx, "example.com")); v.Status != datadack.StatusVerified {
		t.Errorf("got %+v", v)
	}
	s.FailProvisioning("no TXT record at _dd-challenge.example.org")
	must[*datadack.Domain](t)(c.Domains.Create(ctx, "example.org"))
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	var state *datadack.StateError
	if _, err := c.Domains.WaitVerified(short, "example.org"); !errors.As(err, &state) || !strings.Contains(state.Reason, "no TXT record") {
		t.Errorf("got %v", err)
	}
	if rows := must[[]datadack.Domain](t)(c.Domains.List(ctx)); len(rows) != 2 {
		t.Errorf("got %+v", rows)
	}
	if err := c.Domains.Delete(ctx, "example.org"); err != nil {
		t.Error(err)
	}
	if _, err := c.Domains.Get(ctx, "example.org"); !datadack.IsNotFound(err) {
		t.Errorf("got %v", err)
	}
}
