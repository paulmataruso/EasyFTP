// SPDX-License-Identifier: AGPL-3.0-only

//go:build linux

// Command cadconvert is the DWG/DGN to DXF sidecar (internal/cadconvert). It
// listens on a Unix socket only: its container has no network.
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/paulmataruso/easyftp/internal/cadconvert"
)

func main() {
	socket := flag.String("socket", "/run/cadconvert/convert.sock", "Unix socket to listen on")
	scratch := flag.String("scratch", "/tmp", "scratch directory")
	check := flag.Bool("healthcheck", false, "probe the running server and exit")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	var err error
	if *check {
		err = healthcheck(*socket)
	} else {
		err = serve(*socket, *scratch, log)
	}
	if err != nil {
		log.Error("cadconvert", "err", err)
		os.Exit(1)
	}
}

func serve(socket, scratch string, log *slog.Logger) error {
	// A converter process runs as the same user. Not dumpable: it cannot ptrace
	// this process or write its memory through /proc.
	if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, syscall.PR_SET_DUMPABLE, 0, 0); errno != 0 {
		return errno
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	// The worker runs under another uid; only it and this container mount the directory.
	if err := os.Chmod(socket, 0o666); err != nil {
		return err
	}
	own, err := os.Lstat(socket)
	if err != nil {
		return err
	}
	srv := &cadconvert.Server{Converter: &cadconvert.Converter{Scratch: scratch}, Log: log}
	srv.After = func() {
		// As the container's init process: kill everything else, so that nothing
		// a malicious drawing started outlives its job, and reap it.
		if os.Getpid() == 1 {
			_ = syscall.Kill(-1, syscall.SIGKILL)
			var ws syscall.WaitStatus
			for {
				if pid, err := syscall.Wait4(-1, &ws, 0, nil); pid <= 0 && !errors.Is(err, syscall.EINTR) {
					break
				}
			}
		}
		// A job that replaced the socket would receive the next drawings: restart instead.
		if now, err := os.Lstat(socket); err != nil || !os.SameFile(own, now) {
			log.Error("the socket was tampered with; exiting")
			os.Exit(1)
		}
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 5 * time.Minute, IdleTimeout: time.Minute}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	log.Info("listening", "socket", socket)
	if err := hs.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func healthcheck(socket string) error {
	c := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}}
	res, err := c.Get("http://cadconvert/healthz")
	if err != nil {
		// A conversion holds no lock on /healthz, so this is a real failure.
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode != http.StatusOK {
		return errors.New("unhealthy")
	}
	return nil
}
