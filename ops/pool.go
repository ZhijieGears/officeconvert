package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// ErrUnavailable: no address of the converter could be reached (officeconvert.unavailable in
// contract/openapi.yaml).
var ErrUnavailable = errors.New("no converter address could be reached")

// The ways a call to lokd ends besides success and the caller's context (./README.md, 基础服务): errDown, nothing was
// sent; errTooSlow, lokd stopped the conversion at the time limit (504 timeout); errGone, LibreOffice or lokd
// stopped during the call (502 crashed, or a broken connection); errRefused, LibreOffice could not open or save the
// file (422 load_failed, save_failed); errPassword, it refused the password (422 invalid_password).
var (
	errDown     = errors.New("converter address down")
	errTooSlow  = errors.New("conversion took longer than the limit")
	errGone     = errors.New("converter stopped during the call")
	errRefused  = errors.New("converter could not open or save the file")
	errPassword = errors.New("converter refused the password")
)

// Pool sends conversions to the converter's addresses, each a lokd that queues them for its LibreOffice workers.
type Pool struct {
	addrs  []target
	next   atomic.Uint64
	client *http.Client
}

type target struct {
	base   string // the URL path and query go after it
	socket string // a Unix socket, for unix:// addresses
}

// NewPool takes addresses as unix:///path/to/lokd.sock or http://host:port.
func NewPool(addrs []string) (*Pool, error) {
	p := &Pool{}
	for _, a := range addrs {
		u, err := url.Parse(a)
		if err != nil {
			return nil, err
		}
		switch u.Scheme {
		case "unix":
			// Each socket gets a host name of its own, so the transport keeps a connection pool per socket.
			host := "lokd-" + strconv.Itoa(len(p.addrs))
			p.addrs = append(p.addrs, target{base: "http://" + host, socket: u.Path})
		case "http", "https":
			p.addrs = append(p.addrs, target{base: strings.TrimSuffix(a, "/")})
		default:
			return nil, fmt.Errorf("converter address %q is neither unix:// nor http(s)://", a)
		}
	}
	p.client = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var d net.Dialer
			for _, t := range p.addrs {
				if t.socket != "" && "http://"+strings.TrimSuffix(addr, ":80") == t.base {
					return d.DialContext(ctx, "unix", t.socket)
				}
			}
			return d.DialContext(ctx, network, addr)
		},
	}}
	return p, nil
}

// call is one conversion as lokd's POST /convert takes it (lokd/serve.go).
type call struct {
	data       []byte
	to, ext    string
	password   string
	pdfVersion string
	pageRange  string
}

// convert sends the call to the next address, and to the others when one is down; limit is the time the converter
// may take, passed on as Lokd-Timeout.
func (p *Pool) convert(ctx context.Context, c call, limit time.Duration) ([]byte, error) {
	start := p.next.Add(1)
	for i := range p.addrs {
		out, err := p.post(ctx, p.addrs[(int(start)+i)%len(p.addrs)], c, limit)
		if !errors.Is(err, errDown) {
			return out, err
		}
	}
	return nil, ErrUnavailable
}

func (p *Pool) post(ctx context.Context, t target, c call, limit time.Duration) ([]byte, error) {
	q := url.Values{"to": {c.to}, "ext": {c.ext}}
	if c.pdfVersion != "" {
		q.Set("pdf_version", c.pdfVersion)
		q.Set("page_range", c.pageRange)
	}
	if d, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(d))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/convert?"+q.Encode(), bytes.NewReader(c.data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Lokd-Timeout", strconv.FormatInt(max(limit.Milliseconds(), 1), 10))
	if c.password != "" {
		req.Header.Set("Lokd-Password", c.password)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" {
			return nil, fmt.Errorf("%w: %w", errDown, err)
		}
		return nil, fmt.Errorf("%w: %w", errGone, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", errGone, err)
	}
	if resp.StatusCode == http.StatusOK {
		return body, nil
	}
	var e struct{ Code, Error string }
	_ = json.Unmarshal(body, &e)
	switch e.Code {
	case "timeout":
		return nil, fmt.Errorf("%w: %s", errTooSlow, e.Error)
	case "crashed":
		return nil, fmt.Errorf("%w: %s", errGone, e.Error)
	case "invalid_password":
		return nil, fmt.Errorf("%w: %s", errPassword, e.Error)
	case "load_failed", "save_failed":
		return nil, fmt.Errorf("%w: %s", errRefused, e.Error)
	}
	return nil, fmt.Errorf("lokd answered %d: %s", resp.StatusCode, body)
}
