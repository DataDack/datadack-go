package datadacktest

import (
	"cmp"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

func (s *Server) snapshots(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "compute/snapshots"
	switch {
	case len(seg) > 2 && seg[2] == "schedules":
		return s.snapshotSchedules(r, seg, is, body)
	case is("GET", all+"/instances/*/schedule"):
		if rows := s.rows("vmschedule", "instance_id", seg[3]); len(rows) > 0 {
			return do(ok(Object{"attachment": rows[0], "schedule": s.objects["snapschedule"][rows[0]["schedule_id"].(string)]}))
		}
		return do(ok(nil))
	case is("DELETE", all+"/instances/*/schedule"):
		rows := s.rows("vmschedule", "instance_id", seg[3])
		if len(rows) == 0 {
			return do(answer{status: 404, message: "the instance has no snapshot schedule"})
		}
		delete(s.objects["vmschedule"], rows[0]["id"].(string))
		return do(ok(nil))
	case is("GET", all):
		return do(s.list(r, "snapshot"))
	case is("POST", all):
		return s.createSnapshot(body)
	}
	o := s.objects["snapshot"][seg[2]]
	if a := gone(o, "snapshot"); a != nil {
		return a
	}
	switch {
	case is("GET", all+"/*"):
		return do(s.readSnapshot(o))
	case is("PUT", all+"/*"):
		var in struct {
			Name        string  `json:"name"`
			Description *string `json:"description"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		o["name"] = cmp.Or(in.Name, o["name"].(string))
		set(o, "description", in.Description)
		return do(ok(public(o)))
	case is("DELETE", all+"/*"):
		if s.snapshotBusy(o["instance_id"]) {
			return do(conflict(snapshotBusy))
		}
		o["status"], o["left"] = "deleting", s.looks
		return do(ok(public(o)))
	}
	return nil
}

const snapshotBusy = "another snapshot operation is in progress on this instance; try again when it finishes"

func (s *Server) snapshotBusy(vm any) bool {
	busy := false
	for _, o := range s.rows("snapshot", "instance_id", vm) {
		if o["status"] == "creating" || o["status"] == "deleting" {
			s.readSnapshot(o) // time passes for the one that waits, too
			busy = true
		}
	}
	return busy
}

func (s *Server) readSnapshot(o Object) answer {
	if left, _ := o["left"].(int); left > 0 {
		o["left"] = left - 1
		return ok(public(o))
	}
	switch o["status"] {
	case "creating":
		o["status"] = "available"
		if why, _ := o["fails"].(string); why != "" {
			o["status"], o["status_detail"] = "error", why
		}
	case "deleting":
		delete(s.objects["snapshot"], o["id"].(string))
		return missing("snapshot")
	}
	return ok(public(o))
}

func (s *Server) createSnapshot(body []byte) *answer {
	do := func(a answer) *answer { return &a }
	var in struct {
		VMID        string `json:"instance_id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	vm := s.objects["vm"][in.VMID]
	if a := gone(vm, "instance"); a != nil {
		return a
	}
	switch {
	case len(in.Name) < 2 || len(in.Name) > 100:
		return do(bad("validation failed"))
	case vm["status"] != "running" && vm["status"] != "stopped":
		return do(conflict("snapshots can be taken only of a running or stopped instance"))
	case s.snapshotBusy(in.VMID):
		return do(conflict(snapshotBusy))
	case len(s.rows("snapshot", "instance_id", in.VMID)) >= 10:
		return do(conflict("this instance already has the maximum number of snapshots; delete one first"))
	}
	size := 0
	for _, d := range s.rows("disk", "instance_id", in.VMID) {
		size += d["size_gb"].(int)
	}
	id := s.put("snapshot", Object{"name": in.Name, "description": in.Description, "instance_id": in.VMID, "region": vm["region"], "zone": vm["zone"],
		"size_gb": size, "kind": "manual", "schedule_id": nil, "status": "creating", "status_detail": "", "created_at": "2026-12-30T10:00:00Z", "left": s.looks, "fails": s.fails})
	return do(answer{status: 202, data: public(s.objects["snapshot"][id])})
}

func (s *Server) snapshotSchedules(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "compute/snapshots/schedules"
	switch {
	case is("GET", all):
		return do(s.list(r, "snapschedule"))
	case is("POST", all):
		o := Object{"description": "", "interval_hours": 0, "time_of_day": "", "days_of_week": "", "timezone": "", "retention_count": 0, "retention_days": 0, "status": "active"}
		if a := s.saveSchedule(o, body); a != nil {
			return a
		}
		s.put("snapschedule", o)
		return do(created(maps.Clone(o)))
	}
	id := seg[3]
	o := s.objects["snapschedule"][id]
	if a := gone(o, "snapshot schedule"); a != nil {
		return a
	}
	used := s.rows("vmschedule", "schedule_id", id)
	switch {
	case is("GET", all+"/*"):
		o = maps.Clone(o)
		o["instance_count"] = len(used)
		return do(ok(o))
	case is("PUT", all+"/*"):
		draft := maps.Clone(o)
		if a := s.saveSchedule(draft, body); a != nil {
			return a
		}
		maps.Copy(o, draft)
		return do(ok(draft))
	case is("DELETE", all+"/*"):
		if len(used) > 0 {
			return do(conflict("detach this schedule from its instances before deleting it"))
		}
		delete(s.objects["snapschedule"], id)
		return do(ok(nil))
	case is("POST", all+"/*/instances"):
		var in struct {
			VMID string `json:"instance_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if a := gone(s.objects["vm"][in.VMID], "instance"); a != nil {
			return a
		}
		if len(s.rows("vmschedule", "instance_id", in.VMID)) > 0 {
			return do(conflict("the instance already has a snapshot schedule; detach it first"))
		}
		n := s.put("vmschedule", Object{"instance_id": in.VMID, "schedule_id": id})
		return do(created(s.objects["vmschedule"][n]))
	}
	return nil
}

var timeOfDay = regexp.MustCompile(`^([01]?[0-9]|2[0-3]):[0-5][0-9]$`)

// saveSchedule changes what is in the body, then checks the whole and empties
// what its frequency does not use.
func (s *Server) saveSchedule(o Object, body []byte) *answer {
	refuse := func(why string) *answer { a := bad("%s", why); return &a }
	var in struct {
		Name           string   `json:"name"`
		Description    *string  `json:"description"`
		Frequency      string   `json:"frequency"`
		IntervalHours  *int     `json:"interval_hours"`
		TimeOfDay      *string  `json:"time_of_day"`
		DaysOfWeek     []string `json:"days_of_week"`
		Timezone       string   `json:"timezone"`
		RetentionCount *int     `json:"retention_count"`
		RetentionDays  *int     `json:"retention_days"`
		Status         string   `json:"status"`
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	if in.IntervalHours != nil && *in.IntervalHours == 0 {
		return refuse("validation failed")
	}
	for field, v := range map[string]string{"name": in.Name, "frequency": in.Frequency, "timezone": in.Timezone, "status": in.Status} {
		if v != "" {
			o[field] = v
		}
	}
	set(o, "description", in.Description)
	set(o, "interval_hours", in.IntervalHours)
	set(o, "time_of_day", in.TimeOfDay)
	set(o, "retention_count", in.RetentionCount)
	set(o, "retention_days", in.RetentionDays)
	if in.DaysOfWeek != nil {
		var days []string
		for _, d := range []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"} {
			if slices.Contains(in.DaysOfWeek, d) {
				days = append(days, d)
			}
		}
		o["days_of_week"] = strings.Join(days, ",")
	}
	o["timezone"] = cmp.Or(o["timezone"].(string), "Asia/Kolkata")
	switch o["frequency"] {
	case "hourly":
		if !slices.Contains([]int{1, 2, 3, 4, 6, 8, 12, 24}, o["interval_hours"].(int)) {
			return refuse("interval_hours must be one of 1, 2, 3, 4, 6, 8, 12 or 24")
		}
		o["time_of_day"], o["days_of_week"] = "", ""
	case "daily", "weekly":
		if !timeOfDay.MatchString(o["time_of_day"].(string)) {
			return refuse("time_of_day must be HH:MM in 24-hour time")
		}
		o["interval_hours"] = 0
		if o["frequency"] == "daily" {
			o["days_of_week"] = ""
		} else if o["days_of_week"] == "" {
			return refuse("days_of_week must name at least one day (mon, tue, wed, thu, fri, sat, sun)")
		}
	default:
		return refuse("frequency must be hourly, daily or weekly")
	}
	if o["retention_count"] == 0 && o["retention_days"] == 0 {
		return refuse("set retention_count, retention_days or both")
	}
	return nil
}
