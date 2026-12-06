package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

// brokenServer returns the configuration of a server that cannot start.
//
// The program does not exist, so the server fails before it speaks a word
// of the protocol: the manager has to report it and to carry on.
func brokenServer() Server {
	return Server{
		Name:    "broken",
		Type:    "stdio",
		Command: "no-such-mcp-server-in-this-test",
	}
}

func TestManagerReportsTheServerThatDidNotComeUp(t *testing.T) {
	var reported []error

	manager := NewManager([]Server{brokenServer()}, tools.NewRegistry(), func(err error) {
		reported = append(reported, err)
	})

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if len(reported) != 1 {
		t.Fatalf("the reported failures = %v, want one", reported)
	}
	if !strings.Contains(reported[0].Error(), "broken") {
		t.Errorf("the failure = %q, want it to name the server", reported[0])
	}

	failures := manager.Failures()
	if len(failures) != 1 {
		t.Fatalf("the failures = %v, want one", failures)
	}
	if !strings.Contains(failures[0].Error(), "broken") {
		t.Errorf("the failure = %q, want it to name the server", failures[0])
	}
}

func TestManagerReportsThroughTheFunctionSetAfterwards(t *testing.T) {
	// The writer of the report belongs to the session and not to the
	// configuration, so the report is set after the manager is built.
	var reported []error

	manager := NewManager([]Server{brokenServer()}, tools.NewRegistry(), nil)
	manager.SetReport(func(err error) {
		reported = append(reported, err)
	})

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if len(reported) != 1 {
		t.Fatalf("the reported failures = %v, want one", reported)
	}
	if !strings.Contains(reported[0].Error(), "broken") {
		t.Errorf("the failure = %q, want it to name the server", reported[0])
	}
}

func TestManagerWithoutAReportKeepsTheFailures(t *testing.T) {
	manager := NewManager([]Server{brokenServer()}, tools.NewRegistry(), nil)

	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// A session that does not report the failures keeps them for the
	// caller to read.
	if len(manager.Failures()) != 1 {
		t.Errorf("the failures = %v, want one", manager.Failures())
	}
}

func TestManagerClosesWithoutAServer(t *testing.T) {
	manager := NewManager(nil, tools.NewRegistry(), nil)

	if err := manager.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if sessions := manager.Sessions(); len(sessions) != 0 {
		t.Errorf("the sessions = %v, want none", sessions)
	}
}
