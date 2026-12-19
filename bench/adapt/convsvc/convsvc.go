// Package convsvc runs the base services the benchmarks convert with, each in a systemd scope of its own whose
// cgroup the readings read (./README.md, 候选与选择): the Gear's lokd, and the unoserver instances of the unoserver
// candidate.
package convsvc

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ZhijieGears/officeconvert/internal/lokd"
	"github.com/ZhijieGears/officeconvert/service"
)

func Root() string {
	dir, _ := os.Getwd()
	for {
		if _, err := os.Stat(filepath.Join(dir, "gear.yaml")); err == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			panic("no gear.yaml above the working directory")
		}
		dir = up
	}
}

var (
	mu       sync.Mutex
	lokdSvc  *lokd.Service
	uno      *exec.Cmd
	unoDone  chan struct{}
	unoAddrs []string
	unoGroup string
	dirs     []string
)

func scope(name string) string { return fmt.Sprintf("officeconvert-bench-%s-%d", name, os.Getpid()) }

func Lokd() *lokd.Service {
	mu.Lock()
	defer mu.Unlock()
	if lokdSvc == nil {
		dir, err := os.MkdirTemp("", "officeconvert-bench-")
		if err == nil {
			dirs = append(dirs, dir)
			o := lokd.Options{Workers: 2, RestartAfter: 1000, Timeout: 10 * time.Minute, Profile: service.Profile, Scope: scope("lokd")}
			if lokdSvc, err = lokd.Start(Root(), dir, o); err != nil {
				// Without a systemd user manager (a CI runner) there is no scope: the service runs as is, and its
				// OUTSIDE readings stay empty (./README.md, 候选与选择).
				o.Scope = ""
				lokdSvc, err = lokd.Start(Root(), dir, o)
			}
		}
		if err != nil {
			panic(err)
		}
	}
	return lokdSvc
}

// Unoserver starts two unoserver v3.7 instances ($OFFICECONVERT_UNOSERVER) on first use, each with its own profile
// seeded with service.Profile, in one scope; it returns their XML-RPC addresses and the scope's cgroup.
func Unoserver() ([]string, string, error) {
	mu.Lock()
	defer mu.Unlock()
	if uno != nil {
		return unoAddrs, unoGroup, nil
	}
	exe := os.Getenv("OFFICECONVERT_UNOSERVER")
	if exe == "" {
		return nil, "", errors.New("OFFICECONVERT_UNOSERVER names no unoserver")
	}
	dir, err := os.MkdirTemp("", "officeconvert-bench-uno-")
	if err != nil {
		return nil, "", err
	}
	dirs = append(dirs, dir)
	var script strings.Builder
	var addrs []string
	for i, port := range []int{39101, 39103} {
		prof := filepath.Join(dir, fmt.Sprint("profile-", i))
		if err := os.MkdirAll(filepath.Join(prof, "user"), 0o700); err != nil {
			return nil, "", err
		}
		if err := os.WriteFile(filepath.Join(prof, "user", "registrymodifications.xcu"), service.Profile, 0o600); err != nil {
			return nil, "", err
		}
		fmt.Fprintf(&script, "TMPDIR=%s %s --interface 127.0.0.1 --port %d --uno-port %d --user-installation %s --conversion-timeout 600 & ",
			prof, exe, port, port+1, prof)
		addrs = append(addrs, fmt.Sprintf("http://127.0.0.1:%d", port))
	}
	script.WriteString("wait")
	cmd := exec.Command("systemd-run", "--user", "--scope", "--quiet", "--slice=heavy.slice", "--unit="+scope("unoserver"), "bash", "-c", script.String())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	log, err := os.Create(filepath.Join(dir, "unoserver.log"))
	if err != nil {
		return nil, "", err
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	uno, unoDone, unoAddrs = cmd, make(chan struct{}), addrs
	go func() { _ = cmd.Wait(); _ = log.Close(); close(unoDone) }()
	for _, a := range addrs {
		if err := waitXMLRPC(a); err != nil {
			return nil, "", err
		}
	}
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", cmd.Process.Pid))
	_, path, _ := strings.Cut(strings.TrimSpace(string(b)), "::")
	unoGroup = filepath.Join("/sys/fs/cgroup", path)
	return unoAddrs, unoGroup, nil
}

func Stop() {
	mu.Lock()
	defer mu.Unlock()
	if lokdSvc != nil {
		lokdSvc.Stop()
		lokdSvc = nil
	}
	if uno != nil {
		// unoserver passes SIGTERM on to LibreOffice; what of the group is still there after 10 s (LibreOffice
		// 26.8.3's oosplash outlived its soffice.bin once) is killed.
		g := -uno.Process.Pid
		_ = syscall.Kill(g, syscall.SIGTERM)
		for range 100 {
			if syscall.Kill(g, 0) != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		_ = syscall.Kill(g, syscall.SIGKILL)
		<-unoDone
		uno = nil
	}
	for _, d := range dirs {
		_ = os.RemoveAll(d)
	}
	dirs = nil
}

func waitXMLRPC(addr string) error {
	body := `<?xml version="1.0"?><methodCall><methodName>system.listMethods</methodName><params/></methodCall>`
	for range 600 {
		if resp, err := http.Post(addr, "text/xml", strings.NewReader(body)); err == nil { //nolint:noctx // a start-up probe
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-unoDone:
			return errors.New("unoserver exited")
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("unoserver at %s did not answer within 60 s", addr)
}
