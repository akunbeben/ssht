package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/akunbeben/ssht/internal/agent"
	"github.com/akunbeben/ssht/internal/config"
	"github.com/akunbeben/ssht/internal/ssh"
)

func TestAgentOutcome(t *testing.T) {
	for name, c := range map[string]struct {
		connected bool
		code      int
		err       error
		result    string
		exit      int
		message   string
	}{
		"success":            {true, 0, nil, agent.Finished, 0, ""},
		"remote status":      {true, 3, nil, agent.Finished, 3, ""},
		"remote 255":         {true, 255, nil, agent.Finished, 255, ""},
		"refused connection": {false, 0, &ssh.ConnectError{Stderr: "Permission denied"}, agent.NotRun, exitNotRun, "nothing ran"},
		"stopped early":      {false, 0, context.Canceled, agent.NotRun, exitStopped, "nothing ran"},
		"stopped":            {true, 0, context.Canceled, agent.Interrupted, exitStopped, "may still be running"},
		"timeout":            {true, 0, context.DeadlineExceeded, agent.TimedOut, exitTimeout, "after 2s"},
		"lost":               {true, 0, ssh.ErrLost, agent.Lost, exitLost, "connection broke"},
		"other":              {false, 0, errors.New("boom"), agent.NotRun, exitNotRun, "nothing ran: boom"},
	} {
		result, failure := outcome("api", c.connected, c.code, c.err, 2*time.Second)
		if result != c.result {
			t.Errorf("%s: result = %q, want %q", name, result, c.result)
		}
		var exit exitError
		if c.exit == 0 {
			if failure != nil {
				t.Errorf("%s: failure = %v", name, failure)
			}
		} else if !errors.As(failure, &exit) || exit.code != c.exit || !strings.Contains(failure.Error(), c.message) {
			t.Errorf("%s: failure = %#v, want exit %d with %q", name, failure, c.exit, c.message)
		}
	}
}

func TestAgentListServer(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	target := agent.Target{Profile: "work", Server: config.Server{
		ID: "1", Name: "api", Host: "secret.host", User: "ops", Note: "the-note", Tags: []string{"prod"},
	}}
	vpn := &config.VPNConf{Type: "trojan", ConfPath: "trojan://hunter2@vpn.example:443"}
	open := agent.Access{}.Allow(target.Server, now, time.Hour)

	closed := listServer(target, nil, agent.Access{}, false, now)
	if closed.Access != "off" || closed.Note != "" || closed.Address != "ops@secret.host:22" || closed.VPN != "" {
		t.Errorf("closed = %+v", closed)
	}
	if got := listServer(target, nil, open, false, now); got.Access != "until 13:00" || got.Note != "the-note" {
		t.Errorf("open = %+v", got)
	}
	if got := listServer(target, nil, open, true, now); got.Address != "" || got.Note != "" || got.Access != "until 13:00" {
		t.Errorf("privacy = %+v", got)
	}
	if got := listServer(target, &config.VPNConf{}, open, false, now); got.VPN != "wireguard" {
		t.Errorf("default vpn type = %q", got.VPN)
	}

	override := target
	override.Server.VPN = vpn
	for _, got := range []listedServer{
		listServer(target, vpn, open, false, now),
		listServer(override, nil, open, false, now),
	} {
		data, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if got.VPN != "trojan" || strings.Contains(string(data), "hunter2") || strings.Contains(string(data), "vpn.example") {
			t.Errorf("vpn settings leaked: %s", data)
		}
	}
}

func TestAgentOneLineAndHeadWriter(t *testing.T) {
	for in, want := range map[string]string{
		"ls -la é":    "ls -la é",
		"a\nb\tc\rd":  `a\nb\tc\rd`,
		"\x1b[31mred": `\x1b[31mred`,
		"x\u202eevil": `x\u202eevil`,
	} {
		if got := oneLine(in); got != want {
			t.Errorf("oneLine(%q) = %q, want %q", in, got, want)
		}
	}

	w := &headWriter{room: 5}
	for _, part := range []string{"abc", "defg", "hij"} {
		if n, err := w.Write([]byte(part)); n != len(part) || err != nil {
			t.Errorf("Write(%q) = %d, %v", part, n, err)
		}
	}
	if w.String() != "abcde" {
		t.Errorf("kept %q", w.String())
	}
}
