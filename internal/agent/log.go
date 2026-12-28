package agent

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
)

// Results of a run. A finished run also has an exit status.
const (
	Refused     = "refused"     // the server is closed to agents
	NotRun      = "not run"     // the connection failed, so nothing ran
	Finished    = "finished"    // the command ended with Exit
	Lost        = "lost"        // the connection broke; the command may have run
	TimedOut    = "timed out"   // ssht stopped waiting; the command may still run
	Interrupted = "interrupted" // ssht was stopped; the command may still run
	Started     = "started"     // no result was recorded: still running, or ssht was killed
)

// Run is one thing an agent did on a server. The log holds one line when it
// starts and one with the same ID when it ends.
type Run struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Agent   string    `json:"agent,omitempty"`
	Dir     string    `json:"dir,omitempty"` // local folder the agent worked in
	Profile string    `json:"profile"`
	Server  string    `json:"server"`
	Command string    `json:"command"`
	Stdin   string    `json:"stdin,omitempty"` // the first part of what was piped in
	Result  string    `json:"result"`
	Exit    *int      `json:"exit,omitempty"`
	Millis  int64     `json:"ms,omitempty"`
}

// logName gives each month its own file, so the log can be pruned by hand and
// never needs rotating while agents write to it.
func logName(t time.Time) string { return "log-" + t.Format("2006-01") + ".jsonl" }

// parseLog skips lines that are not valid, such as one cut off by a crash.
func parseLog(data []byte) []Run {
	var runs []Run
	for _, line := range bytes.Split(data, []byte("\n")) {
		var run Run
		if json.Unmarshal(line, &run) == nil && run.ID != "" {
			runs = append(runs, run)
		}
	}
	return runs
}

// SelectRuns returns the newest count runs of one server and profile. An empty
// name selects all of them, and so does a count of zero.
func SelectRuns(runs []Run, server, profile string, count int) []Run {
	selected := []Run{}
	for _, r := range runs {
		if (server == "" || strings.EqualFold(r.Server, server)) && (profile == "" || r.Profile == profile) {
			selected = append(selected, r)
		}
	}
	if count > 0 && len(selected) > count {
		selected = selected[len(selected)-count:]
	}
	return selected
}

// mergeRuns lets the end of a run replace its start and keeps start order.
func mergeRuns(lines []Run) []Run {
	var runs []Run
	at := map[string]int{}
	for _, r := range lines {
		if i, ok := at[r.ID]; ok {
			runs[i] = r
			continue
		}
		at[r.ID] = len(runs)
		runs = append(runs, r)
	}
	return runs
}

// Name tells which agent runs ssht, from the variables agents set for the
// commands they start. It is empty for a person or an unknown agent.
func Name(getenv func(string) string) string {
	if name := getenv("SSHT_AGENT"); name != "" {
		return name
	}
	for _, known := range [][2]string{
		{"CLAUDECODE", "claude"},
		{"CODEX_THREAD_ID", "codex"},
		{"CODEX_SANDBOX", "codex"},
		{"CURSOR_AGENT", "cursor"},
		{"GEMINI_CLI", "gemini"},
		{"OPENCODE", "opencode"},
	} {
		if getenv(known[0]) != "" {
			return known[1]
		}
	}
	return ""
}
