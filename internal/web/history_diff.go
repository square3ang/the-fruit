package web

import "strings"

type diffLine struct {
	Before, After int
	Kind, Text    string
}

type changes struct {
	Rows          []diffLine
	Before, After string
}

func lineDiff(before, after string) changes {
	if before == after {
		return changes{}
	}
	// Keep pathological newline-only documents from creating millions of DOM nodes.
	if strings.Count(before, "\n")+strings.Count(after, "\n") > 10000 {
		return changes{Before: before, After: after}
	}
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(s, "\n")
	}
	a, b := split(before), split(after)
	start, end := 0, 0
	for start < min(len(a), len(b)) && a[start] == b[start] {
		start++
	}
	for end+start < min(len(a), len(b)) && a[len(a)-1-end] == b[len(b)-1-end] {
		end++
	}
	n, m := len(a)-end, len(b)-end
	// Bound the longest-common-subsequence matrix to 8 MiB. Larger edits
	// retain their common prefix/suffix and show the entire replacement.
	width := m - start + 1
	var lcs []uint16
	idx := func(i, j int) int { return (i-start)*width + j - start }
	if cells := (n - start + 1) * width; cells <= 4<<20 {
		lcs = make([]uint16, cells)
		for i := n - 1; i >= start; i-- {
			for j := m - 1; j >= start; j-- {
				k := idx(i, j)
				if a[i] == b[j] {
					lcs[k] = 1 + lcs[k+width+1]
				} else {
					lcs[k] = max(lcs[k+1], lcs[k+width])
				}
			}
		}
	}
	var diff changes
	i, j := max(start-3, 0), max(start-3, 0)
	for i < n+min(3, end) || j < m+min(3, end) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j] && (i < n) == (j < m):
			diff.Rows = append(diff.Rows, diffLine{i + 1, j + 1, "same", a[i]})
			i++
			j++
		case i < n && (j == m || lcs == nil || lcs[idx(i+1, j)] >= lcs[idx(i, j+1)]):
			diff.Rows = append(diff.Rows, diffLine{i + 1, 0, "remove", a[i]})
			i++
		default:
			diff.Rows = append(diff.Rows, diffLine{0, j + 1, "add", b[j]})
			j++
		}
	}
	return diff
}
