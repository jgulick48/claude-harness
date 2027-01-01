package tmuxbackend

import (
	"strings"
	"sync"
)

// escapedSep is fieldSep as tmux 3.4 and 3.5 print it. Those versions pass
// command output (list-*, display -p) through utf8_stravisx with VIS_OCTAL, so
// every control character, our \x1f separator included, arrives as the four
// characters `\037` - whatever the locale, and even with -u. tmux 3.3 and
// 3.6+ print it raw.
const escapedSep = `\037`

// splitFields splits one line of -F output on fieldSep, also accepting the
// octal-escaped form. A raw separator wins: only an escaping tmux produces a
// line with none, and then the separator can't be confused with field text
// (a path containing a literal `\037` would be split wrongly, which is a far
// smaller loss than dropping every session). Other control characters inside
// fields stay escaped; backslashes aren't escaped (VIS_NOSLASH), so unescaping
// them reliably isn't possible.
func splitFields(line string) []string {
	if !strings.Contains(line, fieldSep) && strings.Contains(line, escapedSep) {
		return strings.Split(line, escapedSep)
	}
	return strings.Split(line, fieldSep)
}

// maxWarned bounds warnOnce's memory; past it the set starts over.
const maxWarned = 256

// warnOnce reports whether key hasn't been seen before, so a line that never
// parses is logged once rather than on every 2s poll.
type warnOnce struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

func (w *warnOnce) first(key string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.seen[key]; ok {
		return false
	}
	if w.seen == nil || len(w.seen) >= maxWarned {
		w.seen = map[string]struct{}{}
	}
	w.seen[key] = struct{}{}
	return true
}
