package ops

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

// The ways a call to one converter address ends, besides success and the caller's context (./README.md, 基础服务):
// errDown, nothing was sent (the address refused the connection or cannot be reached); errGone, the request was sent
// and the converter stopped before it answered.
var (
	errDown = errors.New("converter address down")
	errGone = errors.New("converter stopped during the call")
	// errOverTime: unoserver v3.7's --conversion-timeout fired; it ends LibreOffice and exits.
	errOverTime = errors.New("converter conversion timeout")
)

// errFault is a fault the converter answered with: it could not open or convert the file, unless LibreOffice died
// during the call (./README.md, 基础服务).
type errFault struct{ text string }

// bridged: unoserver v3.7 could not relay LibreOffice's exception and answered the UNO bridge's RuntimeException in
// its place. It does so both when LibreOffice refuses a file (a wrong password: IllegalArgumentException "type
// detection aborted") and when LibreOffice dies during the call (seen with LibreOffice 26.2.6 killed by SIGKILL),
// so only asking LibreOffice tells the two apart.
func (e errFault) bridged() bool {
	return strings.Contains(e.text, "com.sun.star.uno.RuntimeException")
}

func (e errFault) Error() string { return "converter fault: " + e.text }

// call is one conversion as unoserver v3.7's XML-RPC method convert takes it (its server.py): the file's bytes
// (indata), the output's extension (convert_to), the export filter, its filter data as Name=Value strings, no index
// update (the document as stored), the import filter and the password.
type call struct {
	data          []byte
	convertTo     string
	exportFilter  string
	filterOptions []string
	importFilter  string
	password      string
}

func (c call) body() []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0"?><methodCall><methodName>convert</methodName><params>`)
	param := func(v string) { b.WriteString("<param><value>" + v + "</value></param>") }
	str := func(s string) string {
		if s == "" {
			return "<nil/>"
		}
		var e bytes.Buffer
		_ = xml.EscapeText(&e, []byte(s))
		return "<string>" + e.String() + "</string>"
	}
	param("<nil/>")
	b.WriteString("<param><value><base64>")
	enc := base64.NewEncoder(base64.StdEncoding, &b)
	_, _ = enc.Write(c.data)
	_ = enc.Close()
	b.WriteString("</base64></value></param>")
	param("<nil/>")
	param(str(c.convertTo))
	param(str(c.exportFilter))
	opts := "<array><data>"
	for _, o := range c.filterOptions {
		opts += "<value>" + str(o) + "</value>"
	}
	param(opts + "</data></array>")
	param("<boolean>0</boolean>")
	param(str(c.importFilter))
	param(str(c.password))
	b.WriteString("</params></methodCall>")
	return b.Bytes()
}

// post sends one XML-RPC call (XML-RPC specification, http://xmlrpc.com/spec.md) and returns the base64 value of
// a successful answer.
func post(ctx context.Context, client *http.Client, url string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "text/xml")
	resp, err := client.Do(req)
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
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: HTTP %d", errGone, resp.StatusCode)
	}
	out, err := readResponse(resp.Body)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return out, err
}

func readResponse(r io.Reader) ([]byte, error) {
	var resp struct {
		Param struct {
			Base64 *string `xml:"value>base64"`
			Array  *string `xml:"value>array"`
			Struct *string `xml:"value>struct"`
		} `xml:"params>param"`
		Fault *struct {
			Members []struct {
				Name   string `xml:"name"`
				String string `xml:"value>string"`
			} `xml:"value>struct>member"`
		} `xml:"fault"`
	}
	if err := xml.NewDecoder(r).Decode(&resp); err != nil {
		return nil, fmt.Errorf("%w: %w", errGone, err)
	}
	if resp.Fault != nil {
		text := ""
		for _, m := range resp.Fault.Members {
			if m.Name == "faultString" {
				text = m.String
			}
		}
		// unoserver v3.7's server.py re-raises concurrent.futures' TimeoutError when its conversion timeout ends
		// LibreOffice; Python 3.11 made it the built-in TimeoutError.
		if strings.Contains(text, "TimeoutError") {
			return nil, errOverTime
		}
		return nil, errFault{text}
	}
	if resp.Param.Base64 == nil {
		// unoserver v3.7's system.listMethods answers an array, its info a struct: calls that ask whether the address is
		// free or alive.
		if resp.Param.Array != nil || resp.Param.Struct != nil {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: an answer without a file", errGone)
	}
	return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(*resp.Param.Base64), ""))
}

// ping calls system.listMethods, which unoserver v3.7 registers with register_introspection_functions: its
// single-threaded XML-RPC server answers once the conversion before it is over.
func ping(ctx context.Context, client *http.Client, url string) error {
	_, err := post(ctx, client, url,
		[]byte(`<?xml version="1.0"?><methodCall><methodName>system.listMethods</methodName><params/></methodCall>`))
	return err
}

// unoAlive calls unoserver v3.7's info, which reads LibreOffice's version through UNO: it answers only while
// LibreOffice runs.
func unoAlive(ctx context.Context, client *http.Client, url string) bool {
	_, err := post(ctx, client, url,
		[]byte(`<?xml version="1.0"?><methodCall><methodName>info</methodName><params/></methodCall>`))
	return err == nil
}
