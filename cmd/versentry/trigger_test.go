package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// fakeProc writes /proc/<pid>/cmdline under a temp root.
func fakeProc(t *testing.T, cmdlines map[int]string) {
	t.Helper()
	root := t.TempDir()
	for pid, cl := range cmdlines {
		dir := filepath.Join(root, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cl), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = old })
}

func recordSignals(t *testing.T) *[]syscall.Signal {
	t.Helper()
	var got []syscall.Signal
	old := sendSignal
	sendSignal = func(pid int, sig syscall.Signal) error { got = append(got, sig); return nil }
	t.Cleanup(func() { sendSignal = old })
	return &got
}

func runTrigger(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newTriggerCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestTriggerSignalsRun(t *testing.T) {
	fakeProc(t, map[int]string{1: "/usr/local/bin/versentry\x00run\x00", 7: "/usr/local/bin/versentry\x00-c\x00/etc/v.yaml\x00run\x00"})
	got := recordSignals(t)

	if out, err := runTrigger(t); err != nil || !strings.Contains(out, "scheduled check (SIGUSR1)") {
		t.Fatalf("default: %q, %v", out, err)
	}
	if _, err := runTrigger(t, "--full"); err != nil {
		t.Fatal(err)
	}
	if _, err := runTrigger(t, "--pid", "7"); err != nil {
		t.Fatal(err)
	}
	want := []syscall.Signal{syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGUSR1}
	if len(*got) != len(want) {
		t.Fatalf("signals = %v, want %v", *got, want)
	}
	for i := range want {
		if (*got)[i] != want[i] {
			t.Fatalf("signals = %v, want %v", *got, want)
		}
	}
}

func TestTriggerRefusesOtherProcesses(t *testing.T) {
	fakeProc(t, map[int]string{
		1: "/sbin/init\x00splash\x00",               // host PID 1: never signal init
		2: "/usr/local/bin/versentry\x00health\x00", // versentry, but not run
	})
	got := recordSignals(t)
	for _, args := range [][]string{nil, {"--pid", "2"}, {"--pid", "9"}} {
		if _, err := runTrigger(t, args...); err == nil {
			t.Fatalf("%v: want an error", args)
		}
	}
	if len(*got) != 0 {
		t.Fatalf("signals sent: %v", *got)
	}
}
