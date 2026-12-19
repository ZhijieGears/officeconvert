package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
)

type config struct {
	program, profile, work string
	restartAfter           int
	timeout                time.Duration
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	socket := fs.String("socket", "", "the Unix socket to listen on")
	workers := fs.Int("workers", 2, "LibreOffice processes, each converting one file at a time")
	var c config
	fs.StringVar(&c.program, "program", "", "LibreOffice's program directory")
	fs.StringVar(&c.profile, "profile", "", "registrymodifications.xcu, which each worker's fresh profile starts from")
	fs.StringVar(&c.work, "work", os.TempDir(), "the directory of the workers' profiles and of the files being converted")
	fs.IntVar(&c.restartAfter, "restart-after", 100, "conversions after which a worker is started again")
	fs.DurationVar(&c.timeout, "timeout", 120*time.Second, "the longest one conversion may take; callers may ask for less")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *socket == "" || c.program == "" || c.profile == "" || *workers < 1 || c.restartAfter < 1 {
		return errors.New("serve needs --socket, --program and --profile, and at least one worker")
	}
	p := &pool{c: c, idle: make(chan *worker, *workers), log: slog.New(slog.NewJSONHandler(os.Stderr, nil))}
	for i := range *workers {
		w, err := p.start(i)
		if err != nil {
			p.stop()
			return err
		}
		p.idle <- w
	}
	_ = os.Remove(*socket)
	ln, err := net.Listen("unix", *socket)
	if err != nil {
		p.stop()
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /convert", p.convert)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	err = srv.Serve(ln)
	p.stop()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

type pool struct {
	c        config
	idle     chan *worker
	log      *slog.Logger
	mu       sync.Mutex
	all      map[int]*worker
	stopping bool
}

type worker struct {
	// retired starts the worker's replacement once, whether it died on its own or the pool ended it.
	retired sync.Once
	slot    int
	cmd     *exec.Cmd
	dir     string
	in      io.WriteCloser
	out     *bufio.Scanner
	done    int
	ended   chan struct{}
}

func (p *pool) start(slot int) (*worker, error) {
	dir, err := os.MkdirTemp(p.c.work, fmt.Sprintf("lokd-%d-", slot))
	if err != nil {
		return nil, err
	}
	xcu, err := os.ReadFile(p.c.profile)
	if err == nil {
		err = os.MkdirAll(filepath.Join(dir, "profile", "user"), 0o700)
	}
	if err == nil {
		err = os.MkdirAll(filepath.Join(dir, "tmp"), 0o700)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "profile", "user", "registrymodifications.xcu"), xcu, 0o600) //nolint:gosec // under the directory MkdirTemp made
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self, "worker", "--program", p.c.program, "--profile", filepath.Join(dir, "profile")) //nolint:gosec // this program, as a worker
	// LibreOffice leaves its lu*.tmp directory in TMPDIR when it is killed, so each worker has its own, removed with
	// it. gotenberg/lok v0.0.16's README: LibreOffice installs signal handlers without SA_ONSTACK, which asynchronous
	// preemption trips over.
	cmd.Env = append(os.Environ(), "TMPDIR="+filepath.Join(dir, "tmp"), "GODEBUG=asyncpreemptoff=1")
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	w := &worker{slot: slot, cmd: cmd, dir: dir, in: in, out: bufio.NewScanner(stdout), ended: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		_ = os.RemoveAll(dir)
		close(w.ended)
		// A worker that died on its own, even while idle (it stays in the idle channel until a request skips it),
		// gets its replacement now.
		p.retire(w)
	}()
	if r, err := w.read(); err != nil || !r.OK {
		w.retired.Do(func() {}) // the caller retries the start itself
		w.kill()
		if err == nil {
			err = errors.New(r.Error)
		}
		return nil, fmt.Errorf("worker %d did not start: %w", slot, err)
	}
	p.mu.Lock()
	if p.all == nil {
		p.all = map[int]*worker{}
	}
	p.all[slot] = w
	p.mu.Unlock()
	return w, nil
}

func (w *worker) read() (result, error) {
	if !w.out.Scan() {
		if err := w.out.Err(); err != nil {
			return result{}, err
		}
		return result{}, io.EOF
	}
	var r result
	return r, json.Unmarshal(w.out.Bytes(), &r)
}

func (w *worker) kill() {
	_ = syscall.Kill(-w.cmd.Process.Pid, syscall.SIGKILL)
	<-w.ended
}

func (p *pool) replace(slot int) {
	for try := 0; ; try++ {
		w, err := p.start(slot)
		if err == nil {
			p.idle <- w
			return
		}
		p.log.Error("worker start", "slot", slot, "err", err)
		time.Sleep(min(time.Duration(try+1)*time.Second, 30*time.Second))
	}
}

func (p *pool) retire(w *worker) {
	w.retired.Do(func() {
		p.mu.Lock()
		stopping := p.stopping
		p.mu.Unlock()
		if !stopping {
			go p.replace(w.slot)
		}
	})
}

func (p *pool) stop() {
	p.mu.Lock()
	p.stopping = true
	all := make([]*worker, 0, len(p.all))
	for _, w := range p.all {
		all = append(all, w)
	}
	p.mu.Unlock()
	for _, w := range all {
		w.kill()
	}
}

// fail answers an error as JSON with a code (./README.md, 基础服务, the codes the Gear maps).
func fail(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": detail})
}

// convert takes the file in the body and the query's to (docx, xlsx, pptx, pdf), ext (the input's extension, which
// LibreOffice's type detection looks at first), pdf_version and page_range; the password in the Lokd-Password header,
// and the time the caller allows, in milliseconds, in Lokd-Timeout (./README.md, 基础服务).
func (p *pool) convert(rw http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	to, ext := q.Get("to"), q.Get("ext")
	switch to {
	case "docx", "xlsx", "pptx", "pdf":
	default:
		fail(rw, http.StatusBadRequest, "invalid_request", "to must be docx, xlsx, pptx or pdf")
		return
	}
	if ext != "" && (len(ext) > 8 || filepath.Base(ext) != ext) {
		fail(rw, http.StatusBadRequest, "invalid_request", "bad ext")
		return
	}
	version, _ := strconv.Atoi(q.Get("pdf_version"))
	limit := p.c.timeout
	if ms, err := strconv.Atoi(req.Header.Get("Lokd-Timeout")); err == nil && ms > 0 {
		limit = min(limit, time.Duration(ms)*time.Millisecond)
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, 512<<20))
	if err != nil {
		fail(rw, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	var w *worker
	for w == nil {
		select {
		case w = <-p.idle:
		case <-req.Context().Done():
			return
		}
		select {
		case <-w.ended:
			w = nil // died while idle; its replacement is on the way
		default:
		}
	}
	in := filepath.Join(w.dir, "in."+ext)
	out := filepath.Join(w.dir, "out."+to)
	clean := func() { _ = os.Remove(in); _ = os.Remove(out) } //nolint:gosec // ext and to are checked above, one name each
	if err := os.WriteFile(in, body, 0o600); err != nil {     //nolint:gosec // as above
		clean()
		p.idle <- w
		fail(rw, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	line, _ := json.Marshal(request{In: in, Out: out, To: to, Password: req.Header.Get("Lokd-Password"), PdfVersion: version, PageRange: q.Get("page_range")})
	answer := make(chan result, 1)
	go func() {
		if _, err := w.in.Write(append(line, '\n')); err != nil {
			answer <- result{Code: "crashed", Error: err.Error()}
			return
		}
		r, err := w.read()
		if err != nil {
			r = result{Code: "crashed", Error: fmt.Sprint("the worker stopped: ", err)}
		}
		answer <- r
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	var r result
	select {
	case r = <-answer:
	case <-timer.C:
		r = result{Code: "timeout", Error: "the conversion ran past " + limit.String()}
	case <-req.Context().Done():
		r = result{Code: "gone"}
	}
	var data []byte
	if r.Code == "" {
		if data, err = os.ReadFile(out); err != nil { //nolint:gosec // the file this worker wrote
			r = result{Code: "save_failed", Error: err.Error()}
		}
	}
	clean()
	switch {
	case r.Code == "crashed" || r.Code == "timeout" || r.Code == "gone", w.done+1 >= p.c.restartAfter:
		w.kill()
	default:
		w.done++
		p.idle <- w
	}
	switch r.Code {
	case "":
		rw.Header().Set("Content-Type", "application/octet-stream")
		_, _ = rw.Write(data) //nolint:gosec // a converted file, served as application/octet-stream
	case "gone":
	case "timeout":
		fail(rw, http.StatusGatewayTimeout, r.Code, r.Error)
	case "crashed":
		fail(rw, http.StatusBadGateway, r.Code, r.Error)
	default:
		fail(rw, http.StatusUnprocessableEntity, r.Code, r.Error)
	}
}
