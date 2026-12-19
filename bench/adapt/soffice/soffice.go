// Package soffice converts each file with a LibreOffice started for it: soffice --headless --convert-to, on a
// profile seeded with service.Profile (the kb知识库 measurement 16.04.02.18's "started per file").
package soffice

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ZhijieGears/officeconvert/bench/adapt/readings"
	"github.com/ZhijieGears/officeconvert/internal/lokd"
	"github.com/ZhijieGears/officeconvert/ops"
	"github.com/ZhijieGears/officeconvert/service"
)

// Meter adds up the soffice processes.
var Meter = readings.ForProcesses()

var work = sync.OnceValue(func() string {
	dir, err := os.MkdirTemp("", "officeconvert-soffice-")
	if err == nil {
		err = os.MkdirAll(filepath.Join(dir, "profile", "user"), 0o700)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "profile", "user", "registrymodifications.xcu"), service.Profile, 0o600)
	}
	if err != nil {
		panic(err)
	}
	return dir
})

type input struct {
	path, to string
}

// prepare writes the case's file, named by the extension of its format: LibreOffice 26.2.6's command line takes
// the format from the name.
func prepare(k map[string]any, to string) any {
	in, _ := k["input"].(string)
	b, _ := base64.StdEncoding.DecodeString(in)
	f, _ := ops.Sniff(b, ops.DefaultLimits())
	sum := sha256.Sum256(b)
	name := filepath.Join(work(), "in", hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		panic(err)
	}
	path := name + "." + string(f.Format)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		panic(err)
	}
	if to == "" {
		to = map[ops.Kind]string{ops.KindText: "docx", ops.KindSheet: "xlsx", ops.KindSlides: "pptx"}[f.Kind]
	}
	return input{path: path, to: to}
}

func run(in any) ([]byte, string) {
	i, _ := in.(input)
	out := filepath.Join(work(), "out")
	Meter.Calls.Add(1)
	cmd := exec.Command(filepath.Join(lokd.Program(), "soffice"), "-env:UserInstallation=file://"+filepath.Join(work(), "profile"), //nolint:gosec // LibreOffice's soffice
		"--headless", "--norestore", "--convert-to", i.to, "--outdir", out, i.path)
	cmd.Env = append(os.Environ(), "TMPDIR="+work())
	err := cmd.Run()
	if u, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		// getrusage(2): the times and the largest resident set (KiB) of soffice and the processes it waited for.
		Meter.Add(time.Duration(u.Utime.Nano()+u.Stime.Nano()), u.Maxrss*1024)
	}
	if err != nil {
		return nil, i.to
	}
	path := filepath.Join(out, strings.TrimSuffix(filepath.Base(i.path), filepath.Ext(i.path))+"."+i.to)
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, i.to
	}
	_ = os.Remove(path)
	return b, i.to
}

func PrepareOoxml(k map[string]any) any { return prepare(k, "") }

func RunOoxml(in any) any {
	b, to := run(in)
	if b == nil {
		return map[string]any{"problems": []string{"unreadable"}}
	}
	return map[string]any{"to": to, "problems": []string{}, "file": b}
}

func PreparePdf(k map[string]any) any { return prepare(k, "pdf") }

func RunPdf(in any) any {
	b, _ := run(in)
	if b == nil {
		return map[string]any{"problems": []string{"unreadable"}}
	}
	return map[string]any{"pages": ops.CountPages(b), "problems": []string{}, "size": len(b)}
}
