package datadacktest

import (
	"maps"
	"net/http"
	"slices"
)

func (s *Server) alerts(_ *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	if len(seg) < 3 || seg[0] != "monitoring" || seg[1] != "alerts" {
		return nil
	}
	// Both lists come whole.
	all := func(kind string) *answer {
		rows := []Object{}
		for _, id := range slices.Sorted(maps.Keys(s.objects[kind])) {
			rows = append(rows, public(s.objects[kind][id]))
		}
		return do(ok(rows))
	}
	missing := func(what, id string) *answer {
		return do(answer{status: 404, message: "not found: " + what + " " + id})
	}
	const alarms, channels = "monitoring/alerts/alarms", "monitoring/alerts/channels"
	switch {
	case is("GET", alarms):
		return all("alarm")
	case is("POST", alarms):
		o := Object{"enabled": true, "state": "INSUFFICIENT_DATA", "state_reason": "alarm created; awaiting evaluation"}
		if a := s.saveAlarm(o, body); a != nil {
			return a
		}
		s.put("alarm", o)
		return do(created(public(o)))
	case is("GET", channels):
		return all("channel")
	case is("POST", channels):
		o := Object{"enabled": true, "min_severity": "warning", "last_delivery_status": "sent"}
		if a := s.saveChannel(o, body); a != nil {
			return a
		}
		if s.fails != "" {
			o["last_delivery_status"] = "failed: " + s.fails
		}
		s.put("channel", o)
		return do(created(Object{"channel": public(o), "test": Object{"delivered": s.fails == ""}}))
	}
	if len(seg) < 4 {
		return nil
	}
	id := seg[3]
	if seg[2] == "channels" {
		o := s.objects["channel"][id]
		switch {
		case o == nil:
			return missing("channel", id)
		case is("PUT", channels+"/*"):
			if a := s.saveChannel(o, body); a != nil {
				return a
			}
			return do(ok(public(o)))
		case is("DELETE", channels+"/*"):
			delete(s.objects["channel"], id)
			for _, al := range s.objects["alarm"] {
				al["channels"] = slices.DeleteFunc(al["channels"].([]Object), func(c Object) bool { return c["channel_id"] == id })
			}
			return do(ok(nil))
		}
		return nil
	}
	o := s.objects["alarm"][id]
	switch {
	case o == nil:
		return missing("alarm", id)
	case is("GET", alarms+"/*"):
		return do(ok(public(o)))
	case is("PUT", alarms+"/*"):
		draft := maps.Clone(o)
		if a := s.saveAlarm(draft, body); a != nil {
			return a
		}
		maps.Copy(o, draft)
		o["state"] = "INSUFFICIENT_DATA"
		return do(ok(public(o)))
	case is("PUT", alarms+"/*/enable"), is("PUT", alarms+"/*/disable"):
		o["enabled"] = seg[4] == "enable"
		return do(ok(nil))
	case is("DELETE", alarms+"/*"):
		delete(s.objects["alarm"], id)
		return do(ok(nil))
	}
	return nil
}

func (s *Server) saveAlarm(o Object, body []byte) *answer {
	refuse := func(why string) *answer { a := bad("invalid request: %s", why); return &a }
	var in struct {
		Name        string            `json:"name"`
		Description string            `json:"description"`
		Namespace   string            `json:"metric_namespace"`
		Metric      string            `json:"metric_name"`
		Dimensions  map[string]string `json:"dimensions"`
		Statistic   string            `json:"statistic"`
		Period      int               `json:"period_seconds"`
		Evaluation  int               `json:"evaluation_periods"`
		Datapoints  int               `json:"datapoints_to_alarm"`
		Comparison  string            `json:"comparison_operator"`
		Threshold   float64           `json:"threshold"`
		MissingData string            `json:"treat_missing_data"`
		Severity    string            `json:"severity"`
		Channels    []struct {
			ID string   `json:"channel_id"`
			On []string `json:"on_transitions"`
		} `json:"channels"`
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	switch {
	case in.Name == "" || in.Namespace == "" || in.Metric == "":
		return refuse("metric_namespace and metric_name are required")
	case in.Period < 60 || in.Period%60 != 0:
		return refuse("period_seconds must be a multiple of 60 (standard alarms)")
	case in.Datapoints < 1 || in.Datapoints > in.Evaluation:
		return refuse("datapoints_to_alarm must be between 1 and evaluation_periods")
	}
	if other := s.find("alarm", Object{"name": in.Name}); other != "" && other != o["id"] {
		return refuse("an alarm named \"" + in.Name + "\" already exists")
	}
	bound := []Object{}
	for _, c := range in.Channels {
		if s.objects["channel"][c.ID] == nil {
			return refuse("channel " + c.ID + " does not exist")
		}
		var on []string
		for _, state := range []string{"ALARM", "OK", "INSUFFICIENT_DATA"} {
			if slices.Contains(c.On, state) {
				on = append(on, state)
			}
		}
		if on == nil {
			on = []string{"ALARM", "OK"}
		}
		bound = append(bound, Object{"channel_id": c.ID, "on_transitions": on})
	}
	if in.Dimensions == nil {
		in.Dimensions = map[string]string{}
	}
	maps.Copy(o, Object{"name": in.Name, "description": in.Description, "metric_namespace": in.Namespace, "metric_name": in.Metric, "dimensions": in.Dimensions,
		"statistic": in.Statistic, "period_seconds": in.Period, "evaluation_periods": in.Evaluation, "datapoints_to_alarm": in.Datapoints,
		"comparison_operator": in.Comparison, "threshold": in.Threshold, "treat_missing_data": in.MissingData, "severity": in.Severity, "channels": bound})
	return nil
}

func (s *Server) saveChannel(o Object, body []byte) *answer {
	refuse := func(why string) *answer { a := bad("invalid request: %s", why); return &a }
	var in struct {
		Name        string `json:"name"`
		Type        string `json:"type"`
		MinSeverity string `json:"min_severity"`
		Enabled     *bool  `json:"enabled"`
		Discord     Object `json:"discord"`
		Webhook     Object `json:"webhook"`
		Jira        Object `json:"jira"`
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	if in.Type != "" {
		o["type"] = in.Type
	}
	targets := map[string]Object{"discord": in.Discord, "webhook": in.Webhook, "jira": in.Jira}
	target := targets[o["type"].(string)]
	if target == nil && (o["id"] == nil || in.Discord != nil || in.Webhook != nil || in.Jira != nil) {
		return refuse(o["type"].(string) + " config is required")
	}
	if other := s.find("channel", Object{"name": in.Name}); other != "" && other != o["id"] {
		return refuse("a channel named \"" + in.Name + "\" already exists")
	}
	if target != nil {
		o["config"], o["config_summary"] = target, o["type"].(string)+" ••••"
	}
	if in.Name != "" {
		o["name"] = in.Name
	}
	if in.MinSeverity != "" {
		o["min_severity"] = in.MinSeverity
	}
	set(o, "enabled", in.Enabled)
	return nil
}
