// SPDX-License-Identifier: AGPL-3.0-only

// Package ops implements the host-side operations commands: backup, restore
// and apply. Everything that touches containers goes through the docker CLI
// (`docker compose ...`), so no Docker socket is ever mounted into a container.
package ops

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Runner executes an external command. Tests replace it with a fake.
type Runner interface {
	Run(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) error
}

// ExecRunner runs real processes.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) error {
	c := exec.CommandContext(ctx, name, args...)
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
	return c.Run()
}

// Compose drives `docker compose` for one installation.
type Compose struct {
	Dir       string // host base directory, holds .env
	DeployDir string // directory with docker-compose*.yml
	Project   string // optional -p project name
	Runner    Runner
	Stderr    io.Writer // where compose progress goes (default os.Stderr)
}

// ReadDotEnv parses KEY=VALUE lines (comments and blanks skipped).
func ReadDotEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		m[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return m, sc.Err()
}

// ComposeFiles returns the -f arguments for an env: the TLS overlay for acme
// and selfsigned, the FTP overlay when FTP is enabled (same rule as the Makefile).
func ComposeFiles(deployDir string, env map[string]string) []string {
	files := []string{filepath.Join(deployDir, "docker-compose.yml")}
	mode := env["EASYFTP_TLS_MODE"]
	if mode == "" || mode == "acme" || mode == "selfsigned" {
		files = append(files, filepath.Join(deployDir, "docker-compose.tls.yml"))
	}
	if env["EASYFTP_FTP_ENABLED"] == "true" {
		files = append(files, filepath.Join(deployDir, "docker-compose.ftp.yml"))
	}
	return files
}

func (c *Compose) runner() Runner {
	if c.Runner == nil {
		return ExecRunner{}
	}
	return c.Runner
}

func (c *Compose) stderr() io.Writer {
	if c.Stderr == nil {
		return os.Stderr
	}
	return c.Stderr
}

// base builds the leading `docker compose` arguments for the given env.
func (c *Compose) base(env map[string]string) []string {
	args := []string{"compose"}
	if c.Project != "" {
		args = append(args, "-p", c.Project)
	}
	args = append(args, "--env-file", filepath.Join(c.Dir, ".env"))
	for _, f := range ComposeFiles(c.DeployDir, env) {
		args = append(args, "-f", f)
	}
	// Antivirus runs in the optional `av` profile; restore, apply and resets
	// must bring it back whenever it is enabled.
	if env["EASYFTP_CLAMAV_ENABLED"] == "true" {
		args = append(args, "--profile", "av")
	}
	return args
}

// Env reads the installation's .env.
func (c *Compose) Env() (map[string]string, error) {
	return ReadDotEnv(filepath.Join(c.Dir, ".env"))
}

// Do runs `docker compose <args>` using the current .env.
func (c *Compose) Do(ctx context.Context, stdin io.Reader, stdout io.Writer, args ...string) error {
	env, err := c.Env()
	if err != nil {
		return fmt.Errorf("read %s/.env: %w", c.Dir, err)
	}
	return c.DoEnv(ctx, env, stdin, stdout, args...)
}

// DoEnv is Do with an explicit env (used by apply for the not-yet-written .env).
func (c *Compose) DoEnv(ctx context.Context, env map[string]string, stdin io.Reader, stdout io.Writer, args ...string) error {
	full := append(c.base(env), args...)
	var errBuf bytes.Buffer
	if stdout == nil {
		stdout = io.Discard
	}
	err := c.runner().Run(ctx, stdin, stdout, io.MultiWriter(&errBuf, c.stderr()), "docker", full...)
	if err != nil {
		return fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, lastLines(errBuf.String(), 6))
	}
	return nil
}

// PSQL runs a SQL statement as the postgres superuser over the container's
// local socket (trust auth; no password is handled) and returns trimmed output.
func (c *Compose) PSQL(ctx context.Context, db, sql string) (string, error) {
	var out bytes.Buffer
	err := c.Do(ctx, nil, &out, "exec", "-T", "postgres", "psql", "-X", "-U", "postgres", "-d", db,
		"-v", "ON_ERROR_STOP=1", "-At", "-c", sql)
	return strings.TrimSpace(out.String()), err
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
