package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

// adoptConductorSession makes the one live session titled name (or
// conductor-<name>) the conductor name, under the bare title. It never creates
// a session, and refuses when more than one could be meant.
func adoptConductorSession(instances []*session.Instance, name string) (*session.Instance, error) {
	var found []*session.Instance
	for _, inst := range instances {
		if inst == nil || inst.IsArchived() {
			continue
		}
		// A flagged session may be named by its conductor dir alone.
		own := ""
		if inst.IsConductor {
			own = inst.ResolveConductorName()
		}
		if own != "" && own != name {
			if inst.Title == name {
				return nil, fmt.Errorf("session %s already holds the title %q as conductor %q: rename it first", inst.ID, name, own)
			}
			continue
		}
		if own == name ||
			inst.Title == name || inst.Title == session.ConductorSessionTitle(name) {
			found = append(found, inst)
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("no session titled %q or %q that is not archived", name, session.ConductorSessionTitle(name))
	}
	if len(found) > 1 {
		ids := make([]string, len(found))
		for i, inst := range found {
			ids[i] = inst.ID
		}
		return nil, fmt.Errorf("more than one session could be conductor %q (%s): remove or rename all but one", name, strings.Join(ids, ", "))
	}
	inst := found[0]
	if inst.Title != name {
		if _, postCommit, err := session.SetField(inst, session.FieldTitle, name, nil); err != nil {
			return nil, fmt.Errorf("renaming session %s to %q: %w", inst.ID, name, err)
		} else if postCommit != nil {
			postCommit()
		}
	}
	inst.IsConductor = true
	inst.ConductorName = name
	return inst, nil
}

// handleConductorAdopt is `conductor adopt <name>`.
func handleConductorAdopt(profile string, args []string) {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		fmt.Println("Usage: agent-deck [-p profile] conductor adopt <name>")
		fmt.Println()
		fmt.Println("Make the existing session titled <name> or conductor-<name> the conductor <name>,")
		fmt.Println("titled <name>. The conductor must already be set up (conductor setup <name>).")
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			return
		}
		exitCLI(1)
	}
	name := args[0]
	fail := func(err error) {
		fmt.Fprintf(os.Stderr, "Error: adopting conductor %s: %v\n", name, err)
		exitCLI(1)
	}
	if err := session.ValidateConductorName(name); err != nil {
		fail(err)
	}
	meta, err := session.LoadConductorMeta(name)
	if err != nil {
		fail(fmt.Errorf("it is not set up: %w", err))
	}
	resolved := session.GetEffectiveProfile(profile)
	if meta.Profile != "" && session.GetEffectiveProfile(meta.Profile) != resolved {
		fail(fmt.Errorf("it belongs to profile %q, not %q", meta.Profile, resolved))
	}
	storage, instances, groups, err := loadSessionData(resolved)
	if err != nil {
		fail(err)
	}
	inst, err := adoptConductorSession(instances, name)
	if err != nil {
		fail(err)
	}
	if err := saveSessionData(storage, instances, groups); err != nil {
		fail(fmt.Errorf("saving session: %w", err))
	}
	fmt.Printf("Session %s is now conductor %s\n", inst.ID, name)
}
