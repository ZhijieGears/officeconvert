// Package convsvc runs the Office-conversion base service the benchmarks convert with: two unoserver v3.7
// instances, as the Gear's tests run them (./README.md, 候选与选择).
package convsvc

import (
	"os"
	"sync"

	"github.com/ZhijieGears/officeconvert/internal/unoserver"
)

var (
	mu  sync.Mutex
	svc *unoserver.Service
	dir string
)

func Addresses() []string {
	mu.Lock()
	defer mu.Unlock()
	if svc == nil {
		var err error
		if dir, err = os.MkdirTemp("", "officeconvert-bench-"); err == nil {
			svc, err = unoserver.Start(2, dir, 600)
		}
		if err != nil {
			panic(err)
		}
	}
	return svc.Addresses
}

func Stop() {
	mu.Lock()
	defer mu.Unlock()
	if svc != nil {
		svc.Stop()
		_ = os.RemoveAll(dir)
		svc = nil
	}
}
