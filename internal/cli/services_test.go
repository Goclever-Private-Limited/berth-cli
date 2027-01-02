package cli

import (
	"strings"
	"testing"
)

func TestServicesAskBeforeDataIsLost(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	at := []string{"-p", "shop", "-e", "staging"}
	for _, tc := range []struct{ args, typed, op, confirm string }{
		{"services off database", "database", "switchOffService", "--confirm database"},
		{"services off redis", "redis", "switchOffService", "--confirm redis"},
		{"services off rabbitmq", "rabbitmq", "switchOffService", "--confirm rabbitmq"},
		{"services delete-data database", "shop", "deleteServiceData", "--confirm shop"},
	} {
		args := append(strings.Fields(tc.args), at...)
		before := len(f.calls(tc.op))
		fails(t, run(t, "", args), tc.confirm)
		fails(t, run(t, "something else\n", args, typing("")), "nothing was changed")
		if got := len(f.calls(tc.op)); got != before {
			t.Fatalf("%s: sent without a confirmation", tc.args)
		}
		ok(t, run(t, tc.typed+"\n", args, typing("")), "staging")
		if got := len(f.calls(tc.op)); got != before+1 {
			t.Fatalf("%s: not sent after the confirmation", tc.args)
		}
	}
	fails(t, run(t, "", append([]string{"services", "on", "kafka"}, at...)), "must be database, redis or rabbitmq")
}

func TestServicesListSaysWhatIsNotKnown(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	args := []string{"services", "list", "-p", "shop", "-e", "staging"}
	r := run(t, "", args)
	ok(t, r, "210 MiB of 250 MiB, over 80% of the plan")
	ok(t, r, "up to 64 MiB")

	unknown := strings.Replace(postgres, `"size_bytes":220200960,"size_state":"near_limit"`, `"size_state":"unknown"`, 1)
	unknown = strings.Replace(unknown, `"restarts_apps":1`, `"restarts_apps":1,"problem":"Postgres did not answer."`, 1)
	never := strings.Replace(postgres, `"has_kept_data":true`, `"has_kept_data":false`, 1)
	f.on("listServices", answer{0, `{"items":[` + unknown + `]}`}, answer{0, `{"items":[` + never + `]}`})
	r = run(t, "", args)
	ok(t, r, "not known, of 250 MiB")
	ok(t, r, "the last change did not finish. Postgres did not answer.")
	if r = run(t, "", args); r.code != 0 || strings.Contains(r.out, "MiB") {
		t.Fatalf("a database that was never on has no size:\n%s%s", r.out, r.err)
	}
}

func TestServicesListSaysWhyPostgresIsPaused(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	args := []string{"services", "list", "-p", "shop", "-e", "staging"}
	paused := strings.Replace(postgres, `"size_bytes":220200960,"size_state":"near_limit"`, `"size_state":"paused"`, 1)
	ended := strings.Replace(paused, `"needs_plan":false`, `"needs_plan":true,"kept_until":"2027-01-25T12:00:00Z"`, 1)
	stopped := strings.Replace(paused, `"state":"off","enabled":false,"has_kept_data":true`, `"state":"on","enabled":true,"has_kept_data":false`, 1)
	f.on("listServices", answer{0, `{"items":[` + ended + `]}`}, answer{0, `{"items":[` + stopped + `]}`})
	r := run(t, "", args)
	ok(t, r, "data kept until 2027-01-25 at least, needs a yearly plan")
	ok(t, r, "not read while paused, of 250 MiB")
	ok(t, run(t, "", args), "on, paused while the apps are stopped")
}

func TestServicesListSaysThatTheDiskIsFull(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	running := strings.Replace(postgres, `"state":"off","enabled":false,"has_kept_data":true`, `"state":"on","enabled":true,"has_kept_data":false`, 1)
	for state, want := range map[string][]string{
		"ok":         {"on"},
		"near_limit": {"take 2 GiB of a disk of 2 GiB", "At 100% it becomes read-only"},
		"read_only":  {"on, read-only because its disk is full", "SET default_transaction_read_only = off;"},
		"paused":     {"on, paused because its disk is full", "berth services wake database"},
		"waking":     {"on, waking up"},
	} {
		disk := `"database":{"disk":{"state":"` + state + `","limit_bytes":2147483648,"used_bytes":2147483648},`
		f.on("listServices", answer{0, `{"items":[` + strings.Replace(running, `"database":{`, disk, 1) + `]}`})
		r := run(t, "", []string{"services", "list", "-p", "shop", "-e", "staging"})
		for _, w := range want {
			ok(t, r, w)
		}
		if state == "ok" && strings.Contains(r.out, "disk") {
			t.Fatalf("a healthy disk is not worth a word:\n%s", r.out)
		}
	}
}
