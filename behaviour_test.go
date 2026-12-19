package officeconvert

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	gearkit "github.com/ZhijieGears/gearkit/go"

	"github.com/ZhijieGears/officeconvert/gen"
	"github.com/ZhijieGears/officeconvert/internal/unoserver"
)

const odfNS = `xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" ` +
	`xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" ` +
	`xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" ` +
	`xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0" ` +
	`xmlns:svg="urn:oasis:names:tc:opendocument:xmlns:svg-compatible:1.0" ` +
	`xmlns:script="urn:oasis:names:tc:opendocument:xmlns:script:1.0" ` +
	`xmlns:xlink="http://www.w3.org/1999/xlink" office:version="1.3"`

// zipFile writes a package; the first entry is stored and written raw, as an ODF mimetype must be (OpenDocument 1.3
// Part 2 section 3.3).
func zipFile(t *testing.T, entries ...[2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i, e := range entries {
		var err error
		if i == 0 && e[0] == "mimetype" {
			var f interface{ Write([]byte) (int, error) }
			f, err = w.CreateHeader(&zip.FileHeader{Name: e[0], Method: zip.Store})
			if err == nil {
				_, err = f.Write([]byte(e[1]))
			}
		} else {
			var f interface{ Write([]byte) (int, error) }
			f, err = w.Create(e[0])
			if err == nil {
				_, err = f.Write([]byte(e[1]))
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func odt(t *testing.T, scripts, body string, extra ...[2]string) []byte {
	t.Helper()
	manifest := `<?xml version="1.0" encoding="UTF-8"?><manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.3">` +
		`<manifest:file-entry manifest:full-path="/" manifest:media-type="application/vnd.oasis.opendocument.text"/>` +
		`<manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/>`
	for _, e := range extra {
		manifest += `<manifest:file-entry manifest:full-path="` + e[0] + `" manifest:media-type="text/xml"/>`
	}
	manifest += `</manifest:manifest>`
	content := `<?xml version="1.0" encoding="UTF-8"?><office:document-content ` + odfNS + `>` + scripts +
		`<office:body><office:text>` + body + `</office:text></office:body></office:document-content>`
	data := zipFile(t, append([][2]string{{"mimetype", "application/vnd.oasis.opendocument.text"},
		{"META-INF/manifest.xml", manifest}, {"content.xml", content}}, extra...)...)
	// archive/zip's CreateHeader writes a data descriptor after the stored mimetype; LibreOffice 26.2 needs its sizes
	// in the local header, so the package goes through a rewrite with them.
	return rewriteRaw(t, data)
}

func rewriteRaw(t *testing.T, data []byte) []byte {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, f := range r.File {
		raw, err := f.OpenRaw()
		if err == nil {
			h := f.FileHeader
			h.Flags &^= 0x8
			var dst interface{ Write([]byte) (int, error) }
			if dst, err = w.CreateRaw(&h); err == nil {
				var buf bytes.Buffer
				if _, err = buf.ReadFrom(raw); err == nil {
					_, err = dst.Write(buf.Bytes())
				}
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// docxWithImage is a WordprocessingML package whose picture is an external relationship (ECMA-376 Part 2 section
// 9.3, TargetMode External) to url, which a converter that follows links fetches to draw it.
func docxWithImage(t *testing.T, url string) []byte {
	t.Helper()
	pic := `<w:p><w:r><w:drawing><wp:inline><wp:extent cx="914400" cy="914400"/><wp:docPr id="1" name="p"/>` +
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic>` +
		`<pic:nvPicPr><pic:cNvPr id="1" name="p"/><pic:cNvPicPr/></pic:nvPicPr><pic:blipFill><a:blip r:link="rIdImg"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>` +
		`<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="914400" cy="914400"/></a:xfrm><a:prstGeom prst="rect"/></pic:spPr></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`
	return zipFile(t,
		[2]string{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
		[2]string{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		[2]string{"word/_rels/document.xml.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rIdImg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="` + url + `" TargetMode="External"/></Relationships>`},
		[2]string{"word/document.xml", `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
			`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" ` +
			`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><w:body>` +
			`<w:p><w:r><w:t>Linked picture</w:t></w:r></w:p>` + pic + `</w:body></w:document>`})
}

// listener counts the requests a converter sends out.
func listener(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		_, _ = w.Write([]byte("REMOTE-CONTENT-31337"))
	}))
	t.Cleanup(s.Close)
	return s, &n
}

// soffice converts with LibreOffice directly, on a profile with only the given settings: the control that shows a
// test document does what it is built to do when nothing stops it.
func soffice(t *testing.T, xcu, name string, data []byte) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "profile", "user"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile", "user", "registrymodifications.xcu"), []byte(
		`<?xml version="1.0" encoding="UTF-8"?><oor:items xmlns:oor="http://openoffice.org/2001/registry" xmlns:xs="http://www.w3.org/2001/XMLSchema">`+xcu+`</oor:items>`), 0o600); err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(dir, name)
	if err := os.WriteFile(in, data, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "soffice", "-env:UserInstallation=file://"+filepath.Join(dir, "profile"),
		"--headless", "--norestore", "--convert-to", "pdf", "--outdir", dir, in).CombinedOutput()
	if err != nil {
		t.Fatalf("soffice: %v %s", err, out)
	}
}

// No link of a document is followed: not to the network, not to a local file.
func TestNoLinkFollowed(t *testing.T) {
	remote, fetched := listener(t)
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("SECRET-FILE-CONTENT-4711"), 0o600); err != nil {
		t.Fatal(err)
	}
	// OpenDocument 1.3 Part 3 sections 5.4.1 (text:section-source, a section linked to another file) and 10.4.4
	// (draw:image with an xlink:href outside the package).
	linked := odt(t, "",
		`<text:p>Visible text</text:p>`+
			`<text:section text:name="S1"><text:section-source xlink:href="file://`+secret+`" xlink:type="simple"/><text:p>placeholder one</text:p></text:section>`+
			`<text:section text:name="S2"><text:section-source xlink:href="`+remote.URL+`/section" xlink:type="simple"/><text:p>placeholder two</text:p></text:section>`+
			`<text:p><draw:frame svg:width="2cm" svg:height="2cm"><draw:image xlink:href="`+remote.URL+`/image.png" xlink:type="simple" xlink:show="embed" xlink:actuate="onLoad"/></draw:frame></text:p>`+
			`<text:p><draw:frame svg:width="2cm" svg:height="2cm"><draw:image xlink:href="file://`+secret+`" xlink:type="simple" xlink:show="embed" xlink:actuate="onLoad"/></draw:frame></text:p>`)
	docx := docxWithImage(t, remote.URL+"/docx-image.png")

	soffice(t, "", "control.odt", linked)
	if fetched.Load() == 0 {
		t.Fatal("control: LibreOffice with a default profile fetched nothing, so the test document links nothing")
	}
	fetched.Store(0)

	g := testGear(t)
	files := gen.Sources{{File: linked}, {File: docx}}
	ox, err := g.ToOoxml(context.Background(), &gen.ConvertRequest{Files: gen.Sources{{File: linked}}})
	if err != nil {
		t.Fatal(err)
	}
	pdf, err := g.ToPdf(context.Background(), &gen.PdfRequest{Files: files})
	if err != nil {
		t.Fatal(err)
	}
	if n := fetched.Load(); n > 0 {
		t.Errorf("the converter sent %d requests for links", n)
	}
	outputs := map[string]string{"docx": readOOXML(t, gen.OoxmlResultToDocx, ox.Results[0].File) + string(ox.Results[0].File)}
	for i, r := range pdf.Results {
		if len(r.Problems) > 0 {
			t.Fatalf("PDF %d: %v", i, r.Problems)
		}
		outputs[fmt.Sprint("pdf ", i)] = pdfText(t, r.File)
	}
	for name, text := range outputs {
		if strings.Contains(text, "SECRET-FILE-CONTENT") || strings.Contains(text, "REMOTE-CONTENT") {
			t.Errorf("%s holds the linked content", name)
		}
	}
	if !strings.Contains(outputs["pdf 0"], "Visible text") {
		t.Errorf("the document's own text is missing: %q", outputs["pdf 0"])
	}
}

// A document's Basic macro bound to its load event never runs. Its library is in LibreOffice's own form, with the
// DOCTYPE LibreOffice writes, which the Gear lets through.
func TestMacrosNeverRun(t *testing.T) {
	evidence := filepath.Join(t.TempDir(), "evidence.txt")
	pub := `PUBLIC "-//OpenOffice.org//DTD OfficeDocument 1.0//EN"`
	doc := odt(t,
		`<office:scripts><office:event-listeners><script:event-listener script:language="ooo:script" script:event-name="dom:load" xlink:type="simple" `+
			`xlink:href="vnd.sun.star.script:Standard.Module1.Main?language=Basic&amp;location=document"/></office:event-listeners></office:scripts>`,
		`<text:p>Macro document</text:p>`,
		[2]string{"Basic/script-lc.xml", `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<!DOCTYPE library:libraries ` + pub + ` "libraries.dtd">` + "\n" +
			`<library:libraries xmlns:library="http://openoffice.org/2000/library" xmlns:xlink="http://www.w3.org/1999/xlink"><library:library library:name="Standard" library:link="false"/></library:libraries>`},
		[2]string{"Basic/Standard/script-lb.xml", `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<!DOCTYPE library:library ` + pub + ` "library.dtd">` + "\n" +
			`<library:library xmlns:library="http://openoffice.org/2000/library" library:name="Standard" library:readonly="false" library:passwordprotected="false"><library:element library:name="Module1"/></library:library>`},
		[2]string{"Basic/Standard/Module1.xml", `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<!DOCTYPE script:module ` + pub + ` "module.dtd">` + "\n" +
			`<script:module xmlns:script="http://openoffice.org/2000/script" script:name="Module1" script:language="StarBasic">Sub Main` + "\n" +
			`Dim n As Integer` + "\n" + `n = FreeFile` + "\n" + `Open "` + evidence + `" For Output As #n` + "\n" + `Print #n, "ran"` + "\n" + `Close #n` + "\n" + `End Sub` + "\n" + `</script:module>`})
	g := testGear(t)
	ox, err := g.ToOoxml(context.Background(), &gen.ConvertRequest{Files: gen.Sources{{File: doc}}})
	if err != nil || len(ox.Results[0].Problems) > 0 {
		t.Fatalf("%v %v", err, ox)
	}
	pdf, err := g.ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{{File: doc}}})
	if err != nil || len(pdf.Results[0].Problems) > 0 {
		t.Fatalf("%v %v", err, pdf)
	}
	if _, err := os.Stat(evidence); err == nil {
		t.Error("the document's macro ran")
	}
}

// Deeply nested input ends as a result, not a hang, and the converter goes on converting.
func TestDeepNesting(t *testing.T) {
	// 20000 spans keep content.xml under 1 MiB, below the ratio check, so the nesting reaches the converter.
	rtf := []byte(`{\rtf1\ansi ` + strings.Repeat("{", 100000) + "deep" + strings.Repeat("}", 100000) + `}`)
	nested := odt(t, "", `<text:p>`+strings.Repeat(`<text:span>`, 20000)+"deep"+strings.Repeat(`</text:span>`, 20000)+`</text:p>`)
	g := testGear(t, "seconds=60")
	res, err := g.ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{{File: rtf}, {File: nested}}})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range res.Results {
		t.Logf("nested file %d: %v", i, r.Problems)
	}
	plain := []byte(`{\rtf1\ansi After the nested files\par}`)
	for range 60 {
		res, err = g.ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{{File: plain}}})
		if err == nil && len(res.Results[0].Problems) == 0 {
			return
		}
		time.Sleep(time.Second)
	}
	t.Errorf("no conversion after the nested files: %v %v", err, res)
}

func TestConcurrentRequests(t *testing.T) {
	g := testGear(t)
	files := gen.Sources{{File: []byte(`{\rtf1\ansi one\par}`)}, {File: []byte(`{\rtf1\ansi two\par}`)}, {File: []byte(`{\rtf1\ansi three\par}`)}}
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			res, err := g.ToOoxml(context.Background(), &gen.ConvertRequest{Files: files})
			if err == nil {
				for j, r := range res.Results {
					if len(r.Problems) > 0 || r.To.Value != gen.OoxmlResultToDocx {
						err = fmt.Errorf("file %d: %v", j, r.Problems)
					}
				}
			}
			errs[i] = err
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("request %d: %v", i, err)
		}
	}
}

// slowSheet is a spreadsheet LibreOffice takes seconds to lay out and export.
func slowSheet(t *testing.T, rows int) []byte {
	t.Helper()
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><office:document-content ` + odfNS + `><office:body><office:spreadsheet><table:table table:name="Big">`)
	for i := range rows {
		fmt.Fprintf(&b, `<table:table-row><table:table-cell office:value-type="float" office:value="%d"><text:p>%d</text:p></table:table-cell>`+
			`<table:table-cell office:value-type="string"><text:p>row %d of a sheet that takes long</text:p></table:table-cell></table:table-row>`, i, i, i)
	}
	b.WriteString(`</table:table></office:spreadsheet></office:body></office:document-content>`)
	manifest := `<?xml version="1.0" encoding="UTF-8"?><manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.3">` +
		`<manifest:file-entry manifest:full-path="/" manifest:media-type="application/vnd.oasis.opendocument.spreadsheet"/>` +
		`<manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/></manifest:manifest>`
	return rewriteRaw(t, zipFile(t, [2]string{"mimetype", "application/vnd.oasis.opendocument.spreadsheet"},
		[2]string{"META-INF/manifest.xml", manifest}, [2]string{"content.xml", b.String()}))
}

func postGear(t *testing.T, s *httptest.Server, path string, timeout string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, s.URL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if timeout != "" {
		req.Header.Set("Gear-Timeout", timeout)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// The caller's time budget ends the request with a retryable timeout; a file over the configured seconds is
// too_slow; the converter then converts again.
func TestDeadlines(t *testing.T) {
	slow := slowSheet(t, 60000)
	s := serverWith(t, dataDir(t), withConverter(gearkit.Config{}, "seconds=1"))
	start := time.Now()
	code, body := postGear(t, s, "/pdf", "300", map[string]any{"files": []any{map[string]any{"file": slow}}})
	if code != http.StatusGatewayTimeout || body["code"] != gearkit.CodeTimeout || body["retryable"] != true {
		t.Errorf("a 300 ms budget: %d %v", code, body)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("a 300 ms budget took %s", took)
	}
	code, body = postGear(t, s, "/pdf", "", map[string]any{"files": []any{map[string]any{"file": slow}}})
	results, _ := body["results"].([]any)
	if code != http.StatusOK || len(results) != 1 || fmt.Sprint(results[0].(map[string]any)["problems"]) != "[too_slow]" {
		t.Errorf("over the 1 s limit: %d %v", code, body)
	}
	code, body = postGear(t, s, "/ooxml", "", map[string]any{"files": []any{map[string]any{"file": []byte(`{\rtf1\ansi after\par}`)}}})
	results, _ = body["results"].([]any)
	if code != http.StatusOK || len(results) != 1 || fmt.Sprint(results[0].(map[string]any)["problems"]) != "[]" {
		t.Errorf("after the timeouts: %d %v", code, body)
	}
}

// A converter killed while it converts gives that file crashed; it is started again, and in between the Gear
// answers a retryable unavailable, never a hang.
func TestRecoversAfterKill(t *testing.T) {
	svc, err := unoserver.Start(1, t.TempDir(), 60)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Stop)
	c := gearkit.Config{}
	c.Raw, _ = json.Marshal(map[string]any{"converter": map[string]any{"addresses": svc.Addresses}})
	s := serverWith(t, "", c)

	done := make(chan map[string]any)
	go func() {
		_, body := postGear(t, s, "/pdf", "", map[string]any{"files": []any{map[string]any{"file": slowSheet(t, 60000)}}})
		done <- body
	}()
	time.Sleep(1500 * time.Millisecond)
	pid, err := svc.Office(0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case body := <-done:
		results, _ := body["results"].([]any)
		if len(results) != 1 || fmt.Sprint(results[0].(map[string]any)["problems"]) != "[crashed]" {
			t.Errorf("the file being converted when LibreOffice was killed: %v", body)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no answer 30 s after LibreOffice was killed")
	}
	var codes []string
	for range 90 {
		code, body := postGear(t, s, "/ooxml", "5000", map[string]any{"files": []any{map[string]any{"file": []byte(`{\rtf1\ansi after\par}`)}}})
		if code == http.StatusOK {
			if results, _ := body["results"].([]any); len(results) == 1 && fmt.Sprint(results[0].(map[string]any)["problems"]) == "[]" {
				t.Logf("answers while it restarted: %v", codes)
				return
			}
		}
		if code != http.StatusServiceUnavailable || body["code"] != CodeUnavailable || body["retryable"] != true {
			t.Fatalf("while the converter restarts: %d %v", code, body)
		}
		codes = append(codes, fmt.Sprint(code))
		time.Sleep(time.Second)
	}
	t.Error("the converter did not come back within 90 s")
}

func TestUnavailable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := "http://" + l.Addr().String()
	_ = l.Close()
	c := gearkit.Config{}
	c.Raw, _ = json.Marshal(map[string]any{"converter": map[string]any{"addresses": []string{addr, addr + "/"}}})
	s := serverWith(t, "", c)
	code, body := postGear(t, s, "/pdf", "", map[string]any{"files": []any{map[string]any{"file": []byte(`{\rtf1\ansi x\par}`)}}})
	if code != http.StatusServiceUnavailable || body["code"] != CodeUnavailable || body["retryable"] != true {
		t.Errorf("no converter: %d %v", code, body)
	}
}
