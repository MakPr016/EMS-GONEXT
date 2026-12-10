package backup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Tools runs the MongoDB Database Tools. Connection strings are passed through a temporary
// --config file (mode 0600), never on the command line, so passwords do not appear in process
// listings.
type Tools struct {
	Dir string // optional directory containing mongodump/mongorestore; default: PATH
}

func (t Tools) bin(name string) string {
	if t.Dir != "" {
		return filepath.Join(t.Dir, name)
	}
	return name
}

// Versions returns the tool versions, failing if a tool is missing.
func (t Tools) Versions(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range []string{"mongodump", "mongorestore"} {
		b, err := exec.CommandContext(ctx, t.bin(name), "--version").Output()
		if err != nil {
			return nil, fmt.Errorf("%s not available (install the MongoDB Database Tools on this host): %w", name, err)
		}
		line := strings.SplitN(strings.TrimSpace(string(b)), "\n", 2)[0]
		out[name] = strings.TrimSpace(strings.TrimPrefix(line, name+" version:"))
	}
	return out, nil
}

// configFile writes a tools --config YAML holding the URI.
func configFile(uri string) (string, func(), error) {
	f, err := os.CreateTemp("", "gonext-tools-*.yaml")
	if err != nil {
		return "", nil, err
	}
	name := f.Name()
	cleanup := func() { _ = os.Remove(name) }
	if err := f.Chmod(0o600); err != nil && !isWindows() {
		f.Close()
		cleanup()
		return "", nil, err
	}
	// YAML single-quoted scalar: escape single quotes by doubling.
	if _, err := fmt.Fprintf(f, "uri: '%s'\n", strings.ReplaceAll(uri, "'", "''")); err != nil {
		f.Close()
		cleanup()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return name, cleanup, nil
}

func isWindows() bool { return os.PathSeparator == '\\' }

// command prepares a tool invocation with the URI supplied via --config.
func (t Tools) command(ctx context.Context, tool, uri string, args ...string) (*exec.Cmd, func(), error) {
	cfg, cleanup, err := configFile(uri)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, t.bin(tool), append([]string{"--config=" + cfg}, args...)...)
	return cmd, cleanup, nil
}

// runWithIO runs a tool with stdin/stdout attached and returns a useful error (last stderr lines).
func (t Tools) runWithIO(ctx context.Context, stdin io.Reader, stdout io.Writer, tool, uri string, args ...string) error {
	cmd, cleanup, err := t.command(ctx, tool, uri, args...)
	if err != nil {
		return err
	}
	defer cleanup()
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: %w: %s", tool, err, tail(stderr.String(), 6))
	}
	if strings.Contains(stderr.String(), "Failed:") {
		return fmt.Errorf("%s reported failure: %s", tool, tail(stderr.String(), 6))
	}
	return nil
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
