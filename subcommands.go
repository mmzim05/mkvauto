package main

import (
	"fmt"
	"os"
)

// subcommand is a `mkvauto NAME ARGS` that runs instead of the app.
type subcommand struct {
	name string
	// label starts its error line.
	label string
	// minArgs is how many arguments it needs to be taken as that command.
	minArgs int
	run     func(args []string) error
}

// subcommands lists the programs the app starts itself in a session of
// its own, and the tools that share its code. A new one is a new entry.
var subcommands = []subcommand{
	{"worker", "Worker", 0, runWorker},
	{"upload", "Upload", 0, runUpload},
	{"recover", "Recover", 0, runRecover},
	{"clips", "Clips", 1, runClips},
	{"analyze", "Analyze", 1, runAnalyze},
	{"scenes", "Scenes", 2, runScenes},
	{"sweep", "Sweep", 2, runSweep},
	{"tune", "Tune", 2, runTune},
}

// runSubcommand runs the subcommand args names and reports whether there
// was one; a failed one ends the program.
func runSubcommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, command := range subcommands {
		if command.name != args[0] || len(args)-1 < command.minArgs {
			continue
		}
		if err := command.run(args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", command.label, err)
			os.Exit(1)
		}
		return true
	}
	return false
}
