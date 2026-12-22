package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
)

const maxInput = 1 << 20

// secretFrom reads a secret from a file, a pipe or a hidden prompt. It is never an argument, because other people on
// the machine can read those and the shell keeps them. One newline at the end is dropped, since echo adds it.
func (c *command) secretFrom(file, what string) (string, error) {
	var raw []byte
	var err error
	switch {
	case file != "" && file != "-":
		raw, err = readFile(file)
	case c.interactive && file == "":
		_, _ = fmt.Fprintf(c.err, "%s (hidden): ", what)
		var s string
		s, err = c.readPassword()
		_, _ = fmt.Fprintln(c.err)
		raw = []byte(s)
	default:
		raw, err = readAll(c.in)
	}
	if err != nil {
		return "", err
	}
	s := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if s == "" {
		return "", fmt.Errorf("%s is empty: pipe it in or name a file with --file", strings.ToLower(what))
	}
	return s, nil
}

func readFile(path string) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- the user names the file
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readAll(f)
}

func readAll(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err == nil && len(b) > maxInput {
		return nil, errors.New("the input is larger than 1 MB")
	}
	return b, err
}

// confirm asks for the name of what is about to be removed. A pipeline passes it as --confirm.
func (c *command) confirm(given, name, what string) error {
	if given == "" && c.interactive {
		_, _ = fmt.Fprintf(c.err, "%s\nType %s to go on: ", clean(what), clean(name))
		line, err := bufio.NewReader(c.in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		given = strings.TrimSpace(line)
	}
	if given != name {
		return fmt.Errorf("nothing was changed: confirm with --confirm %s", name)
	}
	return nil
}

func parseID(raw, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%q is not the ID of %s", raw, what)
	}
	return id, nil
}
