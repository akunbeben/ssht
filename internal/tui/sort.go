package tui

import (
	"cmp"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/akunbeben/ssht/internal/config"
)

// Sort modes. The empty mode keeps the order servers were added in.
const (
	sortAdded   = ""
	sortName    = "name"
	sortAddress = "address"
	sortRecent  = "recent"
)

var sortModes = []string{sortAdded, sortName, sortAddress, sortRecent}

// sortServers returns a sorted copy. Search results keep relevance order
// instead. lastUsed maps a server ID to the unix time of its last connection.
func sortServers(servers []config.Server, by string, desc bool, lastUsed map[string]int64) []config.Server {
	out := slices.Clone(servers)
	switch by {
	case sortRecent:
		// Latest first. Servers never used keep their added order at the end.
		slices.SortStableFunc(out, func(a, b config.Server) int {
			return cmp.Compare(lastUsed[b.ID], lastUsed[a.ID])
		})
	case sortName:
		slices.SortStableFunc(out, func(a, b config.Server) int {
			return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
	case sortAddress:
		slices.SortStableFunc(out, func(a, b config.Server) int {
			return cmp.Or(
				cmp.Compare(strings.ToLower(a.Host), strings.ToLower(b.Host)),
				cmp.Compare(strings.ToLower(a.User), strings.ToLower(b.User)),
				cmp.Compare(port(a), port(b)),
			)
		})
	}
	if desc {
		slices.Reverse(out)
	}
	return out
}

func sortLabel(by string, desc bool) string {
	label := map[string]string{sortAdded: "date added", sortName: "name", sortAddress: "address", sortRecent: "last used"}[by]
	if label == "" {
		label = by
	}
	if desc {
		return label + " ↓"
	}
	return label + " ↑"
}

func (m *model) cycleSort() tea.Cmd {
	i := slices.Index(sortModes, m.cfg.SortBy)
	m.cfg.SortBy = sortModes[(i+1)%len(sortModes)]
	return m.applySort()
}

func (m *model) reverseSort() tea.Cmd {
	m.cfg.SortDesc = !m.cfg.SortDesc
	return m.applySort()
}

func (m *model) applySort() tea.Cmd {
	m.applyFilter()
	msg := "Sorted by " + sortLabel(m.cfg.SortBy, m.cfg.SortDesc)
	if m.filter.Value() != "" {
		msg += ". Search results stay ranked by match."
	}
	return m.save(msg)
}
