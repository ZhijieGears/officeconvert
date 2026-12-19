// Command lokd is the Office-conversion base service of the officeconvert Gear (./README.md, 基础服务): LibreOffice
// loaded through LibreOfficeKit by gotenberg/lok v0.0.16, in worker processes that a supervisor serves over HTTP on a
// Unix socket.
//
//	lokd serve --socket PATH --program DIR --profile FILE [--workers N] [--restart-after N] [--timeout D]
//
// serve answers POST /convert (the file in the body, the target in the query) and GET /healthz. Each worker is a
// "lokd worker" child holding one LibreOffice; it converts one file at a time, is started again after restart-after
// conversions, and is killed when a conversion runs past its time or its caller goes away.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: lokd serve|worker [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "worker":
		err = work(os.Args[2:], os.Stdin, os.Stdout)
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "lokd:", err)
		os.Exit(1)
	}
}
