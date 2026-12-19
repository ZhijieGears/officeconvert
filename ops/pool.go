package ops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// ErrUnavailable: no address of the converter could be reached (officeconvert.unavailable in
// contract/openapi.yaml).
var ErrUnavailable = errors.New("no converter address could be reached")

// errTooSlow: the file was not converted within the configured seconds (contract/openapi.yaml, too_slow).
var errTooSlow = errors.New("conversion took longer than the limit")

// Pool spreads conversions over the converter's addresses, one at a time each: an unoserver v3.7 instance runs one
// LibreOffice and its XML-RPC server answers one call at a time.
type Pool struct {
	idle   chan *instance
	n      int
	client *http.Client
	retry  time.Duration
}

type instance struct {
	url string
	// suspect: the last conversion here was abandoned or ended the converter; the next one first waits for the
	// address to answer, so a file never pays for the one before it (./README.md, 基础服务).
	suspect bool
}

func NewPool(urls []string) *Pool {
	p := &Pool{idle: make(chan *instance, len(urls)), n: len(urls), client: &http.Client{}, retry: 100 * time.Millisecond}
	for _, u := range urls {
		p.idle <- &instance{url: u}
	}
	return p
}

func (p *Pool) acquire(ctx context.Context) (*instance, error) {
	select {
	case in := <-p.idle:
		return in, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *Pool) release(in *instance) { p.idle <- in }

// convert runs one conversion on the first free address, within limit once it has one. An address that is down
// is skipped; when every address was down, ErrUnavailable (./README.md, 基础服务).
func (p *Pool) convert(ctx context.Context, c call, limit time.Duration) ([]byte, error) {
	down := map[string]bool{}
	body := c.body()
	for len(down) < p.n {
		in, err := p.acquire(ctx)
		if err != nil {
			return nil, err
		}
		if down[in.url] {
			p.release(in)
			select {
			case <-time.After(p.retry):
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if in.suspect {
			if err := ping(ctx, p.client, in.url); err != nil {
				p.release(in)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				down[in.url] = true
				continue
			}
			in.suspect = false
		}
		fileCtx, cancel := context.WithTimeout(ctx, limit)
		out, err := post(fileCtx, p.client, in.url, body)
		cancel()
		switch {
		case err == nil:
			p.release(in)
			return out, nil
		case errors.Is(err, errDown):
			down[in.url] = true
			p.release(in)
			continue
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
			in.suspect = true
			p.release(in)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errTooSlow
		default:
			if f, ok := errors.AsType[errFault](err); !ok {
				in.suspect = true
			} else if f.bridged() && !unoAlive(ctx, p.client, in.url) {
				in.suspect = true
				err = fmt.Errorf("%w: %s", errGone, f.text)
			}
			p.release(in)
			return nil, err
		}
	}
	return nil, ErrUnavailable
}
