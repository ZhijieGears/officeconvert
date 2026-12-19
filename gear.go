package officeconvert

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"

	gearkit "github.com/ZhijieGears/gearkit/go"

	"github.com/ZhijieGears/officeconvert/gen"
	"github.com/ZhijieGears/officeconvert/ops"
)

//go:embed gear.yaml
var Manifest []byte

type Gear struct {
	pool   *ops.Pool
	limits ops.Limits
}

var _ gen.Handler = (*Gear)(nil)

// CodeUnavailable is the error of contract/openapi.yaml's Problem response when no converter address answers.
const CodeUnavailable = "officeconvert.unavailable"

// New builds the Gear on the converter addresses of the config (gear.yaml config converter). It reads no data and
// builds nothing from code, so it has no load units (launchpad gears/README.md section 2.5).
func New(dataDir string, c gearkit.Config) (*Gear, *gearkit.Units, error) {
	units := gearkit.NewUnits(c)
	if _, err := units.Data(dataDir, Manifest); err != nil {
		return nil, nil, err
	}
	addrs, l, err := configOf(c)
	if err != nil {
		return nil, nil, err
	}
	pool, err := ops.NewPool(addrs)
	if err != nil {
		return nil, nil, fmt.Errorf("config: %w", err)
	}
	g := &Gear{pool: pool, limits: l}
	if err := units.Start(); err != nil {
		return nil, nil, err
	}
	return g, units, nil
}

func configOf(c gearkit.Config) ([]string, ops.Limits, error) {
	l := ops.DefaultLimits()
	var raw struct {
		Converter struct {
			Addresses []string `json:"addresses"`
		} `json:"converter"`
		Limits *ops.Limits `json:"limits"`
	}
	raw.Limits = &l
	if err := json.Unmarshal(c.Raw, &raw); err != nil {
		return nil, l, fmt.Errorf("config: %w", err)
	}
	addrs := raw.Converter.Addresses
	if len(addrs) == 0 || len(addrs) > 64 {
		return nil, l, errors.New("config: converter.addresses must list 1 to 64 addresses of the Office-conversion base service")
	}
	for _, a := range addrs {
		u, err := url.Parse(a)
		unix := u != nil && u.Scheme == "unix" && u.Path != ""
		web := u != nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
		if err != nil || !unix && !web {
			return nil, l, fmt.Errorf("config: converter address %q is neither unix:///path nor an http(s) URL", a)
		}
	}
	switch {
	case l.FileBytes < 1 || l.FileBytes > 100<<20:
		return nil, l, errors.New("config: limits.file_bytes must be 1 to 104857600")
	case l.UnpackedBytes < 1 || l.UnpackedBytes > 4<<30:
		return nil, l, errors.New("config: limits.unpacked_bytes must be 1 to 4294967296")
	case l.Parts < 1 || l.Parts > 100000:
		return nil, l, errors.New("config: limits.parts must be 1 to 100000")
	case l.Ratio < 1 || l.Ratio > 1100:
		return nil, l, errors.New("config: limits.ratio must be 1 to 1100")
	case l.Pages < 1 || l.Pages > 100000:
		return nil, l, errors.New("config: limits.pages must be 1 to 100000")
	case l.Seconds < 1 || l.Seconds > 3600:
		return nil, l, errors.New("config: limits.seconds must be 1 to 3600")
	}
	return addrs, l, nil
}

func Open(dataDir string, c gearkit.Config) (http.Handler, error) {
	g, _, err := New(dataDir, c)
	if err != nil {
		return nil, err
	}
	return Handler(g)
}

func Handler(g *Gear) (http.Handler, error) {
	return gen.NewServer(g,
		gen.WithErrorHandler(gearkit.ErrorHandler),
		gen.WithNotFound(gearkit.NotFound),
		gen.WithMethodNotAllowed(gearkit.MethodNotAllowed),
	)
}

// each converts the files of a batch at once, as many as the converter has free addresses, one result per file in
// the same order; the first request error ends the batch (contract/openapi.yaml, info.description).
func each(ctx context.Context, files gen.Sources, one func(context.Context, ops.Source) (ops.Converted, error)) ([]ops.Converted, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := make([]ops.Converted, len(files))
	errs := make([]error, len(files))
	var wg sync.WaitGroup
	for i, f := range files {
		wg.Go(func() {
			out[i], errs[i] = one(ctx, ops.Source{Data: f.File, Password: f.Password.Or("")})
			if errs[i] != nil {
				cancel()
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil && !errors.Is(err, context.Canceled) {
			return nil, err
		}
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func format(f gen.Format) gen.OptFormat {
	if f == "" {
		return gen.OptFormat{}
	}
	return gen.NewOptFormat(f)
}

func (g *Gear) ToOoxml(ctx context.Context, req *gen.ConvertRequest) (*gen.ToOoxmlOK, error) {
	res, err := each(ctx, req.Files, func(ctx context.Context, s ops.Source) (ops.Converted, error) {
		return g.pool.ToOoxml(ctx, s, g.limits)
	})
	if err != nil {
		return nil, err
	}
	out := make([]gen.OoxmlResult, len(res))
	for i, r := range res {
		out[i] = gen.OoxmlResult{From: format(r.From), File: r.File, Problems: r.Problems}
		if r.File != nil {
			out[i].To = gen.NewOptOoxmlResultTo(gen.OoxmlResultTo(r.To))
		}
	}
	return &gen.ToOoxmlOK{Results: out}, nil
}

func (g *Gear) ToPdf(ctx context.Context, req *gen.PdfRequest) (*gen.ToPdfOK, error) {
	pdfA := req.PdfA.Or(gen.PdfRequestPdfANone)
	res, err := each(ctx, req.Files, func(ctx context.Context, s ops.Source) (ops.Converted, error) {
		return g.pool.ToPdf(ctx, s, pdfA, g.limits)
	})
	if err != nil {
		return nil, err
	}
	out := make([]gen.PdfResult, len(res))
	for i, r := range res {
		out[i] = gen.PdfResult{From: format(r.From), File: r.File, Problems: r.Problems}
		if r.File != nil {
			out[i].Pages = gen.NewOptInt(r.Pages)
		}
	}
	return &gen.ToPdfOK{Results: out}, nil
}

func (g *Gear) NewError(ctx context.Context, err error) *gen.ProblemStatusCode {
	var p gearkit.Problem
	if errors.Is(err, ops.ErrUnavailable) {
		p = gearkit.Problem{Status: http.StatusServiceUnavailable, Code: CodeUnavailable, Retryable: true, Detail: err.Error()}
	} else {
		p = gearkit.ProblemFor(ctx, err)
	}
	return &gen.ProblemStatusCode{StatusCode: p.Status, Response: gen.Problem{
		Type: "about:blank", Status: p.Status, Code: p.Code, Retryable: p.Retryable,
		Detail: gen.NewOptString(p.Detail),
	}}
}
