package datadack

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"time"
)

const (
	iamPath    = "/api/v1/auth/iam"
	policyPath = "/api/v1/auth/policies"
	rolePath   = "/api/v1/auth/roles"
	userGroups = iamPath + "/groups"
	keyPath    = "/api/v1/auth/keys/users"
	userPath   = "/api/v1/auth/users"
)

// What a policy can be attached to.
const (
	PrincipalUser  = "user"
	PrincipalGroup = "group"
	PrincipalRole  = "role"
)

// User is a person who is a member of the account.
type User struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Email  string `json:"email"`
	Active bool   `json:"is_active"`
}

// Policy says what may be done. Document is JSON, and the API does not keep how
// it was written: compare what it means.
type Policy struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Document    string `json:"document"`
	// Managed policies belong to DataDack and cannot be changed.
	Managed bool `json:"is_managed"`
}

// PolicyCreate is a new policy.
type PolicyCreate struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Document    string `json:"document"`
}

// PolicyUpdate changes the fields that are set.
type PolicyUpdate struct {
	Name        string  `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Document    string  `json:"document,omitempty"`
}

// Role is a set of policies that is given to users.
type Role struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// System roles belong to DataDack and cannot be changed.
	System bool `json:"is_system"`
}

// UserGroup is a group of users, who all get its policies.
type UserGroup struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// NamedCreate is a new role or group.
type NamedCreate struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// NamedUpdate changes the fields of a role or group that are set.
type NamedUpdate struct {
	Name        string  `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

// UserAccessKey is a user's access key, without its secret.
type UserAccessKey struct {
	ID     string
	UserID string
	Name   string
	// KeyID is the public part of the key, which is also how the key starts.
	KeyID string
	// Scopes are the actions that the key is limited to. Without any, it can do
	// what its user can.
	Scopes []string
	// Expires is zero when the key does not.
	Expires time.Time
	Active  bool
}

// UnmarshalJSON reads the API's form, in which the scopes are JSON in a text.
func (k *UserAccessKey) UnmarshalJSON(raw []byte) error {
	var v struct {
		ID        string     `json:"id"`
		UserID    string     `json:"user_id"`
		Name      string     `json:"name"`
		KeyPrefix string     `json:"key_prefix"`
		Scopes    string     `json:"scopes"`
		ExpiresAt *time.Time `json:"expires_at"`
		IsActive  bool       `json:"is_active"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	*k = UserAccessKey{ID: v.ID, UserID: v.UserID, Name: v.Name, KeyID: v.KeyPrefix, Active: v.IsActive}
	if v.ExpiresAt != nil {
		k.Expires = *v.ExpiresAt
	}
	return json.Unmarshal([]byte(cmp.Or(v.Scopes, "[]")), &k.Scopes)
}

// UserAccessKeyCreate is a new access key.
type UserAccessKeyCreate struct {
	Name string
	// Scopes and Expires limit the key. Both can be empty.
	Scopes  []string
	Expires time.Time
}

// UserAccessKeyUpdate changes the fields that are set.
type UserAccessKeyUpdate struct {
	Name   *string `json:"name,omitempty"`
	Active *bool   `json:"is_active,omitempty"`
}

// IAM manages who may do what in the account.
//
// An owner of an account can always do everything. Anybody else can do what
// their account role gives by default, but only while no policy reaches them,
// be it directly, by a group or by a role. From the first one on, the policies
// are all they have.
//
// The API takes no retry key for what is created here, so that is sent once.
// See IsUnsure.
type IAM struct{ c *Client }

func iamPolicy(id string) string { return policyPath + "/" + url.PathEscape(id) }
func iamRole(id string) string   { return rolePath + "/" + url.PathEscape(id) }
func iamGroup(id string) string  { return userGroups + "/" + url.PathEscape(id) }
func iamUser(id string) string   { return iamPath + "/users/" + url.PathEscape(id) }
func userKeys(user string) string {
	return keyPath + "/" + url.PathEscape(user)
}
func attached(kind, id string) string {
	return iamPath + "/" + url.PathEscape(kind) + "/" + url.PathEscape(id) + "/policies"
}

// Users reads the members of the account.
func (s *IAM) Users(ctx context.Context) ([]User, error) {
	return list[User](ctx, s.c, userPath, url.Values{})
}

// GetPolicy reads one policy.
func (s *IAM) GetPolicy(ctx context.Context, id string) (*Policy, error) {
	return call[*Policy](ctx, s.c, http.MethodGet, iamPolicy(id), nil)
}

// Policies reads the account's policies and those of DataDack.
func (s *IAM) Policies(ctx context.Context) ([]Policy, error) {
	return list[Policy](ctx, s.c, policyPath, url.Values{})
}

// CreatePolicy makes a policy.
func (s *IAM) CreatePolicy(ctx context.Context, in PolicyCreate) (*Policy, error) {
	return once[*Policy](ctx, s.c, policyPath, in)
}

// UpdatePolicy changes a policy, at once for everyone who has it.
func (s *IAM) UpdatePolicy(ctx context.Context, id string, in PolicyUpdate) (*Policy, error) {
	return call[*Policy](ctx, s.c, http.MethodPut, iamPolicy(id), in)
}

// DeletePolicy deletes a policy that is attached to nothing.
func (s *IAM) DeletePolicy(ctx context.Context, id string) error {
	return s.c.remove(ctx, iamPolicy(id))
}

// GetRole reads one role.
func (s *IAM) GetRole(ctx context.Context, id string) (*Role, error) {
	return call[*Role](ctx, s.c, http.MethodGet, iamRole(id), nil)
}

// Roles reads the account's roles and those of DataDack.
func (s *IAM) Roles(ctx context.Context) ([]Role, error) {
	return list[Role](ctx, s.c, rolePath, url.Values{})
}

// CreateRole makes a role without policies.
func (s *IAM) CreateRole(ctx context.Context, in NamedCreate) (*Role, error) {
	return once[*Role](ctx, s.c, rolePath, in)
}

// UpdateRole changes a role's name or description.
func (s *IAM) UpdateRole(ctx context.Context, id string, in NamedUpdate) (*Role, error) {
	return call[*Role](ctx, s.c, http.MethodPut, iamRole(id), in)
}

// DeleteRole deletes a role, and takes it from everyone who has it.
func (s *IAM) DeleteRole(ctx context.Context, id string) error {
	return s.c.remove(ctx, iamRole(id))
}

// GetGroup reads one group.
func (s *IAM) GetGroup(ctx context.Context, id string) (*UserGroup, error) {
	return call[*UserGroup](ctx, s.c, http.MethodGet, iamGroup(id), nil)
}

// Groups reads the account's groups.
func (s *IAM) Groups(ctx context.Context) ([]UserGroup, error) {
	return list[UserGroup](ctx, s.c, userGroups, url.Values{})
}

// CreateGroup makes a group without users.
func (s *IAM) CreateGroup(ctx context.Context, in NamedCreate) (*UserGroup, error) {
	return once[*UserGroup](ctx, s.c, userGroups, in)
}

// UpdateGroup changes a group's name or description.
func (s *IAM) UpdateGroup(ctx context.Context, id string, in NamedUpdate) (*UserGroup, error) {
	return call[*UserGroup](ctx, s.c, http.MethodPut, iamGroup(id), in)
}

// DeleteGroup deletes a group, takes its users out and its policies off.
func (s *IAM) DeleteGroup(ctx context.Context, id string) error {
	return s.c.remove(ctx, iamGroup(id))
}

// GroupUsers reads the ids of a group's users.
func (s *IAM) GroupUsers(ctx context.Context, id string) ([]string, error) {
	return ids(ctx, s.c, iamGroup(id)+"/members", "user_id")
}

// AddToGroup puts a user into a group. See IsConflict for one who is in it.
func (s *IAM) AddToGroup(ctx context.Context, id, userID string) error {
	return s.link(ctx, iamGroup(id)+"/members", map[string]string{"user_id": userID}, userID, func() ([]string, error) { return s.GroupUsers(ctx, id) })
}

// RemoveFromGroup takes a user out of a group.
func (s *IAM) RemoveFromGroup(ctx context.Context, id, userID string) error {
	return s.c.remove(ctx, iamGroup(id)+"/members/"+url.PathEscape(userID))
}

// UserRoles reads the ids of the roles that a user has.
func (s *IAM) UserRoles(ctx context.Context, userID string) ([]string, error) {
	return ids(ctx, s.c, iamUser(userID)+"/roles", "role_id")
}

// AssignRole gives a user a role. See IsConflict for one who has it.
func (s *IAM) AssignRole(ctx context.Context, userID, roleID string) error {
	return s.link(ctx, iamPath+"/roles/assign", map[string]string{"user_id": userID, "role_id": roleID}, roleID, func() ([]string, error) { return s.UserRoles(ctx, userID) })
}

// RevokeRole takes a role from a user.
func (s *IAM) RevokeRole(ctx context.Context, userID, roleID string) error {
	return s.c.remove(ctx, iamUser(userID)+"/roles/"+url.PathEscape(roleID))
}

// AttachedPolicies reads the ids of the policies of a user, group or role. kind
// is PrincipalUser, PrincipalGroup or PrincipalRole.
func (s *IAM) AttachedPolicies(ctx context.Context, kind, id string) ([]string, error) {
	return ids(ctx, s.c, attached(kind, id), "policy_id")
}

// AttachPolicy gives a policy to a user, group or role. See IsConflict for one
// that has it.
func (s *IAM) AttachPolicy(ctx context.Context, kind, id, policyID string) error {
	return s.link(ctx, iamPath+"/policies/attach", map[string]string{"principal_type": kind, "principal_id": id, "policy_id": policyID}, policyID, func() ([]string, error) { return s.AttachedPolicies(ctx, kind, id) })
}

// DetachPolicy takes a policy off a user, group or role.
func (s *IAM) DetachPolicy(ctx context.Context, kind, id, policyID string) error {
	return s.c.remove(ctx, attached(kind, id)+"/"+url.PathEscape(policyID))
}

// AccessKeys reads the access keys of a user, which have no secret.
func (s *IAM) AccessKeys(ctx context.Context, userID string) ([]UserAccessKey, error) {
	return list[UserAccessKey](ctx, s.c, userKeys(userID), url.Values{})
}

// GetAccessKey reads one access key of a user. It is nil when there is none
// with this id.
func (s *IAM) GetAccessKey(ctx context.Context, userID, id string) (*UserAccessKey, error) {
	rows, err := s.AccessKeys(ctx, userID)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(rows, func(k UserAccessKey) bool { return k.ID == id }); i >= 0 {
		return &rows[i], nil
	}
	return nil, nil
}

// CreateAccessKey makes an access key for a user. The secret is given out here
// and never again.
func (s *IAM) CreateAccessKey(ctx context.Context, userID string, in UserAccessKeyCreate) (key *UserAccessKey, secret string, err error) {
	body := map[string]any{"name": in.Name}
	if len(in.Scopes) > 0 {
		body["scopes"] = in.Scopes
	}
	if !in.Expires.IsZero() {
		body["expires_at"] = in.Expires.Unix()
	}
	v, err := once[struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		KeyPrefix string   `json:"key_prefix"`
		Key       string   `json:"key"`
		Scopes    []string `json:"scopes"`
		ExpiresAt *int64   `json:"expires_at"`
	}](ctx, s.c, userKeys(userID), body)
	if err != nil {
		return nil, "", err
	}
	key = &UserAccessKey{ID: v.ID, UserID: userID, Name: v.Name, KeyID: v.KeyPrefix, Scopes: v.Scopes, Active: true}
	if v.ExpiresAt != nil {
		key.Expires = time.Unix(*v.ExpiresAt, 0).UTC()
	}
	return key, v.Key, nil
}

// UpdateAccessKey renames an access key, or turns it off or on.
func (s *IAM) UpdateAccessKey(ctx context.Context, userID, id string, in UserAccessKeyUpdate) (*UserAccessKey, error) {
	return call[*UserAccessKey](ctx, s.c, http.MethodPatch, userKeys(userID)+"/"+url.PathEscape(id), in)
}

// DeleteAccessKey deletes an access key. It stops working at once, and tokens
// that it was exchanged for within 15 minutes.
func (s *IAM) DeleteAccessKey(ctx context.Context, userID, id string) error {
	return s.c.remove(ctx, userKeys(userID)+"/"+url.PathEscape(id))
}

// link makes a connection between two things. It is sent once, because the API
// refuses the second time. When the answer is lost, the list says whether id is
// there now.
func (s *IAM) link(ctx context.Context, path string, body any, id string, read func() ([]string, error)) error {
	_, err := once[json.RawMessage](ctx, s.c, path, body)
	if IsUnsure(err) {
		if now, readErr := read(); readErr == nil && slices.Contains(now, id) {
			return nil
		}
	}
	return err
}

// ids reads one field of each row of a list that comes whole.
func ids(ctx context.Context, c *Client, path, field string) ([]string, error) {
	raw, err := call[json.RawMessage](ctx, c, http.MethodGet, path, nil)
	if err != nil || raw == nil {
		return nil, err
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if id, ok := r[field].(string); ok {
			out = append(out, id)
		}
	}
	return out, nil
}
