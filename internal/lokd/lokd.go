// Package lokd runs the Office-conversion base service for tests and benchmarks as a deployment runs it
// (./README.md, 基础服务): the lokd of this repository on LibreOffice, in a network namespace of its own (bubblewrap's
// --unshare-net), answering on a Unix socket.
package lokd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Program is LibreOffice's program directory: $OFFICECONVERT_LIBREOFFICE, else the distribution's.
func Program() string {
	if p := os.Getenv("OFFICECONVERT_LIBREOFFICE"); p != "" {
		return p
	}
	return "/usr/lib/libreoffice/program"
}

var build struct {
	once sync.Once
	path string
	err  error
}

// Binary is $OFFICECONVERT_LOKD, else lokd built once from the lokd module under root into dir (cgo, with the
// LibreOfficeKit headers on the include path: CGO_CFLAGS, or the distribution's libreofficekit-dev).
func Binary(root, dir string) (string, error) {
	if p := os.Getenv("OFFICECONVERT_LOKD"); p != "" {
		return p, nil
	}
	build.once.Do(func() {
		build.path = filepath.Join(dir, "lokd")
		cmd := exec.Command("go", "build", "-o", build.path, ".")
		cmd.Dir = filepath.Join(root, "lokd")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			build.err = fmt.Errorf("building lokd: %w\n%s", err, out)
		}
	})
	return build.path, build.err
}

// Options say how to run one lokd.
type Options struct {
	Workers      int
	RestartAfter int
	Timeout      time.Duration
	// Profile is the registrymodifications.xcu each worker starts from (service.Profile, or another for a control).
	Profile []byte
	// Open leaves the network on: only for a control that shows a test document fetches what it links.
	Open bool
	// Scope runs the service in a systemd scope of that name under heavy.slice, whose cgroup the benchmarks read.
	Scope string
}

// Service is one running lokd.
type Service struct {
	Address string
	Cgroup  string
	cmd     *exec.Cmd
	done    chan struct{}
	dir     string
}

// Start runs a lokd under dir, built from the module under root, and waits until it answers.
func Start(root, dir string, o Options) (*Service, error) {
	bin, err := Binary(root, dir)
	if err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(dir, "lokd-")
	if err != nil {
		return nil, err
	}
	profile := filepath.Join(work, "registrymodifications.xcu")
	if err := os.WriteFile(profile, o.Profile, 0o600); err != nil {
		return nil, err
	}
	socket := filepath.Join(work, "lokd.sock")
	args := []string{bin, "serve", "--socket", socket, "--program", Program(), "--profile", profile, "--work", work,
		"--workers", strconv.Itoa(max(o.Workers, 1)), "--restart-after", strconv.Itoa(max(o.RestartAfter, 1)),
		"--timeout", max(o.Timeout, time.Second).String()}
	if !o.Open {
		args = append([]string{"bwrap", "--unshare-net", "--die-with-parent", "--dev-bind", "/", "/"}, args...)
	}
	if o.Scope != "" {
		args = append([]string{"systemd-run", "--user", "--scope", "--quiet", "--slice=heavy.slice", "--unit=" + o.Scope}, args...)
	}
	cmd := exec.Command(args[0], args[1:]...) //nolint:gosec // lokd, bubblewrap and systemd-run with arguments built here
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	log, err := os.Create(filepath.Join(work, "lokd.log"))
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		_ = log.Close()
		return nil, err
	}
	s := &Service{Address: "unix://" + socket, cmd: cmd, done: make(chan struct{}), dir: work}
	go func() {
		_ = cmd.Wait()
		_ = log.Close()
		close(s.done)
	}()
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}}
	for range 600 {
		if resp, err := client.Get("http://lokd/healthz"); err == nil {
			_ = resp.Body.Close()
			if o.Scope != "" {
				s.Cgroup = cgroupOf(cmd.Process.Pid)
			}
			return s, nil
		}
		select {
		case <-s.done:
			b, _ := os.ReadFile(filepath.Join(work, "lokd.log")) //nolint:gosec // the log this package wrote
			return nil, fmt.Errorf("lokd exited: %s", b)
		case <-time.After(100 * time.Millisecond):
		}
	}
	s.Stop()
	return nil, errors.New("lokd did not answer within 60 s")
}

// cgroupOf is the cgroup v2 directory of a process (https://docs.kernel.org/admin-guide/cgroup-v2.html, /proc/PID/cgroup).
func cgroupOf(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return ""
	}
	_, path, _ := strings.Cut(strings.TrimSpace(string(b)), "::")
	return filepath.Join("/sys/fs/cgroup", path)
}

// Workers are the process ids of the lokd worker processes, each holding one LibreOffice.
func (s *Service) Workers() []int {
	var out []int
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		cmdline, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline")) //nolint:gosec // a path under /proc
		args := bytes.Split(cmdline, []byte{0})
		if len(args) > 5 && string(args[1]) == "worker" && strings.HasPrefix(string(args[5]), s.dir) {
			out = append(out, pid)
		}
	}
	return out
}

// Stop ends lokd, which ends its workers.
func (s *Service) Stop() {
	_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-s.done:
	case <-time.After(15 * time.Second):
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		<-s.done
	}
	for _, pid := range s.Workers() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	_ = os.RemoveAll(s.dir)
}
