package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	raff "github.com/rafftechnologies/raff-go"

	"github.com/rafftechnologies/raff-cli/internal/output"
	"github.com/spf13/cobra"
)

// updateWaitTimeout bounds 'raff database maintenance update-now --wait'. The
// backup taken first takes longer on a large database.
const updateWaitTimeout = time.Hour

var weekdays = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

// parseWeekday reads --day: 0 (Sunday) to 6, a day name or its first three
// letters.
func parseWeekday(s string) (int, error) {
	if n, err := strconv.Atoi(s); err == nil {
		if n < 0 || n > 6 {
			return 0, fmt.Errorf("--day must be 0 (Sunday) to 6 (Saturday) or a day name, not %q", s)
		}
		return n, nil
	}
	for i, name := range weekdays {
		if strings.EqualFold(s, name) || strings.EqualFold(s, name[:3]) {
			return i, nil
		}
	}
	return 0, fmt.Errorf("--day must be 0 (Sunday) to 6 (Saturday) or a day name, not %q", s)
}

// describeWindow puts the weekly window in one line, in UTC.
func describeWindow(m *raff.DatabaseMaintenance) string {
	day, hour := raff.IntValue(m.WindowDay), raff.IntValue(m.WindowHour)
	name := strconv.Itoa(day)
	if day >= 0 && day < len(weekdays) {
		name = weekdays[day]
	}
	s := fmt.Sprintf("%s %02d:00 to %02d:00 UTC", name, hour, (hour+1)%24)
	switch {
	case raff.BoolValue(m.WindowRaffOnly):
		return s + ", picked by Raff (free plan: it cannot be changed)"
	case raff.BoolValue(m.WindowAuto):
		return s + ", picked by Raff"
	default:
		return s + ", set by you"
	}
}

// updateStartedBy says in words who started an update.
func updateStartedBy(by string) string {
	switch by {
	case raff.DatabaseUpdateByWindow:
		return "Raff, in the window"
	case raff.DatabaseUpdateByCustomer:
		return "you"
	case raff.DatabaseUpdateByResume:
		return "at resume"
	case raff.DatabaseUpdateBySupport:
		return "Raff support"
	default:
		return by
	}
}

// expectedInterruption is how long an update is expected to refuse connections.
func expectedInterruption(seconds int) string {
	if seconds <= 0 {
		return "none expected"
	}
	return fmt.Sprintf("about %d seconds", seconds)
}

// measuredInterruption is how long an update refused connections, "-" until measured.
func measuredInterruption(ms *int64) string {
	if ms == nil {
		return "-"
	}
	return strconv.FormatFloat(float64(*ms)/1000, 'f', -1, 64) + " s"
}

func formatUpdateTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// printMaintenance prints the window, the planned update and the history.
func printMaintenance(m *raff.DatabaseMaintenance) {
	pairs := [][2]string{{"Window", describeWindow(m)}}
	if u := m.Upcoming; u == nil {
		pairs = append(pairs, [2]string{"Planned update", "none"})
	} else {
		what := raff.StringValue(u.What)
		if raff.StringValue(u.MovesTo) != "" {
			what = "Move to " + what
		}
		if raff.BoolValue(u.Security) {
			what += " (critical security fix)"
		}
		pairs = append(pairs, [2]string{"Planned update", what})
		if note := raff.StringValue(m.UpcomingNote); note != "" {
			pairs = append(pairs, [2]string{"About it", note})
		}
		if raff.StringValue(u.State) == raff.DatabaseUpdateRunning {
			state := "running"
			if step := raff.StringValue(u.StepNote); step != "" {
				state += ": " + step
			}
			pairs = append(pairs, [2]string{"State", state})
		} else {
			pairs = append(pairs, [][2]string{
				{"When", formatUpdateTime(u.ScheduledFor)},
				{"Last date", formatUpdateTime(u.LastDate)},
				{"Postpones left", fmt.Sprintf("%d of 3", raff.IntValue(u.PostponesLeft))},
			}...)
		}
		pairs = append(pairs, [2]string{"Expected interruption", expectedInterruption(raff.IntValue(u.ExpectedSeconds))})
	}
	output.PrintDetail(pairs)

	fmt.Println()
	history := []raff.DatabaseMaintenanceUpdate{}
	if m.History != nil {
		history = *m.History
	}
	if len(history) == 0 {
		fmt.Println("No updates have run yet.")
	} else {
		t := output.NewTable("DATE", "WHAT", "STATE", "INTERRUPTION", "STARTED BY")
		notes := []string{}
		for _, u := range history {
			date := raff.StringValue(u.FinishedAt)
			if date == "" {
				date = raff.StringValue(u.StartedAt)
			}
			state := raff.StringValue(u.State)
			if state == raff.DatabaseUpdateFailed {
				state = "did not go through"
			}
			t.AddRow(date, raff.StringValue(u.What), state, measuredInterruption(u.MeasuredMs), updateStartedBy(raff.StringValue(u.StartedBy)))
			if msg := raff.StringValue(u.Message); msg != "" {
				notes = append(notes, fmt.Sprintf("%s: %s", date, msg))
			}
		}
		t.Flush()
		if len(notes) > 0 {
			fmt.Println()
			for _, n := range notes {
				fmt.Println(n)
			}
		}
	}
	if m.Upgrades != nil && len(*m.Upgrades) > 0 {
		fmt.Println()
		for i := range *m.Upgrades {
			fmt.Println(describeUpgrade(&(*m.Upgrades)[i]))
		}
	}
}

func newDBMaintenanceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "maintenance",
		Short: "Planned updates: the weekly window, postpone, update now",
		Long: `Planned updates of a database to a newer build of its version.

Raff installs security and bug fixes in a weekly one-hour maintenance window,
after a notice. The version stays the same; the database restarts once. Read
the plan, set the window, postpone a planned update (3 times, never past its
last date) or run it now.`,
	}
	cmd.AddCommand(newDBMaintenanceGetCmd())
	cmd.AddCommand(newDBMaintenanceWindowCmd())
	cmd.AddCommand(newDBMaintenancePostponeCmd())
	cmd.AddCommand(newDBMaintenanceUpdateNowCmd())
	return cmd
}

func newDBMaintenanceGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <database-id>",
		Short: "Show the window, the planned update and the updates that ran",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			m, _, err := c.Databases.Maintenance(context.Background(), args[0])
			if err != nil {
				return err
			}
			if printJSONIf(m) {
				return nil
			}
			printMaintenance(m)
			return nil
		},
	}
}

func newDBMaintenanceWindowCmd() *cobra.Command {
	var (
		day  string
		hour int
		auto bool
	)
	cmd := &cobra.Command{
		Use:   "window <database-id>",
		Short: "Set the weekly one-hour maintenance window (UTC), or let Raff pick it",
		Long: `Set the weekly one-hour maintenance window, in UTC, or let Raff pick it
with --auto (the quietest hour of the database's week).

A planned update moves to the first time in the new window after its planned
date. It never moves earlier. On the free plan Raff picks the window and it
cannot be changed.`,
		Example: `  raff database maintenance window a1b2c3d4 --day tuesday --hour 2
  raff database maintenance window a1b2c3d4 --day 2 --hour 2
  raff database maintenance window a1b2c3d4 --auto`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			hasDay, hasHour := cmd.Flags().Changed("day"), cmd.Flags().Changed("hour")
			var dayPtr, hourPtr *int
			switch {
			case auto && (hasDay || hasHour):
				return fmt.Errorf("use --auto alone, or --day with --hour")
			case auto:
			case !hasDay || !hasHour:
				return fmt.Errorf("set --day and --hour together, or --auto to let Raff pick the window")
			default:
				d, err := parseWeekday(day)
				if err != nil {
					return err
				}
				if hour < 0 || hour > 23 {
					return fmt.Errorf("--hour must be 0 to 23 (UTC), not %d", hour)
				}
				dayPtr, hourPtr = &d, &hour
			}
			c, err := newClient()
			if err != nil {
				return err
			}
			m, _, err := c.Databases.SetMaintenanceWindow(context.Background(), args[0], dayPtr, hourPtr)
			if err != nil {
				return err
			}
			if printJSONIf(m) {
				return nil
			}
			msg := "Maintenance window: " + describeWindow(m) + "."
			if u := m.Upcoming; u != nil && raff.StringValue(u.State) == raff.DatabaseUpdateScheduled {
				msg += fmt.Sprintf("\nThe planned update runs at %s.", formatUpdateTime(u.ScheduledFor))
			}
			return printActionMessage(msg)
		},
	}
	cmd.Flags().StringVar(&day, "day", "", "Day of the window: 0 (Sunday) to 6 (Saturday), or a day name")
	cmd.Flags().IntVar(&hour, "hour", 0, "Start hour of the window, 0 to 23 (UTC); the window is one hour")
	cmd.Flags().BoolVar(&auto, "auto", false, "Let Raff pick the window from the database's traffic")
	return cmd
}

func newDBMaintenancePostponeCmd() *cobra.Command {
	var to string
	cmd := &cobra.Command{
		Use:   "postpone <database-id>",
		Short: "Postpone the planned update to the next window or to a time you choose",
		Long: `Postpone the planned update to the next window, a week later (a day later
for a security fix), or with --to to a time you choose: after the planned time
and at least an hour from now. An update can be postponed 3 times and never
past its last date ('raff database maintenance get' shows both).`,
		Example: `  raff database maintenance postpone a1b2c3d4
  raff database maintenance postpone a1b2c3d4 --to 2026-12-20T10:00:00Z`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var toPtr *time.Time
			if to != "" {
				t, err := time.Parse(time.RFC3339, to)
				if err != nil {
					return fmt.Errorf("--to must be RFC 3339, e.g. 2026-12-20T10:00:00Z: %w", err)
				}
				toPtr = &t
			}
			c, err := newClient()
			if err != nil {
				return err
			}
			m, _, err := c.Databases.PostponeUpdate(context.Background(), args[0], toPtr)
			if err != nil {
				return err
			}
			if printJSONIf(m) {
				return nil
			}
			u := m.Upcoming
			if u == nil {
				return printActionMessage("Postponed.")
			}
			return printActionMessage(fmt.Sprintf("%s now runs at %s. Postpones left: %d of 3, last date %s.",
				raff.StringValue(u.What), formatUpdateTime(u.ScheduledFor), raff.IntValue(u.PostponesLeft), formatUpdateTime(u.LastDate)))
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "Time to move the update to, RFC 3339 (leave out for the next window)")
	return cmd
}

func newDBMaintenanceUpdateNowCmd() *cobra.Command {
	var (
		force bool
		wait  bool
	)
	cmd := &cobra.Command{
		Use:   "update-now <database-id>",
		Short: "Run the planned update now instead of in the window",
		Long: `Run the planned update now instead of in the window.

It starts within a minute: a backup first, then a short restart on the new
build. Open connections are closed and your applications reconnect. If the
update cannot complete, the database goes back to the build it ran before by
itself, unchanged.`,
		Example: `  raff database maintenance update-now a1b2c3d4
  raff database maintenance update-now a1b2c3d4 --wait --force`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if !force && !confirm(fmt.Sprintf("Run the planned update of database %s now? A backup is taken first, then the database restarts.", id)) {
				fmt.Println("Aborted.")
				return nil
			}
			c, err := newClient()
			if err != nil {
				return err
			}
			ctx := context.Background()
			m, _, err := c.Databases.UpdateNow(ctx, id)
			if err != nil {
				return err
			}
			if !wait || m.Upcoming == nil || m.Upcoming.ID == nil {
				if printJSONIf(m) {
					return nil
				}
				return printActionMessage(fmt.Sprintf("The update starts within a minute. Follow it with 'raff database maintenance get %s'.", id))
			}
			what := raff.StringValue(m.Upcoming.What)
			fmt.Fprintf(os.Stderr, "Updating %s to %s...\n", id, what)
			waitCtx, cancel := context.WithTimeout(ctx, updateWaitTimeout)
			defer cancel()
			u, err := c.Databases.WaitForUpdate(waitCtx, id, *m.Upcoming.ID)
			var upErr *raff.UpdateError
			switch {
			case errors.As(err, &upErr) && upErr.Message != "":
				return errors.New(upErr.Message)
			case errors.Is(err, context.DeadlineExceeded):
				return fmt.Errorf("still updating after an hour. It goes on without the CLI: follow it with 'raff database maintenance get %s'", id)
			case err != nil:
				return err
			}
			if printJSONIf(u) {
				return nil
			}
			msg := fmt.Sprintf("%s now runs %s.", id, raff.StringValue(u.What))
			switch {
			case u.MeasuredMs == nil:
			case raff.StringValue(u.MovesTo) != "":
				// A move to another version stops writes first; reads go on until the restart.
				msg += fmt.Sprintf(" Writes were stopped for %s.", measuredInterruption(u.MeasuredMs))
			default:
				msg += fmt.Sprintf(" It refused connections for %s.", measuredInterruption(u.MeasuredMs))
			}
			return printActionMessage(msg)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Skip the confirmation prompt")
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait until the update has ended and print the result")
	return cmd
}
