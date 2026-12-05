package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

const maintenanceTestID = "a1b2c3d4"

const maintenanceTestUpcoming = `{"id":412,"from_version":"18.7","to_version":"18.8","what":"PostgreSQL 18.8","state":"scheduled",` +
	`"scheduled_for":"2026-12-13T07:00:00Z","first_date":"2026-12-13T07:00:00Z","last_date":"2026-12-27T07:00:00Z",` +
	`"postponed_count":0,"postpones_left":3,"security":false,"expected_seconds":30,"started_by":"window"}`

const maintenanceTestHistory = `[{"id":305,"what":"PostgreSQL 18.7","state":"done","measured_ms":27400,"started_by":"window",` +
	`"started_at":"2026-11-15T07:00:12Z","finished_at":"2026-11-15T07:04:51Z"},` +
	`{"id":298,"what":"PostgreSQL 18.7","state":"failed","message":"The update could not complete, so your database is back on PostgreSQL 18.6, unchanged.",` +
	`"started_by":"customer","started_at":"2026-11-10T12:00:05Z","finished_at":"2026-11-10T12:03:40Z"}]`

func maintenanceTestBody(window, upcoming, history string) string {
	return `{"success":true,"maintenance":{` + window + `,"upcoming":` + upcoming +
		`,"upcoming_note":"The latest fixes for PostgreSQL 18.","history":` + history + `,"upgrades":[]}}`
}

const maintenanceAutoWindow = `"window_day":0,"window_hour":7,"window_auto":true,"window_raff_only":false`

// fakeMaintenanceAPI answers the maintenance endpoints and records the
// request bodies of the changes.
type fakeMaintenanceAPI struct {
	getBodies  []string // answered in turn; the last one repeats
	postStatus int
	postBody   string
	calls      []string
	bodies     []string
}

func (f *fakeMaintenanceAPI) start(t *testing.T) {
	t.Helper()
	base := "/api/v1/databases/" + maintenanceTestID + "/maintenance"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		b, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base:
			body := f.getBodies[0]
			if len(f.getBodies) > 1 {
				f.getBodies = f.getBodies[1:]
			}
			_, _ = w.Write([]byte(body))
		case (r.Method == http.MethodPut && r.URL.Path == base+"/window") ||
			(r.Method == http.MethodPost && (r.URL.Path == base+"/postpone" || r.URL.Path == base+"/update-now")):
			f.calls = append(f.calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, base))
			f.bodies = append(f.bodies, string(b))
			w.WriteHeader(f.postStatus)
			_, _ = w.Write([]byte(f.postBody))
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
}

// runCmd runs cmd with args and stdin as the answer to a prompt, and
// returns what it printed and its error.
func runCmd(t *testing.T, cmd *cobra.Command, stdin string, args ...string) (string, error) {
	t.Helper()
	inR, inW, _ := os.Pipe()
	_, _ = io.WriteString(inW, stdin)
	_ = inW.Close()
	outR, outW, _ := os.Pipe()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	os.Stdin, os.Stdout = oldIn, oldOut
	_ = outW.Close()
	out, _ := io.ReadAll(outR)
	return string(out), err
}

func TestMaintenanceGetShowsWindowPlanAndHistory(t *testing.T) {
	api := &fakeMaintenanceAPI{getBodies: []string{maintenanceTestBody(maintenanceAutoWindow, maintenanceTestUpcoming, maintenanceTestHistory)}}
	api.start(t)
	out, err := runCmd(t, newDBMaintenanceCmd(), "", "get", maintenanceTestID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	for _, want := range []string{
		"Window:                 Sunday 07:00 to 08:00 UTC, picked by Raff",
		"Planned update:         PostgreSQL 18.8",
		"About it:               The latest fixes for PostgreSQL 18.",
		"When:                   2026-12-13T07:00:00Z",
		"Last date:              2026-12-27T07:00:00Z",
		"Postpones left:         3 of 3",
		"Expected interruption:  about 30 seconds",
		"2026-11-15T07:04:51Z  PostgreSQL 18.7  done                27.4 s        Raff, in the window",
		"2026-11-10T12:03:40Z  PostgreSQL 18.7  did not go through  -             you",
		"2026-11-10T12:03:40Z: The update could not complete, so your database is back on PostgreSQL 18.6, unchanged.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestMaintenanceGetFreePlanAndNothingPlanned(t *testing.T) {
	free := `"window_day":3,"window_hour":23,"window_auto":true,"window_raff_only":true`
	api := &fakeMaintenanceAPI{getBodies: []string{maintenanceTestBody(free, "null", "[]")}}
	api.start(t)
	out, err := runCmd(t, newDBMaintenanceCmd(), "", "get", maintenanceTestID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	for _, want := range []string{
		"Wednesday 23:00 to 00:00 UTC, picked by Raff (free plan: it cannot be changed)",
		"Planned update:  none",
		"No updates have run yet.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestMaintenanceGetRunningShowsTheStep(t *testing.T) {
	running := strings.Replace(maintenanceTestUpcoming, `"state":"scheduled"`, `"state":"running","step_note":"Taking a backup first. Nothing has changed yet."`, 1)
	api := &fakeMaintenanceAPI{getBodies: []string{maintenanceTestBody(maintenanceAutoWindow, running, "[]")}}
	api.start(t)
	out, _ := runCmd(t, newDBMaintenanceCmd(), "", "get", maintenanceTestID)
	if !strings.Contains(out, "running: Taking a backup first. Nothing has changed yet.") || strings.Contains(out, "Postpones left") {
		t.Errorf("output %q", out)
	}
}

func TestUpdateStartedByInWords(t *testing.T) {
	for by, want := range map[string]string{"window": "Raff, in the window", "customer": "you", "resume": "at resume", "support": "Raff support"} {
		if got := updateStartedBy(by); got != want {
			t.Errorf("%s: got %q, want %q", by, got, want)
		}
	}
}

func TestParseWeekday(t *testing.T) {
	for in, want := range map[string]int{"0": 0, "6": 6, "tuesday": 2, "Tue": 2, "SATURDAY": 6} {
		if got, err := parseWeekday(in); err != nil || got != want {
			t.Errorf("%s: got %d %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"7", "-1", "someday"} {
		if _, err := parseWeekday(in); err == nil {
			t.Errorf("%s: want an error", in)
		}
	}
}

func TestMaintenanceWindowSetsDayAndHour(t *testing.T) {
	own := `"window_day":2,"window_hour":2,"window_auto":false,"window_raff_only":false`
	api := &fakeMaintenanceAPI{postStatus: http.StatusOK, postBody: maintenanceTestBody(own, maintenanceTestUpcoming, "[]")}
	api.start(t)
	out, err := runCmd(t, newDBMaintenanceCmd(), "", "window", maintenanceTestID, "--day", "tuesday", "--hour", "2")
	if err != nil {
		t.Fatalf("window: %v", err)
	}
	var body map[string]any
	_ = json.Unmarshal([]byte(api.bodies[0]), &body)
	if body["day"] != float64(2) || body["hour"] != float64(2) || body["auto"] != nil {
		t.Errorf("body %s", api.bodies[0])
	}
	want := "Maintenance window: Tuesday 02:00 to 03:00 UTC, set by you.\nThe planned update runs at 2026-12-13T07:00:00Z."
	if !strings.Contains(out, want) {
		t.Errorf("output %q, want %q", out, want)
	}
}

func TestMaintenanceWindowAuto(t *testing.T) {
	api := &fakeMaintenanceAPI{postStatus: http.StatusOK, postBody: maintenanceTestBody(maintenanceAutoWindow, "null", "[]")}
	api.start(t)
	out, err := runCmd(t, newDBMaintenanceCmd(), "", "window", maintenanceTestID, "--auto")
	if err != nil || !strings.Contains(api.bodies[0], `"auto":true`) || !strings.Contains(out, "Sunday 07:00 to 08:00 UTC, picked by Raff.") {
		t.Errorf("err %v, body %s, output %q", err, api.bodies, out)
	}
}

func TestMaintenanceWindowFlagsChecked(t *testing.T) {
	cases := map[string][]string{
		"set --day and --hour together, or --auto to let Raff pick the window": {"--day", "2"},
		"use --auto alone, or --day with --hour":                               {"--auto", "--hour", "3"},
		"--hour must be 0 to 23 (UTC), not 24":                                 {"--day", "1", "--hour", "24"},
	}
	for want, flags := range cases {
		api := &fakeMaintenanceAPI{}
		api.start(t)
		_, err := runCmd(t, newDBMaintenanceCmd(), "", append([]string{"window", maintenanceTestID}, flags...)...)
		if err == nil || err.Error() != want {
			t.Errorf("%v: error %v, want %q", flags, err, want)
		}
		if len(api.calls) != 0 {
			t.Errorf("%v: called the API", flags)
		}
	}
}

// The free plan's refusal is the API's own sentence.
func TestMaintenanceWindowFreePlanRefusal(t *testing.T) {
	const refusal = "The maintenance window of a free database is picked by Raff and cannot be changed."
	api := &fakeMaintenanceAPI{postStatus: http.StatusBadRequest, postBody: `{"success":false,"error":"` + refusal + `"}`}
	api.start(t)
	_, err := runCmd(t, newDBMaintenanceCmd(), "", "window", maintenanceTestID, "--day", "2", "--hour", "2")
	if err == nil || !strings.Contains(err.Error(), refusal) {
		t.Errorf("error %v, want the API message", err)
	}
}

func TestMaintenancePostpone(t *testing.T) {
	moved := strings.NewReplacer(`"scheduled_for":"2026-12-13T07:00:00Z"`, `"scheduled_for":"2026-12-20T10:00:00Z"`, `"postpones_left":3`, `"postpones_left":2`).Replace(maintenanceTestUpcoming)
	api := &fakeMaintenanceAPI{postStatus: http.StatusOK, postBody: maintenanceTestBody(maintenanceAutoWindow, moved, "[]")}
	api.start(t)
	out, err := runCmd(t, newDBMaintenanceCmd(), "", "postpone", maintenanceTestID, "--to", "2026-12-20T10:00:00Z")
	if err != nil || !strings.Contains(api.bodies[0], `"to":"2026-12-20T10:00:00Z"`) {
		t.Fatalf("err %v, body %v", err, api.bodies)
	}
	want := "PostgreSQL 18.8 now runs at 2026-12-20T10:00:00Z. Postpones left: 2 of 3, last date 2026-12-27T07:00:00Z."
	if !strings.Contains(out, want) {
		t.Errorf("output %q, want %q", out, want)
	}
}

func TestMaintenancePostponeToNextWindowSendsNoTime(t *testing.T) {
	api := &fakeMaintenanceAPI{postStatus: http.StatusOK, postBody: maintenanceTestBody(maintenanceAutoWindow, maintenanceTestUpcoming, "[]")}
	api.start(t)
	if _, err := runCmd(t, newDBMaintenanceCmd(), "", "postpone", maintenanceTestID); err != nil {
		t.Fatalf("postpone: %v", err)
	}
	if strings.Contains(api.bodies[0], `"to"`) {
		t.Errorf("body %s, want no time", api.bodies[0])
	}
}

func TestMaintenancePostponeBadTime(t *testing.T) {
	api := &fakeMaintenanceAPI{}
	api.start(t)
	_, err := runCmd(t, newDBMaintenanceCmd(), "", "postpone", maintenanceTestID, "--to", "next week")
	if err == nil || !strings.HasPrefix(err.Error(), "--to must be RFC 3339") || len(api.calls) != 0 {
		t.Errorf("error %v, calls %v", err, api.calls)
	}
}

func TestMaintenanceUpdateNowDeclinedDoesNothing(t *testing.T) {
	api := &fakeMaintenanceAPI{}
	api.start(t)
	out, err := runCmd(t, newDBMaintenanceCmd(), "n\n", "update-now", maintenanceTestID)
	if err != nil || !strings.Contains(out, "Aborted.") || len(api.calls) != 0 {
		t.Errorf("err %v, calls %v, output %q", err, api.calls, out)
	}
}

func TestMaintenanceUpdateNowWithoutWait(t *testing.T) {
	api := &fakeMaintenanceAPI{postStatus: http.StatusOK, postBody: maintenanceTestBody(maintenanceAutoWindow, maintenanceTestUpcoming, "[]")}
	api.start(t)
	out, err := runCmd(t, newDBMaintenanceCmd(), "y\n", "update-now", maintenanceTestID)
	want := "The update starts within a minute. Follow it with 'raff database maintenance get " + maintenanceTestID + "'."
	if err != nil || !strings.Contains(out, want) || len(api.calls) != 1 || api.calls[0] != "POST /update-now" {
		t.Errorf("err %v, calls %v, output %q", err, api.calls, out)
	}
}

func TestMaintenanceUpdateNowWaitSucceeds(t *testing.T) {
	running := strings.Replace(maintenanceTestUpcoming, `"state":"scheduled"`, `"state":"running"`, 1)
	done := `[{"id":412,"what":"PostgreSQL 18.8","state":"done","measured_ms":28100,"started_by":"customer","finished_at":"2026-12-04T12:04:00Z"}]`
	api := &fakeMaintenanceAPI{
		postStatus: http.StatusOK,
		postBody:   maintenanceTestBody(maintenanceAutoWindow, maintenanceTestUpcoming, "[]"),
		getBodies:  []string{maintenanceTestBody(maintenanceAutoWindow, running, "[]"), maintenanceTestBody(maintenanceAutoWindow, "null", done)},
	}
	api.start(t)
	out, err := runCmd(t, newDBMaintenanceCmd(), "", "update-now", maintenanceTestID, "--wait", "--force")
	want := maintenanceTestID + " now runs PostgreSQL 18.8. It refused connections for 28.1 s."
	if err != nil || !strings.Contains(out, want) {
		t.Errorf("err %v, output %q, want %q", err, out, want)
	}
}

// A move to another version (MySQL 8.0 to 8.4) is named as a move, and its
// measured time is the time writes were stopped.
func TestMaintenanceMoveToAnotherVersion(t *testing.T) {
	planned := `{"id":52,"what":"MySQL 8.4","moves_to":"8.4","state":"scheduled","scheduled_for":"2026-12-18T01:00:00Z","last_date":"2027-01-01T01:00:00Z","postpones_left":3,"expected_seconds":45}`
	running := strings.Replace(planned, `"state":"scheduled"`, `"state":"running"`, 1)
	done := `[{"id":52,"what":"MySQL 8.4","moves_to":"8.4","state":"done","measured_ms":29743,"started_by":"customer","finished_at":"2026-12-05T13:59:12Z"}]`
	api := &fakeMaintenanceAPI{
		postStatus: http.StatusOK,
		postBody:   maintenanceTestBody(maintenanceAutoWindow, planned, "[]"),
		getBodies:  []string{maintenanceTestBody(maintenanceAutoWindow, planned, "[]"), maintenanceTestBody(maintenanceAutoWindow, running, "[]"), maintenanceTestBody(maintenanceAutoWindow, "null", done)},
	}
	api.start(t)
	out, err := runCmd(t, newDBMaintenanceCmd(), "", "get", maintenanceTestID)
	if err != nil || !strings.Contains(out, "Move to MySQL 8.4") {
		t.Errorf("err %v, output %q, want the move named", err, out)
	}
	out, err = runCmd(t, newDBMaintenanceCmd(), "", "update-now", maintenanceTestID, "--wait", "--force")
	want := maintenanceTestID + " now runs MySQL 8.4. Writes were stopped for 29.743 s."
	if err != nil || !strings.Contains(out, want) {
		t.Errorf("err %v, output %q, want %q", err, out, want)
	}
}

func TestMaintenanceUpdateNowWaitFailedPrintsTheReason(t *testing.T) {
	const reason = "The update could not complete, so your database is back on PostgreSQL 18.7, unchanged."
	failed := `[{"id":412,"what":"PostgreSQL 18.8","state":"failed","message":"` + reason + `","started_by":"customer"}]`
	api := &fakeMaintenanceAPI{
		postStatus: http.StatusOK,
		postBody:   maintenanceTestBody(maintenanceAutoWindow, maintenanceTestUpcoming, "[]"),
		getBodies:  []string{maintenanceTestBody(maintenanceAutoWindow, "null", failed)},
	}
	api.start(t)
	_, err := runCmd(t, newDBMaintenanceCmd(), "", "update-now", maintenanceTestID, "--wait", "--force")
	if err == nil || err.Error() != reason {
		t.Errorf("error %v, want %q", err, reason)
	}
}

func TestMaintenanceUpdateNowRefusalKeepsTheAPIMessage(t *testing.T) {
	const refusal = "No update is planned for this database."
	api := &fakeMaintenanceAPI{postStatus: http.StatusPreconditionFailed, postBody: `{"success":false,"error":"` + refusal + `"}`}
	api.start(t)
	_, err := runCmd(t, newDBMaintenanceCmd(), "", "update-now", maintenanceTestID, "--force")
	if err == nil || !strings.Contains(err.Error(), refusal) {
		t.Errorf("error %v, want the API message", err)
	}
}
