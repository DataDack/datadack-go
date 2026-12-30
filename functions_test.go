package datadack_test

import (
	"testing"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

func TestFunctions(t *testing.T) {
	s, c, ctx := connect(t)
	in := datadack.FunctionDeploy{Name: "hello", Runtime: "nodejs24.x", Files: map[string]string{"index.mjs": "one", "lib/a.mjs": "a"},
		FunctionConfig: datadack.FunctionConfig{Description: "Says hello", Handler: "index.handler", MemoryMB: 256, Timeout: 5, StorageMB: 1024, Environment: map[string]string{"A": "b"}}}
	v := must[*datadack.Function](t)(c.Functions.Create(ctx, in))
	if v.Description != "Says hello" || v.MemoryMB != 256 || v.StorageMB != 1024 || v.Environment["A"] != "b" || v.Code.SHA256 == "" {
		t.Errorf("got %+v", v)
	}
	// The API would replace it.
	if _, err := c.Functions.Create(ctx, in); !datadack.IsConflict(err) {
		t.Errorf("got %v", err)
	}

	// New code keeps what somebody set elsewhere.
	s.Change("function", "hello", datadacktest.Object{"provisionedConcurrency": 2, "maxRetryAttempts": 1, "labels": map[string]string{"team": "shop"}, "layers": []datadacktest.Object{{"name": "libs", "version": 3}}})
	in.Files["index.mjs"], in.Environment = "two", nil
	w := must[*datadack.Function](t)(c.Functions.Deploy(ctx, in))
	if w.Code.SHA256 == v.Code.SHA256 || w.Provisioned != 2 || w.Retries != 1 || w.Labels["team"] != "shop" || len(w.Layers) != 1 || len(w.Environment) != 0 {
		t.Errorf("got %+v", w)
	}
	in.Timeout = 9
	if v := must[*datadack.Function](t)(c.Functions.Configure(ctx, "hello", in.FunctionConfig)); v.Timeout != 9 || v.Code.SHA256 != w.Code.SHA256 {
		t.Errorf("got %+v", v)
	}
	if rows := must[[]datadack.Function](t)(c.Functions.List(ctx)); len(rows) != 1 {
		t.Errorf("got %+v", rows)
	}

	u := must[*datadack.FunctionURL](t)(c.Functions.CreateURL(ctx, "hello", datadack.FunctionSigned))
	if got := must[*datadack.FunctionURL](t)(c.Functions.GetURL(ctx, "hello", u.Domain)); got == nil || got.AuthType != datadack.FunctionSigned {
		t.Errorf("got %+v", got)
	}
	job := must[*datadack.FunctionSchedule](t)(c.Functions.CreateSchedule(ctx, datadack.FunctionSchedule{FunctionName: "hello", Name: "hourly", Type: "rate", Schedule: "rate(1 hour)", Payload: map[string]string{"a": "b"}}))
	if got := must[*datadack.FunctionSchedule](t)(c.Functions.GetSchedule(ctx, job.ID)); got == nil || got.State != "active" || got.MaxAttempts != 3 {
		t.Errorf("got %+v", got)
	}
	for range 2 { // what is gone already is no error
		for _, err := range []error{c.Functions.DeleteSchedule(ctx, job.ID), c.Functions.DeleteURL(ctx, u.Domain), c.Functions.Delete(ctx, "hello")} {
			if err != nil {
				t.Error(err)
			}
		}
	}
	if _, err := c.Functions.Get(ctx, "hello"); !datadack.IsNotFound(err) || err.(*datadack.Error).Code != "NotFound" {
		t.Errorf("got %v", err)
	}
	if got, err := c.Functions.GetSchedule(ctx, job.ID); got != nil || err != nil {
		t.Errorf("got %+v, %v", got, err)
	}
}

// An address or a schedule must not be made twice when an answer is lost.
func TestFunctionsAreNotRepeated(t *testing.T) {
	s, c, ctx := connect(t)
	must[*datadack.Function](t)(c.Functions.Create(ctx, datadack.FunctionDeploy{Name: "f", Runtime: "nodejs24.x", Files: map[string]string{"index.mjs": "x"},
		FunctionConfig: datadack.FunctionConfig{Handler: "index.handler", MemoryMB: 128, Timeout: 3, StorageMB: 512}}))
	s.Inject(datadacktest.Fault{Method: "POST", Path: "/v1/triggers", Lose: true, Times: 1})
	if _, err := c.Functions.CreateSchedule(ctx, datadack.FunctionSchedule{FunctionName: "f", Name: "x", Type: "rate", Schedule: "@daily"}); !datadack.IsUnsure(err) {
		t.Errorf("got %v", err)
	}
	if n := len(s.All("functionschedule")); n != 1 {
		t.Errorf("made %d schedules", n)
	}
}
