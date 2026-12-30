package datadacktest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

var (
	functionName = regexp.MustCompile(`^[a-zA-Z0-9-_]{1,64}$`)
	schedules    = regexp.MustCompile(`^(@hourly|@daily|@every \S+|rate\([1-9]\d* (second|minute|hour|day)s?\)|\d+ \d+ \* \* \*)$`)
)

// functions answers the routes under /v1, which have no envelope.
func (s *Server) functions(r *http.Request, body []byte) answer {
	seg := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/"), "/")
	route := r.Method + " " + seg[0]
	if len(seg) > 1 {
		route += "/*"
	}
	if len(seg) > 2 {
		route += "/" + strings.Join(seg[2:], "/")
	}
	rows := func(kind, name string) answer {
		out := []Object{}
		for _, id := range slices.Sorted(maps.Keys(s.objects[kind])) {
			if kind != "functionurl" || s.objects[kind][id]["functionName"] == seg[1] {
				out = append(out, s.objects[kind][id])
			}
		}
		return ok(Object{name: out})
	}
	drop := func(kind, name string) answer {
		if s.objects[kind][seg[1]] == nil {
			return missing(name)
		}
		delete(s.objects[kind], seg[1])
		return answer{status: 204}
	}
	switch route {
	case "GET functions":
		return rows("function", "functions")
	case "GET triggers":
		return rows("functionschedule", "triggers")
	case "DELETE functions/*":
		for id, o := range s.objects["functionurl"] {
			if o["functionName"] == seg[1] {
				delete(s.objects["functionurl"], id)
			}
		}
		return drop("function", "function")
	case "DELETE function-urls/*":
		return drop("functionurl", "function url")
	case "DELETE triggers/*":
		return drop("functionschedule", "trigger")
	case "POST functions/*":
		if seg[1] == "source" {
			return s.deployFunction(body)
		}
	case "GET functions/*", "PATCH functions/*", "GET functions/*/urls":
		o := s.objects["function"][seg[1]]
		if o == nil {
			return missing("function")
		}
		if len(seg) == 3 {
			return rows("functionurl", "functionUrls")
		}
		if r.Method == "PATCH" {
			if a := s.configureFunction(o, body); a != nil {
				return *a
			}
		}
		return ok(o)
	case "POST function-urls":
		var in struct{ FunctionName, AuthType string }
		if a := s.decode(body, &in); a != nil {
			return *a
		}
		if s.objects["function"][in.FunctionName] == nil {
			return missing("function")
		}
		if in.AuthType != "NONE" && in.AuthType != "AWS_IAM" {
			return bad("invalid request: authType must be NONE or AWS_IAM")
		}
		domain := strings.ToLower(in.FunctionName) + ".fn.example.com"
		for n := 2; s.objects["functionurl"][domain] != nil; n++ {
			domain = fmt.Sprintf("%s-%d.fn.example.com", strings.ToLower(in.FunctionName), n)
		}
		s.put("functionurl", Object{"id": domain, "domain": domain, "functionName": in.FunctionName, "authType": in.AuthType, "disabled": false, "generated": true})
		return created(s.objects["functionurl"][domain])
	case "POST triggers":
		var in struct {
			FunctionName, Name, Type, State, Schedule string
			MaxAttempts                               int
			Payload                                   map[string]string
		}
		if a := s.decode(body, &in); a != nil {
			return *a
		}
		if !schedules.MatchString(strings.ToLower(in.Schedule)) || in.Type != "cron" && in.Type != "rate" {
			return bad("invalid request: unsupported schedule %q", in.Schedule)
		}
		if s.objects["function"][in.FunctionName] == nil {
			return missing("function")
		}
		if in.State == "" {
			in.State = "active"
		}
		if in.MaxAttempts == 0 {
			in.MaxAttempts = 3
		}
		id := s.put("functionschedule", Object{"functionName": in.FunctionName, "name": in.Name, "type": in.Type, "state": in.State,
			"schedule": in.Schedule, "maxAttempts": in.MaxAttempts, "payload": in.Payload, "nextFireAt": "2027-01-01T00:00:00Z"})
		return created(s.objects["functionschedule"][id])
	}
	return answer{status: 404, message: "404 page not found"}
}

// deployFunction makes or replaces a function. As on the server, what the
// request does not name is forgotten.
func (s *Server) deployFunction(body []byte) answer {
	var in struct {
		Name, Runtime, Handler, Architecture, ResourceGroupID string
		MemorySize, Timeout                                   int
		Env, Labels                                           map[string]string
		Layers                                                []Object
		Files                                                 []struct{ Path, Content string }
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	switch {
	case !functionName.MatchString(in.Name) || strings.HasPrefix(in.Name, "app-"):
		return bad("invalid request: function name must match %s", functionName)
	case in.Runtime == "" || in.Handler == "":
		return bad("invalid request: runtime and handler are required for zip package")
	case len(in.Files) == 0:
		return bad("at least one source file is required")
	}
	code, _ := json.Marshal(in.Files)
	o := Object{"id": in.Name, "name": in.Name, "description": "", "functionArn": "arn:aws:lambda:ap-south-1:" + AccountID + ":function:" + in.Name,
		"runtime": in.Runtime, "handler": in.Handler, "packageType": "zip", "architecture": "x86_64", "memorySize": in.MemorySize, "timeout": in.Timeout,
		"ephemeralStorageMb": 512, "reservedConcurrency": 0, "env": in.Env, "labels": in.Labels, "layers": in.Layers,
		"codeArtifact": Object{"sha256": fmt.Sprintf("%x", sha256.Sum256(code))}}
	s.put("function", o)
	return created(o)
}

func (s *Server) configureFunction(o Object, body []byte) *answer {
	var in map[string]any
	if a := s.decode(body, &in); a != nil {
		return a
	}
	limits := map[string][2]float64{"memorySize": {128, 10240}, "timeout": {1, 900}, "ephemeralStorageMb": {512, 10240}, "reservedConcurrency": {0, 1000},
		"provisionedConcurrency": {0, 1000}, "maxRetryAttempts": {0, 2}, "maxEventAgeSeconds": {0, 21600}}
	for field, v := range in {
		if limit, number := limits[field]; number && (v.(float64) < limit[0] || v.(float64) > limit[1]) {
			a := bad("invalid request: %s must be between %v and %v", field, limit[0], limit[1])
			return &a
		} else if !number && !slices.Contains([]string{"description", "handler", "env", "labels", "layers"}, field) {
			s.t.Errorf("the API does not take %s", field)
		}
	}
	maps.Copy(o, in)
	return nil
}
