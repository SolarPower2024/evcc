package logstash

// Custom extension: the lines of the log page's buffer for the log file, see core/logfile.

import (
	"cmp"
	"slices"
	"strings"

	jww "github.com/spf13/jwalterweatherman"
)

// Since returns the lines from the level on that came after seq, in order, and the seq of the last line
func Since(seq uint64, level jww.Threshold) (string, uint64) {
	return DefaultHandler.since(seq, level)
}

func (l *logger) since(seq uint64, level jww.Threshold) (string, uint64) {
	l.mu.RLock()
	last := l.seq

	var res []entry
	for _, b := range []*buffer{l.trace, l.other} {
		// newest first, so only the new lines are visited
		r := b.data.Prev()
		for range b.length {
			e, ok := r.Value.(entry)
			if !ok || e.seq <= seq {
				break
			}
			if _, lvl := e.text.areaLevel(); lvl >= level {
				res = append(res, e)
			}
			r = r.Prev()
		}
	}
	l.mu.RUnlock()

	slices.SortFunc(res, func(a, b entry) int { return cmp.Compare(a.seq, b.seq) })

	var sb strings.Builder
	for _, e := range res {
		sb.WriteString(strings.TrimSuffix(string(e.text), "\n") + "\n")
	}

	return sb.String(), last
}
