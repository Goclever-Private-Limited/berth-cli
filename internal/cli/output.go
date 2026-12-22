package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
)

// show prints an answer: the API's own fields as JSON, or text for people.
func (c *command) show(v any, text func(w io.Writer)) error {
	if c.output == "json" {
		enc := json.NewEncoder(c.out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	text(c.out)
	return nil
}

// done reports a change the API answers with nothing.
func (c *command) done(format string, args ...any) error {
	return c.show(map[string]bool{"done": true}, func(w io.Writer) { say(w, format, args...) })
}

// note tells a person what is going on. It goes to stderr, so it never mixes with an answer.
func (c *command) note(format string, args ...any) { say(c.err, format, args...) }

func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintln(w, clean(fmt.Sprintf(format, args...)))
}

// table prints rows under a header, or empty when there are none.
func table(w io.Writer, empty string, header []string, rows [][]string) {
	if len(rows) == 0 {
		say(w, "%s", empty)
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = strings.ReplaceAll(clean(cell), "\t", " ")
		}
		_, _ = fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	_ = tw.Flush()
}

// fields prints one thing as name and value lines.
func fields(w io.Writer, pairs ...string) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			_, _ = fmt.Fprintf(tw, "%s:\t%s\n", pairs[i], strings.ReplaceAll(clean(pairs[i+1]), "\t", " "))
		}
	}
	_ = tw.Flush()
}

var escapeSequence = regexp.MustCompile("\x1b(\\[[0-9;?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)|[@-Z\\\\-_])")

// clean removes terminal control codes. Names, log lines and messages are other people's text, and a terminal would
// obey codes hidden in them.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, escapeSequence.ReplaceAllString(s, ""))
}

func when(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

func whenever(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return when(*t)
}

func text[T ~string](s *T) string {
	if s == nil {
		return ""
	}
	return string(*s)
}
