package cli

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

func TestGoogleRegistryKeyFile(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	const key = `{"type":"service_account","private_key":"not a real one"}`
	file := filepath.Join(t.TempDir(), "key.json")
	if err := os.WriteFile(file, []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(key))
	set := []string{"registry", "set", "--kind", "google", "--host", "asia-south1-docker.pkg.dev", "-p", "shop", "-a", "web"}
	for _, r := range []result{run(t, "", append(slices.Clone(set), "--file", file)), run(t, encoded+"\n", set)} {
		ok(t, r, "")
		if strings.Contains(r.out+r.err, encoded) || strings.Contains(r.out+r.err, "not a real one") {
			t.Fatal("the key was printed")
		}
	}
	calls := f.calls("setRegistryCredential")
	if len(calls) != 2 {
		t.Fatalf("%d calls", len(calls))
	}
	for _, q := range calls {
		var in api.RegistryCredentialInput
		if err := json.Unmarshal([]byte(q.body), &in); err != nil {
			t.Fatal(err)
		}
		if in.Username != "_json_key_base64" || in.Secret == nil || *in.Secret != encoded || in.Host == nil {
			t.Fatalf("sent user %q", in.Username)
		}
	}
	fails(t, run(t, "pat", []string{"registry", "set", "--kind", "github", "-p", "shop", "-a", "web"}), "--username is required")
}
