package agent

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/akunbeben/ssht/internal/config"
)

// Target is a server together with the profile it was found in.
type Target struct {
	Profile string
	Server  config.Server
}

// Targets lists the servers of one profile, or of every profile when profile
// is empty. Agents see all profiles by default, so their commands do not
// change meaning when the user switches profile in the list.
func Targets(cfg *config.Config, profile string) ([]Target, error) {
	if _, ok := cfg.Profiles[profile]; profile != "" && !ok {
		return nil, fmt.Errorf("profile %q not found", profile)
	}
	var names []string
	for name := range cfg.Profiles {
		if profile == "" || name == profile {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var targets []Target
	for _, name := range names {
		for _, s := range cfg.Profiles[name].Servers {
			targets = append(targets, Target{Profile: name, Server: s})
		}
	}
	return targets, nil
}

// FindTarget returns the server with exactly this name. Case does not matter.
// It never guesses from part of a name, because a wrong guess would run a
// command on the wrong server.
func FindTarget(targets []Target, name string) (Target, error) {
	var found, near []Target
	for _, t := range targets {
		switch {
		case strings.EqualFold(t.Server.Name, name):
			found = append(found, t)
		case name != "" && strings.Contains(strings.ToLower(t.Server.Name), strings.ToLower(name)):
			near = append(near, t)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return Target{}, fmt.Errorf("%q is in profiles %s. Choose one with --profile", name, joinSome(found, func(t Target) string { return t.Profile }))
	case len(near) > 0:
		return Target{}, fmt.Errorf("no server is named %q. Similar names: %s", name, joinSome(near, func(t Target) string { return t.Server.Name }))
	}
	return Target{}, fmt.Errorf("no server is named %q. See: ssht agent list", name)
}

// PickTargets returns the named servers, or all targets with all set.
func PickTargets(targets []Target, names []string, all bool) ([]Target, error) {
	if all == (len(names) > 0) {
		return nil, fmt.Errorf("name the servers, or use --all")
	}
	if all {
		return targets, nil
	}
	var picked []Target
	for _, name := range names {
		t, err := FindTarget(targets, name)
		if err != nil {
			return nil, err
		}
		picked = append(picked, t)
	}
	return picked, nil
}

func joinSome(targets []Target, text func(Target) string) string {
	const most = 8
	var parts []string
	for _, t := range targets[:min(len(targets), most)] {
		parts = append(parts, text(t))
	}
	if extra := len(targets) - most; extra > 0 {
		parts = append(parts, fmt.Sprintf("and %d more", extra))
	}
	return strings.Join(parts, ", ")
}

// Matches reports whether every word of query is in the server's name,
// profile, tags, host, or user.
func (t Target) Matches(query string) bool {
	text := strings.ToLower(strings.Join(append([]string{t.Profile, t.Server.Name, t.Server.Host, t.Server.User}, t.Server.Tags...), " "))
	return !slices.ContainsFunc(strings.Fields(strings.ToLower(query)), func(word string) bool { return !strings.Contains(text, word) })
}

// CommandLine turns the arguments after "--" into one remote shell command.
// A single argument is shell text and runs as written. Several arguments are
// one program with its arguments, so each is quoted to arrive unchanged.
func CommandLine(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = Quote(a)
	}
	return strings.Join(quoted, " ")
}

// Quote makes s one word for the login shells servers use, fish included.
// Plain words stay readable.
func Quote(s string) string {
	plain := s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=,@%+", r))
	})
	if plain && s[0] != '=' && s[0] != '%' { // zsh and old fish expand these at the start
		return s
	}
	// fish reads backslashes inside single quotes, so they go outside.
	return "'" + strings.NewReplacer("'", `'\''`, `\`, `'\\'`).Replace(s) + "'"
}

// Copy is a file transfer between this device and one server.
type Copy struct {
	Server string // name as typed
	Remote string
	Local  string
	Upload bool
}

// ParseCopy reads "server:path" on exactly one side. A side counts as remote
// only when the text before a colon is the name of a server, so local paths
// may contain colons.
func ParseCopy(targets []Target, from, to string) (Copy, error) {
	fromServer, fromPath, fromRemote := splitRemote(targets, from)
	toServer, toPath, toRemote := splitRemote(targets, to)
	switch {
	case fromRemote && toRemote:
		return Copy{}, fmt.Errorf("copy works between this device and one server. Download first, then upload")
	case !fromRemote && !toRemote:
		return Copy{}, fmt.Errorf("one side must be server:path with a name from: ssht agent list")
	case fromRemote && (fromPath == "" || to == ""), toRemote && (toPath == "" || from == ""):
		return Copy{}, fmt.Errorf("both paths are required")
	case fromRemote:
		return Copy{Server: fromServer, Remote: fromPath, Local: to}, nil
	}
	return Copy{Server: toServer, Remote: toPath, Local: from, Upload: true}, nil
}

func splitRemote(targets []Target, arg string) (server, path string, ok bool) {
	for i, r := range arg {
		if r != ':' {
			continue
		}
		name := arg[:i]
		if slices.ContainsFunc(targets, func(t Target) bool { return strings.EqualFold(t.Server.Name, name) }) {
			return name, arg[i+1:], true
		}
	}
	return "", "", false
}

// ConnectAdvice explains a failed connection from what ssh printed. It names
// what only the user can fix, so an agent stops instead of working around it.
func ConnectAdvice(stderr, server string) string {
	name := Quote(server)
	has := func(s string) bool { return strings.Contains(stderr, s) }
	switch {
	case has("REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return "The server's host key changed. This can mean a rebuilt server or an attack. Stop and tell the user. Do not edit known_hosts."
	case has("Host key verification failed"), has("host key is known for"):
		return "This device has not connected to the server before. Ask the user to run this and check the key: ssht connect " + name
	case has("Permission denied"), has("Too many authentication failures"):
		return "The server did not accept a key, and agents cannot type passwords. Ask the user to unlock the key with ssh-add, or to install one: open ssht, select " + name + ", and press I."
	}
	return "The server could not be reached. Trying again is safe. If it keeps failing, tell the user."
}
