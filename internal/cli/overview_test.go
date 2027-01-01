package cli

import (
	"net/http"
	"strings"
	"testing"
)

// Signing in makes a new account's first project, and never depends on it.
func TestLoginAsksForTheFirstProject(t *testing.T) {
	f := newFake(t)
	f.on("createFirstProject", answer{0, `{"choose_region":false,"project":` + project + `}`})
	r := run(t, "", []string{"login", "--no-browser"})
	ok(t, r, "Signed in as sam@example.com")
	if !strings.Contains(r.err, "Made your first project") || len(f.calls("createFirstProject")) != 1 {
		t.Fatalf("stderr: %s", r.err)
	}

	for name, a := range map[string]answer{
		"an older API":   {http.StatusNotFound, apiError("not_found", "There is nothing here.")},
		"a broken API":   {http.StatusInternalServerError, apiError("internal", "Something broke.")},
		"a busy API":     {http.StatusTooManyRequests, apiError("rate_limited", "Slow down.")},
		"not of the API": {http.StatusBadGateway, "<html>Bad gateway</html>"},
		"nothing to do":  {0, `{"choose_region":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			f.on("createFirstProject", a)
			r := run(t, "", []string{"login", "--no-browser"})
			ok(t, r, "Signed in as sam@example.com")
			if strings.Contains(r.err, "first project") || strings.Contains(r.err, "Error") {
				t.Fatalf("stderr: %s", r.err)
			}
		})
	}
}

func TestBillingPutsWarningsFirst(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	r := run(t, "", []string{"billing"})
	ok(t, r, "Used this month, in India time: ₹49.50.")
	// The plan's end is a day in India, whatever the machine's time zone is.
	ok(t, r, "Standard plan until 2027-12-02")
	if strings.Index(r.out, "shop") > strings.Index(r.out, "books") {
		t.Fatalf("the stopped project is not first:\n%s", r.out)
	}

	f.on("getMyBilling", answer{0, `{"projects":[]}`})
	ok(t, run(t, "", []string{"billing"}), "You manage the billing of no project.")
}

func TestSearchSaysWhenThereIsNothing(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	f.on("searchMine", answer{0, `{"projects":[],"apps":[]}`})
	ok(t, run(t, "", []string{"search", "zzz"}), "Nothing found.")
	if got := f.calls("searchMine")[0].path; got != "/v1/me/search?q=zzz" {
		t.Fatalf("asked %s", got)
	}
}
