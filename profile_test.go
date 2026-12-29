package datadack

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestProfile(t *testing.T) {
	var calls []string
	answer := func(token string) string {
		return fmt.Sprintf(`{"access_token":%q,"expires_at":%q,"account_id":"acc-1","endpoint":"https://console.example.com"}`,
			token, time.Now().Add(15*time.Minute).UTC().Format(time.RFC3339))
	}
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return []byte(answer(fmt.Sprintf("secret-%d", len(calls)))), nil
	}
	p, err := openProfile(t.Context(), "work", "", "", run)
	if err != nil || p.AccountID != "acc-1" || p.Endpoint != "https://console.example.com" {
		t.Fatalf("%v %v", p, err)
	}
	if s := fmt.Sprintf("%v %+v %#v", p, p, p); strings.Contains(s, "secret") {
		t.Errorf("the token is printed: %s", s)
	}
	for _, want := range []string{"secret-1", "secret-2"} { // the first one is not asked for twice
		if got, err := p.Exchange(t.Context(), nil); err != nil || got.Value != want {
			t.Errorf("%q %v, want %s", got.Value, err, want)
		}
	}
	if len(calls) != 2 || calls[0] != "token --output json --profile work" ||
		calls[1] != "token --output json --profile work --endpoint https://console.example.com --account-id acc-1" {
		t.Errorf("%q", calls)
	}

	for name, out := range map[string]string{"an old ddc": "usage", "no account": `{"access_token":"x","endpoint":"e"}`} {
		if _, err := openProfile(t.Context(), "work", "", "", func(context.Context, ...string) ([]byte, error) { return []byte(out), nil }); err == nil {
			t.Error(name + " was accepted")
		}
	}
	refused := func(context.Context, ...string) ([]byte, error) { return nil, errors.New("not signed in") }
	if _, err := openProfile(t.Context(), "work", "", "", refused); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Error(err)
	}
	for _, name := range []string{"", "--help"} {
		if _, err := openProfile(t.Context(), name, "", "", run); err == nil {
			t.Errorf("%q was accepted as a profile", name)
		}
	}
}
