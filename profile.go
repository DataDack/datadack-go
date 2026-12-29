package datadack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// KindProfile is a sign-in that the DataDack CLI keeps.
const KindProfile = "cli_profile"

// profileTimeout leaves time to unlock the OS keychain.
const profileTimeout = 90 * time.Second

// Profile is a sign-in saved with "ddc login". The CLI hands out short-lived
// tokens for it, so this program never sees the key. ddc 0.3.4 or newer must
// be installed.
type Profile struct {
	// Name is the CLI's --profile.
	Name string
	// Endpoint and AccountID are what the profile is for.
	Endpoint  string
	AccountID string

	mu    sync.Mutex
	first Token // from OpenProfile, for the first Exchange
	run   func(ctx context.Context, args ...string) ([]byte, error)
}

// OpenProfile asks the CLI for a saved sign-in. endpoint and account replace
// the profile's own when they are not empty.
func OpenProfile(ctx context.Context, name, endpoint, account string) (*Profile, error) {
	return openProfile(ctx, name, endpoint, account, runCLI)
}

func openProfile(ctx context.Context, name, endpoint, account string, run func(context.Context, ...string) ([]byte, error)) (*Profile, error) {
	if name == "" || strings.HasPrefix(name, "-") {
		return nil, fmt.Errorf("%q is not a profile name", name)
	}
	p := &Profile{Name: name, Endpoint: endpoint, AccountID: account, run: run}
	t, err := p.token(ctx)
	p.first = t
	return p, err
}

func (p *Profile) token(ctx context.Context) (Token, error) {
	args := []string{"token", "--output", "json", "--profile", p.Name}
	if p.Endpoint != "" {
		args = append(args, "--endpoint", p.Endpoint)
	}
	if p.AccountID != "" {
		args = append(args, "--account-id", p.AccountID)
	}
	raw, err := p.run(ctx, args...)
	if err != nil {
		return Token{}, err
	}
	var out struct {
		Token    string    `json:"access_token"`
		Expires  time.Time `json:"expires_at"`
		Account  string    `json:"account_id"`
		Endpoint string    `json:"endpoint"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Token == "" || out.Account == "" || out.Endpoint == "" {
		return Token{}, errors.New("ddc gave no token; update it with: ddc update")
	}
	p.Endpoint, p.AccountID = out.Endpoint, out.Account
	return Token{Value: out.Token, Expires: out.Expires}, nil
}

func runCLI(ctx context.Context, args ...string) ([]byte, error) {
	program, err := exec.LookPath("ddc")
	if err != nil {
		return nil, errors.New("the DataDack CLI (ddc) is needed to use a saved profile, and is not in the PATH")
	}
	ctx, cancel := context.WithTimeout(ctx, profileTimeout)
	defer cancel()
	var out, problem bytes.Buffer
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stdout, cmd.Stderr = &out, &problem
	if err := cmd.Run(); err != nil {
		if said := strings.TrimSpace(problem.String()); said != "" {
			err = errors.New(strings.TrimPrefix(said, "Error: "))
		}
		return nil, fmt.Errorf("ddc: %w", err)
	}
	return out.Bytes(), nil
}

// Kind is cli_profile.
func (*Profile) Kind() string { return KindProfile }

// ID is the profile's name.
func (p *Profile) ID() string { return p.Name }

// Marshal returns the profile's name: the CLI keeps the secret.
func (p *Profile) Marshal() string { return p.Name }

// String keeps the token out of any formatted output.
func (p *Profile) String() string { return "ddc profile " + p.Name }

// GoString does the same for %#v.
func (p *Profile) GoString() string { return p.String() }

// Exchange asks the CLI for a token.
func (p *Profile) Exchange(ctx context.Context, _ PostFunc) (Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t := p.first; t.usable() {
		p.first = Token{}
		return t, nil
	}
	return p.token(ctx)
}
