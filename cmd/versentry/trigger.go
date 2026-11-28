package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/spf13/cobra"
)

// procRoot and sendSignal are replaced in tests.
var (
	procRoot   = "/proc"
	sendSignal = func(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) }
)

// newTriggerCmd starts a check in a running `versentry run` from inside its
// container: `docker exec versentry versentry trigger`. It replaces
// `docker kill --signal=SIGUSR1`, which Docker treats as a manual stop
// (HasBeenManuallyStopped): a container with restart: unless-stopped is then
// not started again after a reboot or a Docker restart.
func newTriggerCmd() *cobra.Command {
	var full bool
	var pid int
	cmd := &cobra.Command{
		Use:   "trigger",
		Short: "Start a check in the running `versentry run` (docker exec versentry versentry trigger)",
		Long: "Sends SIGUSR1 (scheduled check: state, heartbeat) or, with --full, SIGUSR2\n" +
			"(full check: every update to every notifier, no state) to `versentry run`.\n" +
			"In the container the run process is PID 1, the default. Use this instead of\n" +
			"`docker kill --signal=…`: Docker marks a killed container as manually stopped,\n" +
			"so restart: unless-stopped no longer brings it back after a reboot.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkVersentryRun(pid); err != nil {
				return err
			}
			sig, what := syscall.SIGUSR1, "scheduled check (SIGUSR1)"
			if full {
				sig, what = syscall.SIGUSR2, "full check (SIGUSR2)"
			}
			if err := sendSignal(pid, sig); err != nil {
				return fmt.Errorf("signal pid %d: %w", pid, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "requested %s from versentry run (pid %d); see its log\n", what, pid)
			return nil
		},
	}
	cmd.Flags().BoolVar(&full, "full", false, "full check without state (SIGUSR2) instead of a scheduled one (SIGUSR1)")
	cmd.Flags().IntVar(&pid, "pid", 1, "PID of `versentry run` (1 inside the container)")
	return cmd
}

// checkVersentryRun refuses to signal anything but `versentry run`: outside a
// container PID 1 is init, and SIGUSR1/SIGUSR2 mean something else to it.
func checkVersentryRun(pid int) error {
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return fmt.Errorf("pid %d: cannot read its command line (%w); run this inside the versentry container (docker exec versentry versentry trigger) or pass --pid", pid, err)
	}
	args := bytes.Split(bytes.TrimRight(raw, "\x00"), []byte{0})
	if len(args) < 2 || filepath.Base(string(args[0])) != "versentry" || !hasArg(args[1:], "run") {
		return fmt.Errorf("pid %d is not `versentry run`; run this inside the versentry container (docker exec versentry versentry trigger) or pass --pid", pid)
	}
	return nil
}

func hasArg(args [][]byte, want string) bool {
	for _, a := range args {
		if string(a) == want {
			return true
		}
	}
	return false
}
