package datadack

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Error is a refusal from the API.
type Error struct {
	Status       int
	Code         string
	Message      string
	TraceID      string
	Details      []any
	Method, Path string
	// Unsure: a write may have taken effect although it reported failure.
	Unsure bool
	// ExistingRuleID names the rule a duplicate one collides with.
	ExistingRuleID string
}

func (e *Error) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	for _, d := range e.Details {
		if m, ok := d.(map[string]any); ok {
			field, _ := m["field"].(string)
			text, _ := m["message"].(string)
			if field != "" || text != "" {
				msg += "\n  " + strings.TrimSpace(field+" "+text)
			}
		}
	}
	out := fmt.Sprintf("%s (%d", msg, e.Status)
	if e.Code != "" {
		out += " " + e.Code
	}
	if e.TraceID != "" {
		out += ", request " + e.TraceID
	}
	return out + ")"
}

// NetworkError is a request that got no answer.
type NetworkError struct {
	Err error
	// Unsure: the request was a write, and it may have taken effect.
	Unsure bool
}

func (e *NetworkError) Error() string { return "could not reach the DataDack API: " + e.Err.Error() }
func (e *NetworkError) Unwrap() error { return e.Err }

// IsNotFound reports whether the API said that the resource does not exist.
//
// The status alone is not proof: some routes also answer 404 when reading the
// resource failed. Those carry another message, and taking one for a deletion
// would make a caller forget, or create again, something that still exists.
func IsNotFound(err error) bool {
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusNotFound {
		return false
	}
	message := strings.ToLower(e.Message)
	return slices.ContainsFunc(absent, func(words string) bool { return strings.Contains(message, words) })
}

// absent is how the API words that something does not exist.
var absent = []string{"not found", "no such registered domain", "no such domain", "has no snapshot schedule",
	"role not assigned to user", "is not a member of this group", "identifier specified", "invalid stage name specified"}

// IsConflict reports whether the API refused because of the resource's state,
// or because the resource exists already.
func IsConflict(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusConflict
}

// IsUnsure reports whether a failed write may have taken effect all the same.
func IsUnsure(err error) bool {
	var e *Error
	var ne *NetworkError
	return errors.As(err, &e) && e.Unsure || errors.As(err, &ne) && ne.Unsure
}

// StateError is a resource that ended up in a state it was not meant to.
type StateError struct {
	Resource, ID, Status, Reason string
}

func (e *StateError) Error() string {
	msg := fmt.Sprintf("%s %s is %q", e.Resource, e.ID, e.Status)
	if e.Reason != "" {
		msg += ": " + e.Reason
	}
	return msg
}
