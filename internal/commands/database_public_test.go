package commands

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/rafftechnologies/raff-go"
)

// get shows the public address, or says it is being opened while public
// access is on and the address is not there yet, or says public access is off.
func TestDetailPublicHostOpening(t *testing.T) {
	on, off := true, false
	host, noHost := "a1b2c3d4.public.db.raffusercloud.com", ""
	port, noPort := 20104, 0
	cases := []struct {
		name string
		db   raff.Database
		want string
	}{
		{"open", raff.Database{PublicAccess: &on, PublicDNSHostname: &host, PublicPort: &port}, "a1b2c3d4.public.db.raffusercloud.com:20104"},
		{"being opened", raff.Database{PublicAccess: &on, PublicDNSHostname: &noHost, PublicPort: &noPort}, "being opened (run the command again in a minute)"},
		{"off", raff.Database{PublicAccess: &off, PublicDNSHostname: &noHost, PublicPort: &noPort}, "off"},
	}
	for _, c := range cases {
		outR, outW, _ := os.Pipe()
		oldOut := os.Stdout
		os.Stdout = outW
		printDatabaseDetail(&c.db)
		os.Stdout = oldOut
		_ = outW.Close()
		b, _ := io.ReadAll(outR)
		out := string(b)
		if !strings.Contains(out, c.want) {
			t.Errorf("%s: missing %q in %q", c.name, c.want, out)
		}
		if strings.Contains(out, ":0") {
			t.Errorf("%s: unexpected port 0 in %q", c.name, out)
		}
	}
}

// enable says the address is being opened when the API answers with public
// access on and no port yet.
func TestPublicEnableWhileAddressIsOpening(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/databases/"+upgradeTestID+"/public-access":
			_, _ = w.Write([]byte(`{"success":true,"preparing":true,"database":{"database_id":"` + upgradeTestID +
				`","public_access":true,"public_port":0,"public_dns_hostname":""}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/databases/"+upgradeTestID+"/connection":
			_, _ = w.Write([]byte(`{"success":true,"connection":{"public_host":"","public_port":0}}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	oldURL, oldKey, oldOut := flagAPIURL, flagAPIKey, flagOutput
	flagAPIURL, flagAPIKey, flagOutput = srv.URL, "test", "table"
	t.Cleanup(func() { flagAPIURL, flagAPIKey, flagOutput = oldURL, oldKey, oldOut })

	out, err := runCmd(t, newDBPublicCmd(), "", "enable", upgradeTestID)
	if err != nil {
		t.Fatalf("enable: %v", err)
	}
	want := `Public access is on. The public address is being opened; run "raff database get ` + upgradeTestID + `" in a minute to see it.`
	if !strings.Contains(out, want) {
		t.Errorf("missing %q in %q", want, out)
	}
}
