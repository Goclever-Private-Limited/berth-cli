package cli

import (
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestRupees(t *testing.T) {
	for paise, want := range map[int64]string{0: "₹0", 50: "₹0.50", 99900: "₹999", 100000: "₹1,000", 1750000: "₹17,500",
		10000050: "₹1,00,000.50", 123456789000: "₹1,23,45,67,890", -4950: "-₹49.50"} {
		if got := rupees(paise); got != want {
			t.Errorf("rupees(%d) = %s, want %s", paise, got, want)
		}
	}
	for raw, want := range map[string]int64{"500": 50000, "1,000": 100000, "₹99": 9900} {
		if got, err := toPaise(raw); err != nil || got != want {
			t.Errorf("toPaise(%q) = %d, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "-5", "5.50", "1e3", "12345678901"} {
		if got, err := toPaise(raw); err == nil {
			t.Errorf("toPaise(%q) = %d, want an error", raw, got)
		}
	}
}

func TestPaymentPageIsOnlyForThisBrowser(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	args := []string{"orders", "pay", id1, "-p", "shop", "--phone", "9876543210"}

	var elsewhere, wrongPath string
	r := run(t, "", args, func(c *command) {
		open := c.openBrowser
		c.openBrowser = func(u string) error {
			elsewhere = fetch(t, u, "evil.example.com")
			wrongPath = fetch(t, u[:strings.LastIndex(u, "/")+1]+"guess", "")
			return open(u)
		}
	})
	ok(t, r, "The payment page is open")
	for _, got := range []string{elsewhere, wrongPath} {
		if !strings.HasPrefix(got, "404") || strings.Contains(got, "payment_session_id") {
			t.Fatalf("the form was given away:\n%s", got)
		}
	}
	for _, want := range []string{"200", `action="` + f.URL + `/idp/checkout"`, `name="payment_session_id" value="session &#34;1&#34;"`} {
		if !strings.Contains(r.paid, want) {
			t.Fatalf("no %s in\n%s", want, r.paid)
		}
	}
	if !strings.HasPrefix(r.opened[0], "http://127.0.0.1:") {
		t.Fatalf("opened %v", r.opened)
	}

	// A script gets the form itself, and no browser opens.
	if r = run(t, "", append(args, "-o", "json")); r.code != 0 || len(r.opened) != 0 || !strings.Contains(r.out, "payment_session_id") {
		t.Fatalf("exit %d, opened %v\n%s%s", r.code, r.opened, r.out, r.err)
	}
	f.on("payOrder", answer{0, `{"url":"http://pay.example.com/","fields":{}}`})
	if r = run(t, "", args); len(r.opened) != 0 {
		t.Fatalf("opened %v", r.opened)
	}
	fails(t, r, "unsafe payment address")
}

func TestPayingAsksForTheNumberAndTheDelay(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	args := []string{"orders", "pay", id1, "-p", "shop"}
	fails(t, run(t, "", args), "--phone")
	if len(f.calls("payOrder")) != 0 {
		t.Fatal("sent without a number")
	}
	f.on("payOrder", answer{http.StatusConflict, apiError("cluster_full", "The cluster is full.")}, answer{0, payment})
	fails(t, run(t, "9876543210\n", args, typing("")), "--accept-delay")
	ok(t, run(t, "", append(args, "--phone", "9876543210", "--accept-delay")), "The payment page is open")
	calls := f.calls("payOrder")
	if strings.Contains(calls[0].body, "accept_delay") || !strings.Contains(calls[1].body, `"accept_delay":true`) {
		t.Fatalf("sent %s, then %s", calls[0].body, calls[1].body)
	}
}

func TestOrdersSayWhatTheCustomerMustKnow(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	f.on("listOrders", answer{0, `{"payments_open":true,"cluster_full":true,"items":[` + strings.Join([]string{
		order("waiting_for_capacity", `,"refund_at":`+at),
		order("active", `,"stops_at":`+at),
		order("refunded", "")[:strings.Index(order("refunded", ""), `"refunds":[]`)] +
			`"refunds":[{"id":"` + id2 + `","amount_paise":1750000,"state":"failed","created_at":` + at + `}]}`,
	}, ",") + `]}`})
	r := run(t, "", []string{"orders", "list", "-p", "shop"})
	for _, want := range []string{"paid, waiting for room", "the money goes back by itself", "not renewed", "₹17,500 refund delayed"} {
		ok(t, r, want)
	}
	fails(t, run(t, "", strings.Fields("orders create --years 3 --invoice-to Acme -p shop")), "not sold for 3 years")
}

func TestCreditSaysWhyAppsStopped(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	args := []string{"credit", "show", "-p", "shop"}
	ok(t, run(t, "", args), "stops the apps before the month ends")
	f.on("getCredit",
		answer{0, strings.Replace(credit, `"cluster_full":false`, `"cluster_full":true,"stopped":{"reason":"no_credit","since":`+at+`,"data_kept_until":`+at+`}`, 1)},
		answer{0, strings.Replace(credit, `"has_plan":false`, `"has_plan":true`, 1)})
	r := run(t, "", args)
	ok(t, r, "the credit is used up")
	ok(t, r, "may be deleted afterwards")
	ok(t, r, "The cluster is full")
	ok(t, run(t, "", args), "The yearly plan covers this project")

	r = run(t, "", []string{"credit", "statement", "-p", "shop"})
	ok(t, r, "2026-12-02") // 18:30 UTC on the 1st is the 2nd in India
	ok(t, r, "49.5")
}

func TestScalingKeepsWhatIsNotGiven(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	at := []string{"-p", "shop", "-a", "web"}
	fails(t, run(t, "", append([]string{"scaling", "set"}, at...)), "--min, --max or both")
	ok(t, run(t, "", append([]string{"scaling", "set", "--min", "2"}, at...)), "")
	if got := f.calls("setScaling")[0].body; got != `{"max_copies":3,"min_copies":2}` {
		t.Fatalf("sent %s", got)
	}
	f.on("getScaling", answer{0, strings.NewReplacer(`"max_copies":3`, `"max_copies":null`, `"most_copies":4`, `"most_copies":0`).Replace(scaling)})
	fails(t, run(t, "", append([]string{"scaling", "set", "--min", "2"}, at...)), "give --max too")
	r := run(t, "", append([]string{"scaling", "show"}, at...))
	ok(t, r, "set by the first production deploy")
	ok(t, r, "none; the project's other apps use the whole plan")
}

func TestCopyDownload(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	t.Chdir(t.TempDir())
	args := []string{"copies", "download", id1, "-p", "shop"}
	ok(t, run(t, "", args), "Saved shop-staging.dump")
	info, err := os.Stat("shop-staging.dump")
	if err != nil || info.Size() != 5 {
		t.Fatalf("saved %v, %v", info, err)
	}
	// Windows has no such permissions: the file gets those of its folder.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("others can read the copy: %v", info.Mode())
	}
	if h := f.calls("/files/")[0].header; h.Get("Authorization") != "" {
		t.Fatal("the token went to the file store")
	}

	if err := os.WriteFile("shop-staging.dump", []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	fails(t, run(t, "", args), "exists already")
	if b, _ := os.ReadFile("shop-staging.dump"); string(b) != "mine" {
		t.Fatalf("replaced by %q", b)
	}

	for _, bad := range []struct{ body, want string }{
		{`{"url":"$URL/files/shop.dump","file_name":"../x.dump","expires_at":` + at + `}`, "unsafe file"},
		{`{"url":"http://files.example.com/x?signature=s3cret","file_name":"x.dump","expires_at":` + at + `}`, "unsafe download address"},
		{`{"url":"$URL/files/gone?signature=s3cret","file_name":"x.dump","expires_at":` + at + `}`, "answered 403"},
		{`{"url":"http://127.0.0.1:1/x?signature=s3cret","file_name":"x.dump","expires_at":` + at + `}`, "download the file"},
	} {
		f.on("downloadDatabaseCopy", answer{0, bad.body})
		r := run(t, "", args)
		fails(t, r, bad.want)
		if strings.Contains(r.err, "s3cret") {
			t.Fatalf("the address was shown: %s", r.err)
		}
	}
	if left, _ := os.ReadDir("."); len(left) != 1 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestCopyWaitFailsWithTheReason(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	list := func(c string) answer {
		return answer{0, `{"available":true,"databases":["staging"],"items":[` + c + `]}`}
	}
	f.on("listDatabaseCopies", list(dbCopy("running", "")), answer{http.StatusBadGateway, ""}, list(dbCopy("failed", `,"problem":"The disk is full."`)))
	fails(t, run(t, "", strings.Fields("copies create -p shop -e staging --wait")), "The disk is full.")
	if n := len(f.calls("listDatabaseCopies")); n != 3 {
		t.Fatalf("read %d times", n)
	}
}

func TestStatusSaysWhenThereIsNoRoom(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	f.on("getAppStatus", answer{0, strings.Replace(defaults["getAppStatus"], `"without_room":0`, `"without_room":2`, 1)})
	ok(t, run(t, "", strings.Fields("status -p shop -a web -e staging")), "no room for 2 of its copies")
}
