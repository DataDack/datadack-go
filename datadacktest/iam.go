package datadacktest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const inAccount = "IAM resource not found in active account"

// principal looks for a user, group or role.
func (s *Server) principal(kind string, id any) *answer {
	text, _ := id.(string)
	if o := s.objects[map[string]string{"user": "user", "group": "iamgroup", "role": "role"}[kind]][text]; o != nil {
		return nil
	}
	return &answer{status: 404, message: inAccount}
}

func (s *Server) iam(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	if seg[0] != "auth" || len(seg) < 2 {
		return nil
	}
	switch {
	case is("GET", "auth/users"):
		return do(s.list(r, "user"))
	case seg[1] == "keys":
		return s.accessKeys(r, seg, is, body)
	case seg[1] == "policies":
		return s.simple(r, seg[2:], body, "iampolicy", "policy")
	case seg[1] == "roles":
		return s.simple(r, seg[2:], body, "role", "role")
	case len(seg) < 3 || seg[1] != "iam":
		return nil
	case seg[2] == "groups" && len(seg) < 5:
		return s.simple(r, seg[3:], body, "iamgroup", "group")

	case is("GET", "auth/iam/groups/*/members"):
		if a := gone(s.objects["iamgroup"][seg[3]], "group"); a != nil {
			return a
		}
		return do(ok(s.rows("groupuser", "group_id", seg[3])))
	case is("POST", "auth/iam/groups/*/members"):
		var in struct {
			UserID string `json:"user_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if a := gone(s.objects["iamgroup"][seg[3]], "group"); a != nil {
			return a
		}
		if a := s.principal("user", in.UserID); a != nil {
			return a
		}
		return s.link("groupuser", Object{"group_id": seg[3], "user_id": in.UserID}, "user already a member of this group")
	case is("DELETE", "auth/iam/groups/*/members/*"):
		return s.unlink("groupuser", Object{"group_id": seg[3], "user_id": seg[5]}, "user is not a member of this group")

	case is("GET", "auth/iam/users/*/roles"):
		if a := s.principal("user", seg[3]); a != nil {
			return a
		}
		return do(ok(s.rows("userrole", "user_id", seg[3])))
	case is("POST", "auth/iam/roles/assign"):
		var in struct {
			UserID string `json:"user_id"`
			RoleID string `json:"role_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if a := cmp.Or(s.principal("user", in.UserID), s.principal("role", in.RoleID)); a != nil {
			return a
		}
		return s.link("userrole", Object{"user_id": in.UserID, "role_id": in.RoleID}, "role already assigned to user")
	case is("DELETE", "auth/iam/users/*/roles/*"):
		if a := cmp.Or(s.principal("user", seg[3]), s.principal("role", seg[5])); a != nil {
			return a
		}
		return s.unlink("userrole", Object{"user_id": seg[3], "role_id": seg[5]}, "role not assigned to user")

	case is("POST", "auth/iam/policies/attach"):
		var in struct {
			Kind     string `json:"principal_type"`
			ID       string `json:"principal_id"`
			PolicyID string `json:"policy_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if a := s.principal(in.Kind, in.ID); a != nil {
			return a
		}
		if s.objects["iampolicy"][in.PolicyID] == nil {
			return &answer{status: 404, message: inAccount}
		}
		return s.link("attachment", Object{"principal_type": in.Kind, "principal_id": in.ID, "policy_id": in.PolicyID}, "policy already attached to this principal")
	case is("GET", "auth/iam/*/*/policies"):
		if a := s.principal(seg[2], seg[3]); a != nil {
			return a
		}
		return do(ok(s.rows("attachment", "principal_id", seg[3])))
	case is("DELETE", "auth/iam/*/*/policies/*"):
		if a := s.principal(seg[2], seg[3]); a != nil {
			return a
		}
		return s.unlink("attachment", Object{"principal_type": seg[2], "principal_id": seg[3], "policy_id": seg[5]}, "policy attachment not found")
	}
	return nil
}

func (s *Server) find(kind string, fields Object) string {
next:
	for id, o := range s.objects[kind] {
		for k, v := range fields {
			if o[k] != v {
				continue next
			}
		}
		return id
	}
	return ""
}

func (s *Server) link(kind string, o Object, twice string) *answer {
	a := ok(nil)
	if s.find(kind, o) != "" {
		a = conflict(twice)
	} else {
		s.put(kind, o)
	}
	return &a
}

func (s *Server) unlink(kind string, o Object, none string) *answer {
	id := s.find(kind, o)
	if id == "" {
		return &answer{status: 404, message: none}
	}
	delete(s.objects[kind], id)
	a := ok(nil)
	return &a
}

// simple answers for policies, roles and groups, which are alike.
func (s *Server) simple(r *http.Request, seg []string, body []byte, kind, name string) *answer {
	do := func(a answer) *answer { return &a }
	if len(seg) == 0 && r.Method == "GET" {
		return do(s.list(r, kind))
	}
	var in struct {
		Name        string  `json:"name"`
		Description *string `json:"description"`
		Document    *string `json:"document"`
	}
	if r.Method == "POST" || r.Method == "PUT" {
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if in.Document != nil {
			if kind != "iampolicy" {
				s.t.Errorf("a %s has no document", name)
			}
			// It is kept as jsonb, which does not remember the spaces.
			var doc struct{ Statement []Object }
			var all any
			if json.Unmarshal([]byte(*in.Document), &doc) != nil || len(doc.Statement) == 0 {
				return do(bad("authz: policy document must contain at least one statement"))
			}
			_ = json.Unmarshal([]byte(*in.Document), &all)
			text, _ := json.Marshal(all)
			*in.Document = string(text)
		}
	}
	if len(seg) == 0 && r.Method == "POST" {
		if len(in.Name) < 2 {
			return do(bad("validation failed"))
		}
		if s.find(kind, Object{"name": in.Name}) != "" {
			return do(conflict(name + " name already in use"))
		}
		o := Object{"name": in.Name, "description": ""}
		set(o, "description", in.Description)
		if kind == "iampolicy" {
			o["is_managed"] = false
			set(o, "document", in.Document)
		}
		s.put(kind, o)
		return do(created(public(o)))
	}
	if len(seg) != 1 {
		return nil
	}
	o := s.objects[kind][seg[0]]
	if a := gone(o, name); a != nil {
		return a
	}
	switch r.Method {
	case "PUT":
		if o["is_managed"] == true {
			return do(answer{status: 403, message: "managed system policies cannot be edited or deleted"})
		}
		o["name"] = cmp.Or(in.Name, o["name"].(string))
		set(o, "description", in.Description)
		set(o, "document", in.Document)
	case "DELETE":
		if kind == "iampolicy" && len(s.rows("attachment", "policy_id", seg[0])) > 0 {
			return do(conflict("this policy is attached to a user, group or role; detach it first"))
		}
		delete(s.objects[kind], seg[0])
		for link, field := range map[string]string{"attachment": "principal_id", "groupuser": "group_id", "userrole": "role_id"} {
			for _, row := range s.rows(link, field, seg[0]) {
				delete(s.objects[link], row["id"].(string))
			}
		}
		return do(ok(nil))
	}
	return do(ok(public(o)))
}

func (s *Server) accessKeys(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	if len(seg) < 4 || seg[2] != "users" {
		return nil
	}
	if s.objects["user"][seg[3]] == nil {
		return do(answer{status: 404, message: "user not found in this account"})
	}
	switch {
	case is("GET", "auth/keys/users/*"):
		return do(s.list(r, "accesskey"))
	case is("POST", "auth/keys/users/*"):
		var in struct {
			Name    string   `json:"name"`
			Scopes  []string `json:"scopes"`
			Expires *int64   `json:"expires_at"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		for _, scope := range in.Scopes {
			if strings.Count(scope, ":") < 2 && !strings.HasSuffix(scope, "*") {
				return do(bad("invalid scopes: %q must be an action like vm:instances:list, or a pattern like vm:*", scope))
			}
		}
		scopes, _ := json.Marshal(append([]string{}, in.Scopes...))
		o := Object{"name": in.Name, "user_id": seg[3], "scopes": string(scopes), "expires_at": nil, "is_active": true}
		if in.Expires != nil {
			o["expires_at"] = time.Unix(*in.Expires, 0).Format(time.RFC3339)
		}
		id := s.put("accesskey", o)
		o["key_prefix"] = fmt.Sprintf("sk_%07d", s.n)
		return do(created(Object{"id": id, "name": in.Name, "key_prefix": o["key_prefix"], "key": o["key_prefix"].(string) + "secret", "scopes": in.Scopes, "expires_at": in.Expires}))
	}
	o := s.objects["accesskey"][seg[4]]
	if o == nil || o["user_id"] != seg[3] {
		return do(missing("api key"))
	}
	switch {
	case is("PATCH", "auth/keys/users/*/*"):
		var in struct {
			Name   *string `json:"name"`
			Active *bool   `json:"is_active"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if in.Name == nil && in.Active == nil {
			return do(bad("name must be 2–100 characters and name or is_active is required"))
		}
		set(o, "name", in.Name)
		set(o, "is_active", in.Active)
		return do(ok(public(o)))
	case is("DELETE", "auth/keys/users/*/*"):
		delete(s.objects["accesskey"], seg[4])
		return do(ok(nil))
	}
	return nil
}
