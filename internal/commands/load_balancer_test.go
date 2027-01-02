package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	raff "github.com/rafftechnologies/raff-go"
	"github.com/rafftechnologies/raff-go/spec"
	"github.com/spf13/cobra"
)

const (
	lbID   = "e48aeebe-e314-4bd6-ab21-350e24b346f4"
	lbVPC  = "fc2ab70f-86b8-471a-b06d-83c0910caac7"
	srvOne = "0b7f0c0e-58e6-4d0a-9a53-3f7f4f0c9b11"
	srvTwo = "9d2c1f7a-6a0b-4b57-8f0c-1c5e2d3a4b22"
	srvOld = "11111111-6a0b-4b57-8f0c-1c5e2d3a4b22" // still in the list, no longer in the VPC
	tagOne = "3c9e4d21-7b1a-4f7e-8a43-2e6d5c4b3a33"
	lbNow  = `{"id":"` + lbID + `","project_id":"` + lbVPC + `","vpc_id":"` + lbVPC + `","vpc_name":"production","name":"shop-lb","region":"us-east",` +
		`"status":"active","status_detail":"","public_ip":"203.0.113.24","listeners":[` +
		`{"port":80,"target_port":80,"balance":"roundrobin","proxy_protocol":false,"allowed_cidrs":[],"health_check":{"type":"tcp","path":"","interval_s":5,"fall":3,"rise":2}},` +
		`{"port":5432,"target_port":5432,"balance":"leastconn","proxy_protocol":true,"allowed_cidrs":["198.51.100.0/24"],"health_check":{"type":"http","path":"/health","interval_s":9,"fall":3,"rise":2}}],` +
		`"targets":{"server_ids":["` + srvOne + `","` + srvOld + `"],"tag_id":""},` +
		`"target_states":[{"server_id":"` + srvOne + `","name":"web-01","address":"10.20.0.4","port":80,"state":"up","reason":""},` +
		`{"server_id":"` + srvOne + `","name":"web-01","address":"10.20.0.4","port":5432,"state":"down","reason":"no answer"}],` +
		`"size":"small","ha_enabled":false,"connecting_server_ids":[],"billing_type":"subscription",` +
		`"gateways_online":1,"connections":3,"max_connections":10000,"price_per_hour":0.0137,"price_per_month":9.99,"created_at":"2026-12-24T13:21:11Z"}`
	lbPlans = `{"success":true,"pricing":{},"plans":[` +
		`{"id":2,"size":"small","ha_enabled":false,"memory_mb":1024,"vcpus":1,"price_per_hour":0.0137,"monthly_price":9.99,"yearly_price":119.88,"twenty_four_month_price":239.76,"max_connections":10000,"regions":["us-east"]},` +
		`{"id":4,"size":"medium","ha_enabled":false,"memory_mb":2048,"vcpus":2,"price_per_hour":0.0233,"monthly_price":16.99,"yearly_price":203.88,"twenty_four_month_price":407.76,"max_connections":24000,"regions":["us-east"]},` +
		`{"id":5,"size":"medium","ha_enabled":true,"memory_mb":2048,"vcpus":2,"price_per_hour":0.0466,"monthly_price":33.98,"yearly_price":407.76,"twenty_four_month_price":815.52,"max_connections":24000,"regions":["us-east"]}]}`
)

// runLB runs the CLI against a stand-in API and answers what it printed and the last body it sent.
func runLB(t *testing.T, now string, args ...string) (printed, sent string, err error) {
	t.Helper()
	return runLBCmd(t, newLoadBalancerCmd(), now, args...)
}

func runLBCmd(t *testing.T, cmd *cobra.Command, now string, args ...string) (printed, sent string, err error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost, http.MethodDelete:
			b, _ := io.ReadAll(r.Body)
			sent = r.Method + " " + strings.TrimSpace(string(b))
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPatch:
			b, _ := io.ReadAll(r.Body)
			sent = strings.TrimSpace(string(b))
		}
		if strings.HasSuffix(r.URL.Path, "/public/pricing/load-balancers") {
			_, _ = w.Write([]byte(lbPlans))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/load-balancers") {
			_, _ = w.Write([]byte(`{"load_balancers":[` + now + `]}`))
			return
		}
		_, _ = w.Write([]byte(now))
	}))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("RAFF_PROJECT_ID", "")

	out := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	defer func() { os.Stdout = out }()
	flagAPIKey, flagAPIURL = "test", srv.URL
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(args)
	err = cmd.Execute()
	_ = w.Close()
	b, _ := io.ReadAll(r)
	return string(b), sent, err
}

func sentListeners(t *testing.T, sent string) []raff.LoadBalancerListener {
	t.Helper()
	var body struct {
		Listeners []raff.LoadBalancerListener `json:"listeners"`
	}
	if err := json.Unmarshal([]byte(sent), &body); err != nil {
		t.Fatalf("%v: %s", err, sent)
	}
	return body.Listeners
}

func TestLoadBalancerShow(t *testing.T) {
	out, _, err := runLB(t, lbNow, "get", lbID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"203.0.113.24", "production", "$9.99", "http /health, every 9s", "198.51.100.0/24", "everyone", "no answer", "3 of 10000", "1 of 1", "small"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if out, _, err = runLB(t, lbNow, "list"); err != nil || !strings.Contains(out, "0/1") || !strings.Contains(out, "80, 5432") {
		t.Errorf("list %v:\n%s", err, out)
	}
	busy := strings.NewReplacer(`"ha_enabled":false,"connecting_server_ids":[]`, `"ha_enabled":true,"connecting_server_ids":["`+srvTwo+`"]`,
		`"tag_id":""`, `"tag_id":"","standby_region":"eu-central"`).Replace(lbNow)
	if out, _, err = runLB(t, busy, "get", lbID); err != nil || !strings.Contains(out, "1 of 2") || !strings.Contains(out, "small with a backup gateway") ||
		!strings.Contains(out, srvTwo) || !strings.Contains(out, "eu-central") {
		t.Errorf("backup, joining and standby %v:\n%s", err, out)
	}
}

func TestLoadBalancerPrices(t *testing.T) {
	out, _, err := runLBCmd(t, newPricingLoadBalancerCmd(), lbNow)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err != nil || len(lines) != 4 || !strings.Contains(lines[1], "9.99") || !strings.Contains(lines[3], "33.98") || !strings.Contains(lines[3], "24000") {
		t.Errorf("%v:\n%s", err, out)
	}
}

func TestLoadBalancerCreate(t *testing.T) {
	_, sent, err := runLB(t, lbNow, "create", "--name", "shop-lb", "--vpc", lbVPC, "--port", "80", "--port", "443:8443", "--server", srvOne, "--check-path", "/health")
	if err != nil {
		t.Fatal(err)
	}
	want := `POST {"listeners":[{"health_check":{"path":"/health","type":"http"},"port":80},{"health_check":{"path":"/health","type":"http"},"port":443,"target_port":8443}],` +
		`"name":"shop-lb","targets":{"server_ids":["` + srvOne + `"]},"vpc_id":"` + lbVPC + `"}`
	if sent != want {
		t.Errorf("sent\n%s\nwant\n%s", sent, want)
	}
	for _, bad := range [][]string{
		{"create", "--name", "x", "--vpc", lbVPC},
		{"create", "--name", "x", "--vpc", "nope", "--port", "80"},
		{"create", "--name", "x", "--vpc", lbVPC, "--port", "http"},
		{"create", "--name", "x", "--vpc", lbVPC, "--port", "80", "--server", srvOne, "--tag", tagOne},
		{"create", "--name", "x", "--port", "80"},
		{"create", "--name", "x", "--vpc", lbVPC, "--new-vpc", "shop", "--port", "80"},
		{"create", "--name", "x", "--vpc", lbVPC, "--new-vpc-cidr", "10.20.0.0/24", "--port", "80"},
		{"create", "--name", "x", "--vpc", lbVPC, "--port", "80", "--size", "huge"},
		{"create", "--name", "x", "--vpc", lbVPC, "--port", "80", "--standby-region", "eu-central"},
	} {
		if _, sent, err := runLB(t, lbNow, bad...); err == nil || sent != "" {
			t.Errorf("%v: sent %q, err %v", bad, sent, err)
		}
	}
}

func TestLoadBalancerCreateWithNewVPC(t *testing.T) {
	_, sent, err := runLB(t, lbNow, "create", "--name", "shop-lb", "--new-vpc", "shop", "--new-vpc-cidr", "10.20.0.0/24", "--size", "medium", "--ha",
		"--port", "80", "--server", srvOne, "--server", srvTwo, "--standby-region", "eu-central")
	want := `POST {"ha_enabled":true,"listeners":[{"port":80}],"name":"shop-lb","new_vpc":{"cidr":"10.20.0.0/24","name":"shop"},"size":"medium",` +
		`"targets":{"server_ids":["` + srvOne + `","` + srvTwo + `"],"standby_region":"eu-central"}}`
	if err != nil || sent != want {
		t.Errorf("%v sent\n%s\nwant\n%s", err, sent, want)
	}
	flagProjectID = lbVPC
	defer func() { flagProjectID = "" }()
	if _, sent, err = runLB(t, lbNow, "create", "--name", "shop-lb", "--new-vpc", "shop", "--port", "80"); err != nil || !strings.Contains(sent, `"new_vpc":{"name":"shop","project_id":"`+lbVPC+`"}`) {
		t.Errorf("project: %v %s", err, sent)
	}
	if _, sent, err = runLB(t, lbNow, "create", "--name", "x", "--new-vpc", "shop", "--region", "eu-central", "--port", "80"); err != nil || !strings.Contains(sent, `"region":"eu-central"`) {
		t.Errorf("region: %v %s", err, sent)
	}
	if _, sent, err = runLB(t, lbNow, "create", "--name", "x", "--vpc", lbVPC, "--port", "80", "--server", srvOne, "--connect-servers"); err != nil || !strings.Contains(sent, `"connect_servers":true`) {
		t.Errorf("connect: %v %s", err, sent)
	}
}

// A change that costs more asks first; the test has no terminal, so nobody says yes.
func TestLoadBalancerSize(t *testing.T) {
	in, _ := os.Open(os.DevNull)
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old; _ = in.Close() }()

	out, sent, err := runLB(t, lbNow, "update", lbID, "--size", "medium", "--ha", "on")
	if err != nil || sent != "" || !strings.Contains(out, "$33.98 a month from now on (now $9.99)") || !strings.Contains(out, "medium with a backup gateway") ||
		!strings.Contains(out, "rest of the period is paid at once") {
		t.Errorf("asked: %v sent %q\n%s", err, sent, out)
	}
	hourly := strings.Replace(lbNow, `"billing_type":"subscription"`, `"billing_type":"payg"`, 1)
	if out, _, _ = runLB(t, hourly, "update", lbID, "--size", "medium"); !strings.Contains(out, "billed by the hour") || strings.Contains(out, "rest of the period") {
		t.Errorf("by the hour: %s", out)
	}
	if _, sent, err = runLB(t, lbNow, "update", lbID, "--size", "medium", "--ha", "on", "--force"); err != nil || sent != `{"ha_enabled":true,"size":"medium"}` {
		t.Errorf("force: %v %s", err, sent)
	}
	big := strings.NewReplacer(`"size":"small","ha_enabled":false`, `"size":"medium","ha_enabled":true`, `"price_per_month":9.99`, `"price_per_month":33.98`).Replace(lbNow)
	if out, sent, err = runLB(t, big, "update", lbID, "--ha", "off"); err != nil || sent != `{"ha_enabled":false}` || strings.Contains(out, "[y/N]") {
		t.Errorf("cheaper: %v %s\n%s", err, sent, out)
	}
	for _, bad := range [][]string{{"--size", "huge"}, {"--ha", "maybe"}, {"--size", "large"}} { // large is not on sale here
		if _, sent, err = runLB(t, lbNow, append([]string{"update", lbID}, bad...)...); err == nil || sent != "" {
			t.Errorf("%v: %v %s", bad, err, sent)
		}
	}
}

// A port that stays keeps its settings: adding 443 must not open 5432 to everyone.
func TestLoadBalancerUpdateKeepsSettings(t *testing.T) {
	_, sent, err := runLB(t, lbNow, "update", lbID, "--port", "5432", "--port", "443")
	if err != nil {
		t.Fatal(err)
	}
	ls := sentListeners(t, sent)
	if len(ls) != 2 || listenerAllow(ls[0]) != "198.51.100.0/24" || listenerBalance(ls[0]) != "leastconn" || !*ls[0].ProxyProtocol || listenerAllow(ls[1]) != "everyone" {
		t.Errorf("sent %s", sent)
	}
	if strings.Contains(sent, "targets") || strings.Contains(sent, `"name"`) {
		t.Errorf("only the ports change: %s", sent)
	}

	_, sent, err = runLB(t, lbNow, "update", lbID, "--allow", "203.0.113.7,203.0.113.8")
	ls = sentListeners(t, sent)
	if err != nil || len(ls) != 2 || listenerAllow(ls[0]) != "203.0.113.7, 203.0.113.8" || listenerAllow(ls[1]) != "203.0.113.7, 203.0.113.8" {
		t.Errorf("allow: %v %s", err, sent)
	}
	if _, sent, err = runLB(t, lbNow, "update", lbID, "--allow", ""); err != nil || !strings.Contains(sent, `"allowed_cidrs":[]`) || strings.Contains(sent, "198.51") {
		t.Errorf("allow everyone: %v %s", err, sent)
	}
	if _, sent, err = runLB(t, lbNow, "update", lbID, "--check", "tcp"); err != nil || strings.Contains(sent, "/health") {
		t.Errorf("a TCP check has no path: %v %s", err, sent)
	}
	if _, sent, err = runLB(t, lbNow, "update", lbID); err == nil || sent != "" {
		t.Errorf("nothing to change: %v %s", err, sent)
	}
}

func TestLoadBalancerServers(t *testing.T) {
	// The one that left the VPC goes with the change, or the API would refuse it.
	_, sent, err := runLB(t, lbNow, "add-server", lbID, srvTwo, srvOne)
	if want := `{"targets":{"server_ids":["` + srvOne + `","` + srvTwo + `"]}}`; err != nil || sent != want {
		t.Errorf("add: %v\n%s\nwant %s", err, sent, want)
	}
	if _, sent, err = runLB(t, lbNow, "remove-server", lbID, srvOne); err != nil || sent != `{"targets":{"server_ids":[]}}` {
		t.Errorf("remove: %v %s", err, sent)
	}
	if _, _, err = runLB(t, lbNow, "remove-server", lbID, srvOld); err != nil {
		t.Errorf("one that left can be removed: %v", err)
	}
	if _, sent, err = runLB(t, lbNow, "remove-server", lbID, srvTwo); err == nil || sent != "" {
		t.Errorf("not a target: %v %s", err, sent)
	}
	byTag := strings.Replace(lbNow, `"tag_id":""`, `"tag_id":"`+tagOne+`"`, 1)
	if _, sent, err = runLB(t, byTag, "add-server", lbID, srvTwo); err == nil || sent != "" {
		t.Errorf("by tag: %v %s", err, sent)
	}
	if _, sent, err = runLB(t, lbNow, "add-server", lbID, srvTwo, "--connect-servers"); err != nil || !strings.HasPrefix(sent, `{"connect_servers":true,`) {
		t.Errorf("connect: %v %s", err, sent)
	}
}

// The API replaces all targets at once, so a change of one part carries the rest.
func TestLoadBalancerTargetsKeepTheRest(t *testing.T) {
	standby := strings.Replace(lbNow, `"tag_id":""`, `"tag_id":"","standby_region":"eu-central"`, 1)
	for want, args := range map[string][]string{
		`{"targets":{"server_ids":["` + srvOne + `","` + srvTwo + `"],"standby_region":"eu-central"}}`: {"add-server", lbID, srvTwo},
		`{"targets":{"server_ids":["` + srvTwo + `"],"standby_region":"eu-central"}}`:                  {"update", lbID, "--server", srvTwo},
		`{"targets":{"standby_region":"eu-central","tag_id":"` + tagOne + `"}}`:                        {"update", lbID, "--tag", tagOne},
		`{"targets":{"server_ids":["` + srvOne + `"],"standby_region":""}}`:                            {"update", lbID, "--standby-region", ""},
		// Puts the one that left back in.
		`{"connect_servers":true,"targets":{"server_ids":["` + srvOne + `","` + srvOld + `"],"standby_region":"eu-central"}}`: {"update", lbID, "--connect-servers"},
	} {
		if _, sent, err := runLB(t, standby, args...); err != nil || sent != want {
			t.Errorf("%v: %v\n%s\nwant %s", args, err, sent, want)
		}
	}

	// srvOld is still joining: it stays, and the API must hear that it may join.
	joining := strings.Replace(lbNow, `"connecting_server_ids":[]`, `"connecting_server_ids":["`+srvOld+`"]`, 1)
	if _, sent, err := runLB(t, joining, "update", lbID, "--standby-region", "eu-central"); err != nil ||
		sent != `{"connect_servers":true,"targets":{"server_ids":["`+srvOne+`","`+srvOld+`"],"standby_region":"eu-central"}}` {
		t.Errorf("joining: %v %s", err, sent)
	}
	// A new one does not slip in with it.
	if _, sent, err := runLB(t, joining, "add-server", lbID, srvTwo); err != nil || strings.Contains(sent, "connect_servers") {
		t.Errorf("unasked: %v %s", err, sent)
	}
}

// lbHTTPS is lbNow with HTTPS on 443, a rule, and two domains, one of them without a certificate yet.
var lbHTTPS = strings.NewReplacer(
	`"listeners":[`, `"domains":["example.com","shop.example.com"],"domain_states":[`+
		`{"domain":"example.com","status":"active","detail":"","expires_at":"2027-03-31T10:00:00Z"},`+
		`{"domain":"shop.example.com","status":"waiting","detail":"Point this domain to 203.0.113.24 with an A record.","expires_at":null}],`+
		`"listeners":[{"port":443,"protocol":"https","target_port":80,"balance":"roundrobin","proxy_protocol":false,"allowed_cidrs":[],"sticky":true,`+
		`"rules":[{"domain":"shop.example.com","path":"/api","target_port":8080,"server_ids":["`+srvTwo+`"]}],"health_check":{"type":"tcp","path":"","interval_s":2,"fall":3,"rise":2}},`,
	`"target_states":[`, `"target_states":[{"server_id":"`+srvTwo+`","name":"api-01","address":"10.20.0.5","port":443,"target_port":8080,"rule":1,"state":"up","reason":""},`,
).Replace(lbNow)

func TestLoadBalancerHTTPS(t *testing.T) {
	_, sent, err := runLB(t, lbNow, "create", "--name", "shop-lb", "--vpc", lbVPC, "--port", "443/https", "--port", "80/HTTP", "--port", "5432", "--sticky",
		"--domain", "example.com", "--domain", "www.example.com")
	want := `POST {"domains":["example.com","www.example.com"],"listeners":[{"port":443,"protocol":"https","sticky":true},{"port":80,"protocol":"http","sticky":true},{"port":5432}],` +
		`"name":"shop-lb","vpc_id":"` + lbVPC + `"}`
	if err != nil || sent != want {
		t.Errorf("create: %v\n%s\nwant\n%s", err, sent, want)
	}
	for _, bad := range [][]string{{"--port", "443/tls"}, {"--port", "443/"}, {"--port", "443", "--sticky"}} {
		if _, sent, err := runLB(t, lbNow, append([]string{"create", "--name", "x", "--vpc", lbVPC}, bad...)...); err == nil || sent != "" {
			t.Errorf("%v: sent %q, err %v", bad, sent, err)
		}
	}

	out, _, err := runLB(t, lbHTTPS, "get", lbID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2027-03-31", "waiting", "Point this domain to 203.0.113.24", "443 rule 1", "/api", "8080", srvTwo, "the first that fits wins"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if out, _, err = runLB(t, lbHTTPS, "list"); err != nil || !strings.Contains(out, "443:80/https, 80, 5432") {
		t.Errorf("list %v:\n%s", err, out)
	}
	if out, _, _ = runLB(t, lbNow, "get", lbID); strings.Contains(out, "Domains:") || strings.Contains(out, "Rules") {
		t.Errorf("a load balancer without them shows no empty tables:\n%s", out)
	}
}

// A port keeps its settings while its type stays. Between TCP and HTTPS the servers' port was for the other type.
func TestLoadBalancerChangeProtocol(t *testing.T) {
	_, sent, err := runLB(t, lbNow, "update", lbID, "--port", "80/http", "--port", "5432", "--port", "443/https", "--domain", "example.com")
	ls := sentListeners(t, sent)
	if err != nil || len(ls) != 3 || listenerProtocol(ls[0]) != "http" || intValue(ls[0].TargetPort) != 80 || listenerProtocol(ls[1]) != "tcp" || listenerAllow(ls[1]) != "198.51.100.0/24" ||
		listenerProtocol(ls[2]) != "https" || !strings.Contains(sent, `"domains":["example.com"]`) {
		t.Errorf("on: %v %s", err, sent)
	}
	_, sent, err = runLB(t, lbHTTPS, "update", lbID, "--port", "443", "--check-path", "/health")
	if ls = sentListeners(t, sent); err != nil || listenerProtocol(ls[0]) != "https" || intValue(ls[0].TargetPort) != 80 || !*ls[0].Sticky || len(listenerRules(ls[0])) != 1 {
		t.Errorf("kept: %v %s", err, sent)
	}
	_, sent, err = runLB(t, lbHTTPS, "update", lbID, "--port", "443/tcp", "--domain", "")
	if ls = sentListeners(t, sent); err != nil || listenerProtocol(ls[0]) != "tcp" || ls[0].TargetPort != nil || ls[0].Sticky != nil || ls[0].Rules != nil || !strings.Contains(sent, `"domains":[]`) {
		t.Errorf("off: %v %s", err, sent)
	}
	_, sent, err = runLB(t, lbHTTPS, "update", lbID, "--sticky=false")
	if ls = sentListeners(t, sent); err != nil || *ls[0].Sticky || ls[1].Sticky != nil {
		t.Errorf("sticky off: %v %s", err, sent)
	}
}

// TCP and HTTP servers both get plain traffic, so their port stays. PROXY protocol is for TCP only.
func TestLoadBalancerProtocolKeepsServerPort(t *testing.T) {
	now := `{"id":"` + lbID + `","listeners":[{"port":80,"target_port":8080,"protocol":"tcp","proxy_protocol":true}]}`
	_, sent, err := runLB(t, now, "update", lbID, "--port", "80/http")
	if ls := sentListeners(t, sent); err != nil || listenerProtocol(ls[0]) != "http" || intValue(ls[0].TargetPort) != 8080 || ls[0].ProxyProtocol != nil {
		t.Errorf("%v %s", err, sent)
	}
}

func TestLoadBalancerDomains(t *testing.T) {
	if _, sent, err := runLB(t, lbHTTPS, "add-domain", lbID, "WWW.example.com.", "example.com"); err != nil || sent != `{"domains":["example.com","shop.example.com","www.example.com"]}` {
		t.Errorf("add: %v %s", err, sent)
	}
	if _, sent, err := runLB(t, lbHTTPS, "remove-domain", lbID, "example.com"); err != nil || sent != `{"domains":["shop.example.com"]}` {
		t.Errorf("remove: %v %s", err, sent)
	}
	for _, d := range []string{"shop.example.com", "other.example.com"} { // a rule uses the first, the second is not there
		if _, sent, err := runLB(t, lbHTTPS, "remove-domain", lbID, d); err == nil || sent != "" || !strings.Contains(err.Error(), d) {
			t.Errorf("%s: %v %s", d, err, sent)
		}
	}
}

func TestLoadBalancerListenersFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ports.json")
	write := func(s string) {
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`[{"port":80},{"port":5432,"allowed_cidrs":["198.51.100.0/24"]}]`)
	_, sent, err := runLB(t, lbNow, "update", lbID, "--listeners-file", file)
	if want := `{"listeners":[{"port":80},{"allowed_cidrs":["198.51.100.0/24"],"port":5432}]}`; err != nil || sent != want {
		t.Errorf("%v %s", err, sent)
	}
	write(`[{"port":5432,"allowed_cidr":["198.51.100.0/24"]}]`) // misspelt
	if _, sent, err := runLB(t, lbNow, "update", lbID, "--listeners-file", file); err == nil || sent != "" {
		t.Errorf("a misspelt field is refused: %v %s", err, sent)
	}
	if _, _, err := runLB(t, lbNow, "update", lbID, "--listeners-file", file, "--port", "80"); err == nil {
		t.Error("a file and --port together are refused")
	}
}

func TestLoadBalancerDelete(t *testing.T) {
	if _, sent, err := runLB(t, lbNow, "delete", lbID, "--force"); err != nil || !strings.HasPrefix(sent, "DELETE") {
		t.Errorf("%v %s", err, sent)
	}
}

func TestLoadBalancerChangeIP(t *testing.T) {
	const ip = "7c0b6a0e-0a53-4b0e-8d53-0d9f0a3c1b77"
	_, sent, err := runLBCmd(t, newLoadBalancerChangeIPCmd(), lbNow, lbID, "--ip", ip, "--force")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(sent) != `POST {"ip_id":"`+ip+`","server_gets":"new_address"}` {
		t.Errorf("sent %s", sent)
	}
	if _, _, err := runLBCmd(t, newLoadBalancerChangeIPCmd(), lbNow, lbID, "--ip", ip, "--server-gets", "old", "--force"); err == nil {
		t.Error("--server-gets old was taken")
	}
}

func TestChangeIPQuestion(t *testing.T) {
	lb := &raff.LoadBalancer{Name: "shop-lb", PublicIP: "203.0.113.24"}
	q := changeIPQuestion(lb, &raff.FloatingIP{IPAddress: "203.0.113.42", Status: spec.FloatingIPStatusInUse}, false)
	if q != "Give shop-lb the address 203.0.113.42 instead of 203.0.113.24? The server that has 203.0.113.42 gets another address, and some visitors may wait up to 20 seconds while it moves. 203.0.113.24 does not come back. [y/N]: " {
		t.Error(q)
	}
	lb.PublicIPReserved = raff.Bool(true)
	if q := changeIPQuestion(lb, &raff.FloatingIP{IPAddress: "203.0.113.42", Status: spec.FloatingIPStatusFree}, false); q != "Give shop-lb the address 203.0.113.42 instead of 203.0.113.24? [y/N]: " {
		t.Error(q)
	}
}

func TestLoadBalancerAddress(t *testing.T) {
	step := spec.LoadBalancerAddressChangeStep("moving")
	for want, lb := range map[string]*raff.LoadBalancer{
		"203.0.113.24":            {PublicIP: "203.0.113.24"},
		"203.0.113.24 (reserved)": {PublicIP: "203.0.113.24", PublicIPReserved: raff.Bool(true)},
		"203.0.113.24, changing from 203.0.113.24 to 203.0.113.42: moving": {PublicIP: "203.0.113.24",
			AddressChange: &raff.LoadBalancerAddressChange{OldAddress: raff.String("203.0.113.24"), Address: raff.String("203.0.113.42"), Step: &step}},
		"203.0.113.24, changing from 203.0.113.24 to 203.0.113.42: moving. None is free.": {PublicIP: "203.0.113.24", AddressError: raff.String("None is free."),
			AddressChange: &raff.LoadBalancerAddressChange{OldAddress: raff.String("203.0.113.24"), Address: raff.String("203.0.113.42"), Step: &step}},
		"203.0.113.24. The last change was given up: Not in time.": {PublicIP: "203.0.113.24", AddressError: raff.String("Not in time.")},
	} {
		if got := loadBalancerAddress(lb); got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
}
