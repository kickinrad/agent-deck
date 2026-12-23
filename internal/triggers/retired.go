package triggers

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// systemctlUser runs one systemctl --user command; tests replace it.
var systemctlUser = func(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...).Output() //nolint:gosec // fixed subcommand; unit names follow "--"
}

// markRetired flags the rows inferred from a systemd unit that this host no
// longer knows (a finished transient unit, or a removed one), asking about all
// of them in one call. A row is kept whenever that cannot be told: a labeled
// sender, another host, no systemctl, or an answer that does not match.
func markRetired(views []View, host string) {
	var at []int
	args := []string{"show", "-p", "LoadState", "--"}
	for i, v := range views {
		// 120 bytes is where cleanName cuts, so such a name may not be whole.
		if v.Kind == KindSystemd && v.Inferred && v.Host == host && v.ID == KindSystemd+":"+v.Source && len(v.Source) < 120 {
			at = append(at, i)
			args = append(args, v.Source+".service")
		}
	}
	if len(at) == 0 {
		return
	}
	out, err := systemctlUser(args...)
	if err != nil {
		return
	}
	// One block per unit, in argument order, separated by a blank line.
	states := strings.Split(strings.TrimSpace(string(out)), "\n\n")
	if len(states) != len(at) {
		return
	}
	for n, i := range at {
		views[i].Retired = states[n] == "LoadState=not-found"
	}
}
