// Package unoserver converts with unoserver v3.7 instances (bench/adapt/convsvc) over their XML-RPC method convert
// (unoserver's server.py): the same LibreOffice, run resident behind Python and UNO.
package unoserver

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"strings"
	"sync"

	"github.com/ZhijieGears/officeconvert/bench/adapt/convsvc"
	"github.com/ZhijieGears/officeconvert/bench/adapt/readings"
	"github.com/ZhijieGears/officeconvert/ops"
)

var (
	start = sync.OnceValues(func() (chan string, error) {
		addrs, _, err := convsvc.Unoserver()
		if err != nil {
			return nil, err
		}
		idle := make(chan string, len(addrs))
		for _, a := range addrs {
			idle <- a
		}
		return idle, nil
	})
	// Meter reads the unoserver scope's cgroup.
	Meter = readings.ForCgroup(func() string { _, g, _ := convsvc.Unoserver(); return g })
)

type input struct {
	body []byte
	to   string
}

// body is the XML-RPC call (http://xmlrpc.com/spec.md) of convert(inpath, indata, outpath, convert_to, filtername,
// filter_options, update_index, infiltername, password).
func body(data []byte, to string, options []string, password string) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0"?><methodCall><methodName>convert</methodName><params><param><value><nil/></value></param><param><value><base64>`)
	b.WriteString(base64.StdEncoding.EncodeToString(data))
	b.WriteString(`</base64></value></param><param><value><nil/></value></param><param><value><string>` + to + `</string></value></param><param><value><nil/></value></param><param><value><array><data>`)
	for _, o := range options {
		b.WriteString(`<value><string>` + o + `</string></value>`)
	}
	b.WriteString(`</data></array></value></param><param><value><boolean>0</boolean></value></param><param><value><nil/></value></param>`)
	if password == "" {
		b.WriteString(`<param><value><nil/></value></param>`)
	} else {
		var e bytes.Buffer
		_ = xml.EscapeText(&e, []byte(password))
		b.WriteString(`<param><value><string>` + e.String() + `</string></value></param>`)
	}
	b.WriteString(`</params></methodCall>`)
	return b.Bytes()
}

func prepare(k map[string]any, pdf bool) any {
	if _, err := start(); err != nil {
		return err
	}
	in, _ := k["input"].(string)
	data, _ := base64.StdEncoding.DecodeString(in)
	password, _ := k["password"].(string)
	f, _ := ops.Sniff(data, ops.DefaultLimits())
	to := map[ops.Kind]string{ops.KindText: "docx", ops.KindSheet: "xlsx", ops.KindSlides: "pptx"}[f.Kind]
	var options []string
	if pdf {
		to, options = "pdf", []string{"SelectPdfVersion=0", "PageRange=1-1001"}
	}
	return input{body: body(data, to, options, password), to: to}
}

func run(in any) ([]byte, string) {
	i, ok := in.(input)
	if !ok {
		return nil, ""
	}
	idle, err := start()
	if err != nil {
		return nil, ""
	}
	Meter.Calls.Add(1)
	addr := <-idle
	defer func() { idle <- addr }()
	resp, err := http.Post(addr, "text/xml", bytes.NewReader(i.body)) //nolint:noctx // a benchmark call
	if err != nil {
		return nil, i.to
	}
	defer func() { _ = resp.Body.Close() }()
	var r struct {
		Base64 *string `xml:"params>param>value>base64"`
	}
	if xml.NewDecoder(resp.Body).Decode(&r) != nil || r.Base64 == nil {
		return nil, i.to
	}
	out, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(*r.Base64), ""))
	if err != nil {
		return nil, i.to
	}
	return out, i.to
}

func PrepareOoxml(k map[string]any) any { return prepare(k, false) }

func RunOoxml(in any) any {
	out, to := run(in)
	if out == nil {
		return map[string]any{"problems": []string{"unreadable"}}
	}
	return map[string]any{"to": to, "problems": []string{}, "file": out}
}

func PreparePdf(k map[string]any) any { return prepare(k, true) }

func RunPdf(in any) any {
	out, _ := run(in)
	if out == nil {
		return map[string]any{"problems": []string{"unreadable"}}
	}
	return map[string]any{"pages": ops.CountPages(out), "problems": []string{}, "size": len(out)}
}
