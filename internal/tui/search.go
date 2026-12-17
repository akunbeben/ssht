package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/sahilm/fuzzy"

	"github.com/akunbeben/ssht/internal/config"
)

// Match tiers, best first. A hit in the name beats a hit anywhere else, and
// an exact run of characters beats scattered ones.
const (
	tierNamePrefix = iota
	tierNameContains
	tierNameFuzzy
	tierFieldContains
	tierFuzzy
)

// filterServers returns the servers that match query, best match first.
func filterServers(servers []config.Server, query string) []config.Server {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return servers
	}

	type hit struct {
		server config.Server
		tier   int
		score  int
	}
	var hits []hit
	for _, s := range servers {
		name := strings.ToLower(s.Name)
		fields := strings.ToLower(fmt.Sprintf("%s@%s:%d %s %s", s.User, s.Host, port(s), strings.Join(s.Tags, " "), s.Note))
		all := name + " " + fields

		fuzzyAll := fuzzy.Find(q, []string{all})
		if len(fuzzyAll) == 0 {
			continue
		}
		h := hit{server: s, tier: tierFuzzy, score: fuzzyAll[0].Score}
		switch {
		case strings.HasPrefix(name, q):
			h.tier = tierNamePrefix
		case strings.Contains(name, q):
			h.tier = tierNameContains
		case len(fuzzy.Find(q, []string{name})) > 0:
			h.tier = tierNameFuzzy
		case strings.Contains(fields, q):
			h.tier = tierFieldContains
		}
		hits = append(hits, h)
	}

	slices.SortStableFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(b.score, a.score))
	})
	result := make([]config.Server, len(hits))
	for i, h := range hits {
		result[i] = h.server
	}
	return result
}
