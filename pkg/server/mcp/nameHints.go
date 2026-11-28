package mcp

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// A guessed project or metric name that matches nothing is the commonest way a history lookup goes
// wrong, and an empty answer gives the caller nothing to correct the guess with. The helpers here
// find the existing names that resemble the guess. They are hints: every failure is swallowed, since
// the answer they decorate is already complete without them.

const (
	hintCount      = 6
	hintCandidates = 4000
)

// nameTokens splits a name into lower-case words at punctuation and at camelCase boundaries:
// "completion#firstElementShown" gives completion, first, element, shown.
func nameTokens(name string) []string {
	var tokens []string
	var current []rune
	flush := func() {
		if len(current) > 0 {
			tokens = append(tokens, strings.ToLower(string(current)))
			current = current[:0]
		}
	}
	var previous rune
	for _, r := range name {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(previous):
			flush()
			current = append(current, r)
		default:
			current = append(current, r)
		}
		previous = r
	}
	flush()
	return tokens
}

// editDistance is the Levenshtein distance between two strings.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	row := make([]int, len(rb)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			diagonal, row[j] = row[j], min(row[j]+1, row[j-1]+1, diagonal+cost)
		}
	}
	return row[len(rb)]
}

// similarity scores how much a candidate resembles a guess, from 0 (nothing in common) upwards: the
// words they share, whether one contains the other, and how few edits separate them.
func similarity(guess, candidate string) float64 {
	g, c := strings.ToLower(guess), strings.ToLower(candidate)
	guessTokens, candidateTokens := nameTokens(guess), nameTokens(candidate)
	shared := 0
	for _, t := range guessTokens {
		if slices.Contains(candidateTokens, t) {
			shared++
		}
	}
	score := 0.0
	if len(guessTokens) > 0 && len(candidateTokens) > 0 {
		score += 0.6*float64(shared)/float64(len(guessTokens)) + 0.2*float64(shared)/float64(len(candidateTokens))
	}
	if strings.Contains(c, g) || strings.Contains(g, c) {
		score += 0.5
	}
	if longest := max(len(g), len(c)); longest > 0 && longest <= 200 {
		score += 0.5 * (1 - float64(editDistance(g, c))/float64(longest))
	}
	return score
}

// rankSimilar returns the candidates most similar to the guess, best first, dropping the ones that
// share too little with it to be worth suggesting.
func rankSimilar(guess string, candidates []string, count int) []string {
	type scored struct {
		name  string
		score float64
	}
	ranked := make([]scored, 0, len(candidates))
	for _, c := range candidates {
		if score := similarity(guess, c); score >= 0.45 {
			ranked = append(ranked, scored{c, score})
		}
	}
	slices.SortStableFunc(ranked, func(a, b scored) int {
		return cmp.Or(cmp.Compare(b.score, a.score), strings.Compare(a.name, b.name))
	})
	out := make([]string, 0, count)
	for _, r := range ranked[:min(len(ranked), count)] {
		out = append(out, r.name)
	}
	return out
}

func (s *service) queryNames(ctx context.Context, sql string, args []any) []string {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) != nil {
			return nil
		}
		names = append(names, name)
	}
	if rows.Err() != nil {
		return nil
	}
	return names
}

// similarProjects returns the projects with data in the window whose name resembles the guess. The
// database narrows the candidates to the names holding one of the longer words of the guess.
func (s *service) similarProjects(ctx context.Context, tables []tableRef, guess string, window timeWindow) []string {
	words := nameTokens(strings.ReplaceAll(guess, "%", " "))
	words = slices.DeleteFunc(words, func(w string) bool { return len(w) < 3 })
	slices.Sort(words)
	words = slices.Compact(words)
	slices.SortStableFunc(words, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	words = words[:min(len(words), 4)]
	if len(words) == 0 {
		return nil
	}
	perTable := func(r tableRef) (string, []any) {
		var sb strings.Builder
		fmt.Fprintf(&sb, "select distinct toString(project) as name from %s.%s where (", r.Database, r.Table)
		args := make([]any, 0, len(words)+3)
		for i, w := range words {
			if i > 0 {
				sb.WriteString(" or ")
			}
			sb.WriteString("positionCaseInsensitive(project, ?) > 0")
			args = append(args, w)
		}
		sb.WriteString(")")
		args = window.appendSQL(&sb, args)
		return sb.String(), args
	}
	innerSQL, args := buildUnion(tables, perTable)
	candidates := s.queryNames(ctx, "select distinct name from ("+innerSQL+") as u limit ?", append(args, hintCandidates))
	return rankSimilar(strings.ReplaceAll(guess, "%", ""), candidates, hintCount)
}

// similarMetrics returns the metrics the project recorded in the window whose name resembles the
// guess. The guess itself comes first when the project does record it: the caller then knows that a
// filter, not the name, emptied its answer.
func (s *service) similarMetrics(ctx context.Context, tables []tableRef, project, guess string, window timeWindow) []string {
	perTable := func(r tableRef) (string, []any) {
		var sb strings.Builder
		fmt.Fprintf(&sb, "select distinct arrayJoin(`measures.name`) as name from %s.%s where project = ?", r.Database, r.Table)
		args := window.appendSQL(&sb, []any{project})
		return sb.String(), args
	}
	innerSQL, args := buildUnion(tables, perTable)
	candidates := s.queryNames(ctx, "select distinct name from ("+innerSQL+") as u limit ?", append(args, hintCandidates))
	return rankSimilar(strings.ReplaceAll(guess, "%", ""), candidates, hintCount)
}
