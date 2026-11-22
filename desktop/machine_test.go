package main

import "testing"

func TestMachineWindowTitle(t *testing.T) {
	if got := machineWindowTitle("prod-web-01"); got != "SSH-prod-web-01 — WebSSH" {
		t.Fatalf("unexpected window title: %q", got)
	}
}
