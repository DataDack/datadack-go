package datadack

import (
	"context"
	"errors"
	"fmt"
)

// Lifecycle states of a VPC and a subnet.
const (
	StatusPending      = "pending"
	StatusProvisioning = "provisioning"
	StatusAvailable    = "available"
	StatusFailed       = "failed"
	StatusDeleting     = "deleting"
)

// state is what a waiter looks at.
type state struct{ status, reason string }

// waitAvailable looks at a resource until it is ready to use.
func waitAvailable[T any](ctx context.Context, c *Client, kind, id string, get func(context.Context, string) (*T, error), read func(*T) state) (*T, error) {
	for {
		v, err := get(ctx, id)
		if err != nil {
			return nil, waited(ctx, err, kind, id, "become available")
		}
		switch s := read(v); s.status {
		case StatusAvailable:
			return v, nil
		case StatusPending, StatusProvisioning:
		default:
			return v, &StateError{Resource: kind, ID: id, Status: s.status, Reason: s.reason}
		}
		if err := c.sleep(ctx, c.cfg.PollInterval); err != nil {
			return v, waited(ctx, err, kind, id, "become available")
		}
	}
}

// waitGone looks at a resource that is being deleted until it is not there.
func waitGone[T any](ctx context.Context, c *Client, kind, id string, get func(context.Context, string) (*T, error), read func(*T) state) error {
	for {
		v, err := get(ctx, id)
		if IsNotFound(err) {
			return nil
		}
		if err != nil {
			return waited(ctx, err, kind, id, "be deleted")
		}
		if s := read(v); s.status != StatusDeleting {
			return &StateError{Resource: kind, ID: id, Status: s.status, Reason: s.reason}
		}
		if err := c.sleep(ctx, c.cfg.PollInterval); err != nil {
			return waited(ctx, err, kind, id, "be deleted")
		}
	}
}

func waited(ctx context.Context, err error, kind, id, what string) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("ran out of time waiting for %s %s to %s: %w", kind, id, what, context.DeadlineExceeded)
	}
	return err
}
