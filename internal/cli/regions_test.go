package cli

import (
	"encoding/json"
	"testing"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

// The region is sent only when it was given: with one region the API needs none.
func TestCreateProjectSendsTheRegion(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	ok(t, run(t, "", []string{"projects", "create", "shop"}), "Created project shop")
	ok(t, run(t, "", []string{"projects", "create", "shop", "--region", "eu"}), "Created project shop")
	calls := f.calls("createProject")
	if len(calls) != 2 {
		t.Fatalf("%d calls", len(calls))
	}
	for i, want := range []string{"", "eu"} {
		var in api.CreateProject
		if err := json.Unmarshal([]byte(calls[i].body), &in); err != nil {
			t.Fatal(err)
		}
		if got := text(in.Region); got != want {
			t.Errorf("call %d sent region %q, want %q", i, got, want)
		}
	}
}
