// Package external converts old Office files to Office Open XML with converters that need no LibreOffice, run as
// processes per file, for their correctness runs (./README.md, 候选与选择): office_oxide 0.1.17 and HuiTurn's
// msdoc2docx 0.36.7, msxls2xlsx 0.1.2 and ppt2pptx 0.4.2 through uv, and jubarte 0.21.0 ($OFFICECONVERT_JUBARTE),
// which reads .doc only.
package external

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/ZhijieGears/officeconvert/bench/adapt/convsvc"
	"github.com/ZhijieGears/officeconvert/ops"
)

type input struct {
	path, to string
}

// Prepare writes the case's file under the extension of its format; formats a converter does not take carry no path.
func Prepare(k map[string]any) any {
	in, _ := k["input"].(string)
	b, _ := base64.StdEncoding.DecodeString(in)
	f, _ := ops.Sniff(b, ops.DefaultLimits())
	to := map[string]string{"doc": "docx", "xls": "xlsx", "ppt": "pptx"}[f.Ext]
	if to == "" {
		return input{}
	}
	sum := sha256.Sum256(b)
	dir := filepath.Join(os.TempDir(), "officeconvert-external")
	path := filepath.Join(dir, hex.EncodeToString(sum[:8])+"."+f.Ext)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return input{}
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return input{}
	}
	return input{path: path, to: to}
}

func result(cmd *exec.Cmd, dst, to string) any {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd = exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...) //nolint:gosec // a converter with arguments built here
	_ = os.Remove(dst)
	if err := cmd.Run(); err != nil {
		return map[string]any{"problems": []string{"unreadable"}}
	}
	b, err := os.ReadFile(dst) //nolint:gosec // the converter's output
	if err != nil || len(b) < 4 || string(b[:2]) != "PK" {
		return map[string]any{"problems": []string{"unreadable"}}
	}
	return map[string]any{"to": to, "problems": []string{}, "file": b}
}

func python(tool string, in any) any {
	i, _ := in.(input)
	if i.path == "" {
		return map[string]any{"problems": []string{"format"}}
	}
	uv, err := exec.LookPath("uv")
	if err != nil {
		return map[string]any{"problems": []string{"unreadable"}}
	}
	with := []string{"--with", "office-oxide==0.1.17"}
	if tool != "office_oxide" {
		with = []string{"--with", "msdoc2docx==0.36.7", "--with", "msxls2xlsx==0.1.2", "--with", "ppt2pptx==0.4.2"}
	}
	dst := i.path + "." + tool + "." + i.to
	args := append([]string{"run", "-q", "--no-project"}, with...)
	args = append(args, "python", "-I", filepath.Join(convsvc.Root(), "bench", "adapt", "external", "convert.py"), tool, i.path, dst)
	return result(exec.Command(uv, args...), dst, i.to) //nolint:gosec // uv with arguments built here
}

func RunOfficeOxide(in any) any { return python("office_oxide", in) }

func RunHuiTurn(in any) any { return python("huiturn", in) }

func RunJubarte(in any) any {
	i, _ := in.(input)
	bin := os.Getenv("OFFICECONVERT_JUBARTE")
	if i.path == "" || i.to != "docx" || bin == "" {
		return map[string]any{"problems": []string{"format"}}
	}
	dst := i.path + ".jubarte.docx"
	return result(exec.Command(bin, "convert", i.path, "-o", dst, "--force"), dst, i.to) //nolint:gosec // jubarte named by the environment
}
