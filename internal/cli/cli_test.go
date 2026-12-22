package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

var where = []string{"-p", "shop", "-a", "web", "-e", "staging"}

func with(args ...string) []string { return append(args, where...) }

func TestLoginSavesTheTokenAndTheAddress(t *testing.T) {
	f := newFake(t)
	t.Setenv(envURL, "")
	r := run(t, "", []string{"login", f.URL}, typing(""))
	ok(t, r, "Signed in as sam@example.com")
	if !strings.Contains(r.err, "123-456") || len(r.opened) != 1 || r.opened[0] != f.URL+"/idp/go?code=123" {
		t.Fatalf("want the code shown and its page opened: %q %v", r.err, r.opened)
	}
	if strings.Contains(r.out+r.err, cliToken) {
		t.Fatal("the token was printed")
	}
	if got := f.calls("/idp/device")[0].body; got != "client_id=the-cli&scope=openid+email" {
		t.Fatalf("device request: %s", got)
	}
	if got := f.calls("createCliSession")[0]; got.body != `{"id_token":"the-id-token"}` || got.header.Get("Authorization") != "" {
		t.Fatalf("session request: %+v", got)
	}
	ok(t, run(t, "", []string{"whoami"}), "sam@example.com") // no address given: login saved it
	me := f.calls("getMe")[0]
	if me.header.Get("Authorization") != "Bearer "+cliToken || me.header.Get("X-CLI-Version") != "1.2.3" {
		t.Fatalf("headers: %v", me.header)
	}

	ok(t, run(t, "", []string{"logout"}), "Signed out")
	fails(t, run(t, "", []string{"whoami"}), "not signed in")
}

func TestLoginAgainEndsTheEarlierSignIn(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	ok(t, run(t, "", []string{"login"}), "Signed in")
	if len(f.calls("logout")) != 1 {
		t.Fatal("the earlier sign-in was left open")
	}
}

func TestLoginNeedsAKeychainBeforeAnyoneApproves(t *testing.T) {
	f := newFake(t)
	keyring.MockInitWithError(errors.New("no secret service"))
	fails(t, run(t, "", []string{"login"}), envToken)
	if len(f.requests) != 0 {
		t.Fatal("the sign-in started although its token could not be kept")
	}
}

func TestATokenStaysWithItsAddress(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	other := newFake(t) // resets the keychain, so sign in to the first one again
	signedIn(t, f)
	fails(t, run(t, "", []string{"whoami", "--api", other.URL}), "not signed in")
	if len(other.requests) != 0 {
		t.Fatal("a request went to an address without a sign-in")
	}
}

func TestAddressMustBeSafe(t *testing.T) {
	newFake(t)
	t.Setenv(envToken, projectToken)
	for _, bad := range []string{"http://deployer.example.com", "deployer.example.com", "ftp://localhost", "https://u:p@example.com", "https://"} {
		fails(t, run(t, "", []string{"projects", "list", "--api", bad}), "Error:")
	}
	t.Setenv(envURL, "")
	fails(t, run(t, "", []string{"projects", "list"}), "no API address")
}

func TestPipelineTokenComesFirst(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	t.Setenv(envToken, projectToken)
	t.Setenv(envProject, "shop")
	t.Setenv(envApp, "web")
	t.Setenv(envEnvironment, "staging")
	ok(t, run(t, "", []string{"status"}), "copies ready")
	if got := f.calls("getAppStatus")[0].header.Get("Authorization"); got != "Bearer "+projectToken {
		t.Fatal("DEPLOYER_TOKEN was not used")
	}
	// Signing out is about the saved sign-in, not the pipeline's token.
	ok(t, run(t, "", []string{"logout"}), "Signed out")
	if got := f.calls("logout")[0].header.Get("Authorization"); got != "Bearer "+cliToken {
		t.Fatal("logout used DEPLOYER_TOKEN")
	}
}

func TestDeployKeepsTheLastSettings(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	body := func(i int) (in api.DeployInput) {
		if err := json.Unmarshal([]byte(f.calls("startDeploy")[i].body), &in); err != nil {
			t.Fatal(err)
		}
		return in
	}
	ok(t, run(t, "", with("deploy", "ghcr.io/acme/web:v2", "--memory", "2048")), "")
	if in := body(0); in.Image != "ghcr.io/acme/web:v2" || in.Port != 3000 || in.HealthPath != "/up" || in.CpuMillis != 500 ||
		in.MemoryMb != 2048 || in.WriteToDisk == nil || !*in.WriteToDisk {
		t.Fatalf("got %+v", in)
	}
	f.on("listDeploys", answer{0, `{"items":[],"next_before":null}`})
	ok(t, run(t, "", with("deploy", "ghcr.io/acme/web:v2")), "")
	if in := body(1); in.Port != 8080 || in.HealthPath != "/" || in.CpuMillis != 250 || in.MemoryMb != 512 || in.WriteToDisk != nil {
		t.Fatalf("got %+v", in)
	}
}

func TestDeployWait(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	wait := with("deploy", "ghcr.io/acme/web:v1", "--wait")

	f.on("getDeploy", answer{503, apiError("unavailable", "Busy.")}, answer{0, deploy("deploying", "")}, answer{0, deploy("live", "")})
	ok(t, run(t, "", wait), "is live")

	f.on("getDeploy", answer{0, deploy("deploying", "")}, answer{0, deploy("failed", `,"failure_code":"crash","failure_message":"The app stopped."`)})
	fails(t, run(t, "", wait), "failed: The app stopped.")

	f.on("getDeploy", answer{0, deploy("cancelled", "")})
	fails(t, run(t, "", wait), "was cancelled")

	f.on("getDeploy", answer{403, apiError("forbidden", "Not allowed.")})
	fails(t, run(t, "", wait), "Not allowed.")

	f.on("getDeploy", answer{0, deploy("deploying", "")})
	fails(t, run(t, "", append(wait, "--timeout", "50ms")), "did not finish within 50ms")
}

func TestASuspendedProjectSaysWhy(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	const why = `"suspended":{"since":"2026-01-02T03:04:05Z","reason":"Unpaid\ninvoice \u001b[31m42"}`
	held := strings.Replace(project, `"role"`, why+`,"role"`, 1)
	list := []string{"projects", "list"}
	show := []string{"projects", "show", "shop"}
	ok(t, run(t, "", list), "active")
	ok(t, run(t, "", show), "active")

	f.on("getProject", answer{0, held})
	f.on("listProjects", answer{0, `{"items":[{"name":"shop","display_name":"Shop","role":"owner","created_at":` + at + `,` + why + `}]}`})
	for _, args := range [][]string{list, show} {
		r := run(t, "", args)
		ok(t, r, ": Unpaid invoice 42\n")
		ok(t, r, "suspended since 2026-01-0")
		r = run(t, "", append(args, "-o", "json"))
		ok(t, r, `"since": "2026-01-02T03:04:05Z"`)
		ok(t, r, `"reason": "Unpaid\ninvoice`)
	}

	// The refusal carries the reason, and asking again would not help.
	const message = "This project is suspended. Reason: Unpaid invoice 42"
	refusal := answer{409, apiError("project_suspended", message)}
	for op, args := range map[string][]string{
		"startDeploy": with("deploy", "ghcr.io/acme/web:v1", "--wait"),
		"createApp":   {"apps", "create", "web", "-p", "shop"},
		"setVariable": with("variables", "set", "LOG_LEVEL", "debug"),
	} {
		f.on(op, refusal)
		fails(t, run(t, "", args), message)
		if n := len(f.calls(op)); n != 1 {
			t.Errorf("%s was sent %d times", op, n)
		}
		fails(t, run(t, "", append(args, "-o", "json")), `"code":"project_suspended"`)
	}

	// A suspension also ends a deploy that somebody waits for: a running one fails, a waiting one is cancelled.
	f.on("startDeploy", answer{0, deploy("queued", "")})
	for _, state := range []string{"failed", "cancelled"} {
		f.on("getDeploy", answer{0, deploy("deploying", "")},
			answer{0, deploy(state, `,"failure_code":"project_suspended","failure_message":"The project was suspended first."`)})
		r := run(t, "", with("deploy", "ghcr.io/acme/web:v1", "--wait"))
		fails(t, r, state)
		fails(t, r, ": The project was suspended first.")
	}
}

func TestALostAnswerDoesNotDeployTwice(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	f.on("startDeploy", answer{502, "<html>"}, answer{0, deploy("queued", "")})
	ok(t, run(t, "", with("deploy", "ghcr.io/acme/web:v1")), "queued")
	calls := f.calls("startDeploy")
	if len(calls) != 2 || calls[0].header.Get("Idempotency-Key") == "" ||
		calls[0].header.Get("Idempotency-Key") != calls[1].header.Get("Idempotency-Key") {
		t.Fatalf("want one repeat with the same key, got %d calls", len(calls))
	}
	f.on("startDeploy", answer{409, apiError("deploy_in_progress", "Another deploy is running.")})
	fails(t, run(t, "", with("deploy", "ghcr.io/acme/web:v1")), "Another deploy is running.")
	if len(f.calls("startDeploy")) != 3 {
		t.Fatal("a refusal was repeated")
	}
}

func TestSecretsComeFromStdinAFileOrAPrompt(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	file := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(file, []byte("line 1\nline 2\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	set := with("secrets", "set", "API_KEY")
	for i, tc := range []struct {
		stdin, want string
		args        []string
		options     []option
	}{
		{"piped\r\n", "piped", set, nil},
		{"", "line 1\nline 2\n", append(set, "--file", file), nil},
		{"", "typed", set, []option{typing("typed")}},
		{"dash", "dash", append(set, "--file", "-"), []option{typing("typed")}},
	} {
		r := run(t, tc.stdin, tc.args, tc.options...)
		ok(t, r, "Set secret API_KEY.")
		var in api.VariableInput
		if err := json.Unmarshal([]byte(f.calls("setSecret")[i].body), &in); err != nil || in.Value != tc.want {
			t.Fatalf("sent %q, want %q", in.Value, tc.want)
		}
		if strings.Contains(r.out+r.err, tc.want) {
			t.Fatal("the secret was printed")
		}
	}
	fails(t, run(t, "", set), "is empty")
	r := run(t, "", with("secrets", "set", "API_KEY", "hunter2"))
	fails(t, r, "stdin or --file")
	if strings.Contains(r.err, "hunter2") || len(f.calls("setSecret")) != 4 {
		t.Fatal("a secret on the command line was used or repeated")
	}
}

func TestDeletingNeedsTheName(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	fails(t, run(t, "", []string{"projects", "delete", "shop"}), "--confirm shop")
	fails(t, run(t, "", []string{"projects", "delete", "shop", "--confirm", "shp"}), "nothing was changed")
	fails(t, run(t, "yes\n", []string{"projects", "delete", "shop"}, typing("")), "nothing was changed")
	if len(f.calls("deleteProject")) != 0 {
		t.Fatal("deleted without the name")
	}
	ok(t, run(t, "shop\n", []string{"projects", "delete", "shop"}, typing("")), "Deleted")
}

func TestLogsFollowPrintsEachLineOnce(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	line := func(s, text string) string { return `{"at":"2026-01-02T03:04:` + s + `Z","text":"` + text + `"}` }
	page := func(copy string, lines ...string) answer {
		return answer{0, `{"copy":"` + copy + `","previous":false,"truncated":false,"lines":[` + strings.Join(lines, ",") + `]}`}
	}
	f.on("readLogs", page("a", line("01", "one"), line("01", "one")), page("a", line("01", "one"), line("01", "one"), line("02", "two")),
		answer{503, apiError("unavailable", "Busy.")}, page("a", line("02", "two"), line("03", "three")), page("b", line("01", "other")))
	polls := 0
	r := run(t, "", with("logs", "-f", "-o", "json"), func(c *command) {
		c.sleep = func(context.Context, time.Duration) error {
			if polls++; polls == 5 {
				return context.Canceled
			}
			return nil
		}
	})
	ok(t, r, "")
	got := []string{}
	for _, l := range strings.Split(strings.TrimSpace(r.out), "\n") {
		var x api.LogLine
		if err := json.Unmarshal([]byte(l), &x); err != nil {
			t.Fatal(err)
		}
		got = append(got, x.Text)
	}
	if strings.Join(got, " ") != "one one two three other" {
		t.Fatalf("got %v", got)
	}
}

func TestOtherPeoplesTextCannotDriveTheTerminal(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[31mred\x1b[0m": "red", "a\x1b]0;title\x07b": "ab", "x\x1b[2J\x08\ry": "xy", "\u202egpj.exe": "gpj.exe",
		"tab\tand é stay": "tab\tand é stay", "\u009b31mc1": "31mc1", "\x1b": "",
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorsSayWhatToDo(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	f.on("getMe", answer{426, apiError("cli_too_old", "This version is no longer supported.")})
	fails(t, run(t, "", []string{"whoami"}), releasesURL)
	f.on("getMe", answer{401, apiError("session_expired", "Your session has ended.")})
	fails(t, run(t, "", []string{"whoami"}), "berth login")
	f.on("getMe", answer{500, "<html>"})
	fails(t, run(t, "", []string{"whoami"}), "500")
	f.on("getMe", answer{403, apiError("forbidden", "No.")})
	r := run(t, "", []string{"whoami", "-o", "json"})
	fails(t, r, `{"error":{"code":"forbidden","message":"No."}}`)
	fails(t, run(t, "", []string{"whoami", "-o", "yaml"}), "text or json")
	fails(t, run(t, "", []string{"status", "-p", "../x", "-a", "web", "-e", "staging"}), "not a valid name")
	fails(t, run(t, "", []string{"status", "-p", "shop", "-a", "web", "-e", "prod"}), "staging or production")
	fails(t, run(t, "", []string{"status", "-p", "shop", "-a", "web"}), "say which environment: use --env")

	f.on("testRegistryCredential", answer{0, `{"ok":false,"message":"Wrong password."}`})
	fails(t, run(t, "", []string{"registry", "test", "ghcr.io/acme/web:v1", "-p", "shop", "-a", "web"}), "Wrong password.")
}
