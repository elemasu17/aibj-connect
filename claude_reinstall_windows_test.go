package main

import "testing"

// Load the actual Windows module without registering or removing any app.
func TestClaudeOfflineSystemAppx(t *testing.T) {
	if err := runClaudeAppx("check", ""); err != nil {
		t.Fatal(err)
	}
}
