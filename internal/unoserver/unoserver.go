// Package unoserver runs the Office-conversion base service for tests and benchmarks the way a deployment runs it
// (README.md, "基础服务"): unoserver instances, each with its own LibreOffice profile seeded with service.Profile, each
// started again when it exits.
package unoserver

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

	"github.com/ZhijieGears/officeconvert/service"
)

// Executable is the unoserver to run: $OFFICECONVERT_UNOSERVER, or unoserver on the PATH.
func Executable() (string, error) {
	if p := os.Getenv("OFFICECONVERT_UNOSERVER"); p != "" {
		return p, nil
	}
	p, err := exec.LookPath("unoserver")
	if err != nil {
		return "", errors.New("the Office-conversion base service is needed: install unoserver 3.7 with a Python that has " +
			"LibreOffice's uno module (README.md, 基础服务) and put it on the PATH, or set OFFICECONVERT_UNOSERVER")
	}
	return p, nil
}

// Service is a set of running instances.
type Service struct {
	Addresses []string
	instances []*instance
}

type instance struct {
	dir, port, unoPort string
	args               []string
	mu                 sync.Mutex
	cmd                *exec.Cmd
	stopping           bool
	done               chan struct{}
}

// Start runs n instances under dir (on disk: profiles and the files being converted live there), each ending
// LibreOffice after timeout seconds of one conversion (unoserver's --conversion-timeout), and waits until all
// answer.
func Start(n int, dir string, timeout int) (*Service, error) {
	exe, err := Executable()
	if err != nil {
		return nil, err
	}
	s := &Service{}
	for i := range n {
		in := &instance{dir: filepath.Join(dir, "unoserver-"+strconv.Itoa(i))}
		profile := filepath.Join(in.dir, "profile", "user")
		if err := os.MkdirAll(profile, 0o700); err == nil {
			err = os.MkdirAll(filepath.Join(in.dir, "tmp"), 0o700)
		}
		if err := os.WriteFile(filepath.Join(profile, "registrymodifications.xcu"), service.Profile, 0o600); err != nil {
			s.Stop()
			return nil, err
		}
		if in.port, err = freePort(); err == nil {
			in.unoPort, err = freePort()
		}
		if err != nil {
			s.Stop()
			return nil, err
		}
		in.args = []string{exe, "--interface", "127.0.0.1", "--port", in.port, "--uno-port", in.unoPort,
			"--user-installation", filepath.Join(in.dir, "profile"), "--temp-dir", filepath.Join(in.dir, "tmp"),
			"--conversion-timeout", strconv.Itoa(timeout), "--libreoffice-pid-file", filepath.Join(in.dir, "office.pid")}
		if err := in.start(); err != nil {
			s.Stop()
			return nil, err
		}
		s.instances = append(s.instances, in)
		s.Addresses = append(s.Addresses, "http://127.0.0.1:"+in.port)
	}
	for i := range s.instances {
		if err := s.Wait(i, 120*time.Second); err != nil {
			s.Stop()
			return nil, err
		}
	}
	return s, nil
}

func freePort() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer func() { _ = l.Close() }()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port), nil
}

// start runs unoserver in its own process group, so Stop ends LibreOffice with it, and starts it again whenever it
// exits until Stop, as systemd's Restart=always does in a deployment.
func (in *instance) start() error {
	cmd := exec.Command(in.args[0], in.args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	log, err := os.OpenFile(filepath.Join(in.dir, "unoserver.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		_ = log.Close()
		return err
	}
	in.mu.Lock()
	in.cmd, in.done = cmd, make(chan struct{})
	done := in.done
	in.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		_ = log.Close()
		// Whatever unoserver left of its group (a LibreOffice it did not end) goes with it.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		in.mu.Lock()
		stopping := in.stopping
		in.mu.Unlock()
		close(done)
		if !stopping {
			_ = in.start()
		}
	}()
	return nil
}

// Wait waits until instance i answers.
func (s *Service) Wait(i int, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	body := []byte(`<?xml version="1.0"?><methodCall><methodName>system.listMethods</methodName><params/></methodCall>`)
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.Addresses[i], bytes.NewReader(body))
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("unoserver at %s did not answer within %s (its log: %s)", s.Addresses[i], limit,
				filepath.Join(s.instances[i].dir, "unoserver.log"))
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Office is the process id of instance i's LibreOffice (soffice.bin), a child of the process unoserver writes to
// its --libreoffice-pid-file.
func (s *Service) Office(i int) (int, error) {
	// unoserver 3.7 writes the file once its start-up pauses are over, a few seconds after it answers.
	var b []byte
	var err error
	for range 100 {
		if b, err = os.ReadFile(filepath.Join(s.instances[i].dir, "office.pid")); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, err
	}
	for range 4 {
		comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		if strings.TrimSpace(string(comm)) == "soffice.bin" {
			return pid, nil
		}
		// proc(5): /proc/PID/task/TID/children lists the children of each thread.
		kids, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
		next := 0
		for _, k := range kids {
			b, _ := os.ReadFile(k)
			if f := strings.Fields(string(b)); len(f) > 0 {
				next, _ = strconv.Atoi(f[0])
			}
		}
		if next == 0 {
			break
		}
		pid = next
	}
	return 0, errors.New("no soffice.bin under the pid unoserver wrote")
}

// Stop ends every instance and its LibreOffice.
func (s *Service) Stop() {
	for _, in := range s.instances {
		in.mu.Lock()
		in.stopping = true
		cmd, done := in.cmd, in.done
		in.mu.Unlock()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
	}
}
