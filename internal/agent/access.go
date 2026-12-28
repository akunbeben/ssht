// Package agent holds what ssht needs to let AI agents work on servers: which
// servers the user opened to them, and a log of what they ran.
package agent

import (
	"fmt"
	"maps"
	"time"

	"github.com/akunbeben/ssht/internal/config"
)

// Grant opens one server to agents.
type Grant struct {
	// Endpoint is the login the user agreed to. The grant ends when the saved
	// server later points somewhere else, for example after a sync.
	Endpoint string `json:"endpoint"`
	Until    int64  `json:"until,omitempty"` // unix seconds, or 0 until turned off
}

// Access maps a server ID to its grant. A server without one is closed.
type Access map[string]Grant

// Endpoint is the login a server entry stands for.
func Endpoint(s config.Server) string {
	port := s.Port
	if port == 0 {
		port = 22
	}
	return fmt.Sprintf("%s@%s:%d", s.User, s.Host, port)
}

// Find returns the grant that is in force for s at now.
func (a Access) Find(s config.Server, now time.Time) (Grant, bool) {
	g, ok := a[s.ID]
	if !ok || s.ID == "" || g.Endpoint != Endpoint(s) {
		return Grant{}, false
	}
	return g, g.Until == 0 || now.Unix() < g.Until
}

// Allow returns a copy of a with s open for the given time. Zero means until
// it is turned off.
func (a Access) Allow(s config.Server, now time.Time, length time.Duration) Access {
	next := maps.Clone(a)
	if next == nil {
		next = Access{}
	}
	g := Grant{Endpoint: Endpoint(s)}
	if length > 0 {
		g.Until = now.Add(length).Unix()
	}
	next[s.ID] = g
	return next
}

// Deny returns a copy of a with s closed.
func (a Access) Deny(s config.Server) Access {
	next := maps.Clone(a)
	delete(next, s.ID)
	return next
}

// Label says how long the grant lasts, such as "until 18:30".
func (g Grant) Label(now time.Time) string {
	if g.Until == 0 {
		return "always"
	}
	until := time.Unix(g.Until, 0).In(now.Location())
	if until.YearDay() == now.YearDay() && until.Year() == now.Year() {
		return "until " + until.Format("15:04")
	}
	return "until " + until.Format("Jan 2 15:04")
}

// AllowAll opens every target. A server without an ID cannot hold a grant.
func (a Access) AllowAll(targets []Target, now time.Time, length time.Duration) (Access, error) {
	next := a
	for _, t := range targets {
		if t.Server.ID == "" {
			return nil, fmt.Errorf("%s has no ID. Edit and save it once in ssht, then try again", t.Server.Name)
		}
		next = next.Allow(t.Server, now, length)
	}
	return next, nil
}

// DenyAll closes every target.
func (a Access) DenyAll(targets []Target) Access {
	next := a
	for _, t := range targets {
		next = next.Deny(t.Server)
	}
	return next
}
