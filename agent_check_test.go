package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// realChangeFromAgent is the check the program runs; gate_test.go replaces
// the variable for the other tests, once the program's own value is taken.
var realChangeFromAgent = changeFromAgent

// The helper is this test binary run as a child: it says through its exit
// code what the real check makes of it.
func TestAgentCheckHelper(t *testing.T) {
	if os.Getenv("CALTUI_AGENT_HELPER") != "1" {
		t.Skip("run by TestAgentCheckSeesAnAgent")
	}
	if realChangeFromAgent() {
		os.Exit(42)
	}
	os.Exit(0)
}

// The write gate finds an agent from its environment on every platform
// (on a Mac as well as on Linux, where /proc tells).
func TestAgentCheckSeesAnAgent(t *testing.T) {
	run := func(mark string) int {
		cmd := exec.Command(os.Args[0], "-test.run=^TestAgentCheckHelper$")
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "CLAUDECODE=") && !strings.HasPrefix(kv, "SUSU_FROM=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "CALTUI_AGENT_HELPER=1")
		if mark != "" {
			cmd.Env = append(cmd.Env, mark)
		}
		err := cmd.Run()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0
	}
	if got := run("CLAUDECODE=1"); got != 42 {
		t.Fatalf("a process with CLAUDECODE=1 is not seen as an agent on %s (exit %d)", runtime.GOOS, got)
	}
	if got := run("SUSU_FROM=susu"); got != 42 {
		t.Fatalf("a process with SUSU_FROM is not seen as an agent (exit %d)", got)
	}
	// Without a mark the answer depends on what runs this test (Claude
	// Code above it makes it an agent too), so only the marked cases are
	// asserted.
}
