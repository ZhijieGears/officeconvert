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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	gearkit "github.com/ZhijieGears/gearkit/go"

	"github.com/ZhijieGears/officeconvert/gen"
	"github.com/ZhijieGears/officeconvert/internal/lokd"
	"github.com/ZhijieGears/officeconvert/service"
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
	parts := [][2]string{{"mimetype", "application/vnd.oasis.opendocument.text"}, {"META-INF/manifest.xml", manifest}, {"content.xml", content}}
	data := zipFile(t, append(parts, extra...)...)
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

// emptyProfile is a profile with none of service/registrymodifications.xcu's settings: LibreOffice's defaults.
var emptyProfile = []byte(`<?xml version="1.0" encoding="UTF-8"?><oor:items xmlns:oor="http://openoffice.org/2001/registry"/>`)

// gearOn starts a lokd of its own (./README.md, 测试) and a Gear on it.
func gearOn(t *testing.T, o lokd.Options, limits ...string) (*Gear, *lokd.Service) {
	t.Helper()
	svc, err := lokd.Start(".", testDir, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Stop)
	c := gearkit.Config{}
	l := map[string]json.RawMessage{}
	for _, kv := range limits {
		k, v, _ := strings.Cut(kv, "=")
		l[k] = json.RawMessage(v)
	}
	raw := map[string]any{"converter": map[string]any{"addresses": []string{svc.Address}}, "limits": l}
	c.Raw, _ = json.Marshal(raw)
	g, _, err := New("", c)
	if err != nil {
		t.Fatal(err)
	}
	return g, svc
}

// No link of a document is followed, not to the network, not to a local file (contract/openapi.yaml, info.description).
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

// Network isolation is the floor under the profile's settings (./README.md, 不可信的输入): from the service's
// namespace the test's listener cannot be reached, while it can from outside, and LibreOffice with its default
// profile in that namespace sends nothing out for a linked picture.
func TestIsolationStopsFetches(t *testing.T) {
	remote, fetched := listener(t)
	port := strings.TrimPrefix(remote.URL, "http://127.0.0.1:")
	probe := func(isolated bool) error {
		args := []string{"bash", "-c", "exec 3<>/dev/tcp/127.0.0.1/" + port}
		if isolated {
			args = append([]string{"bwrap", "--unshare-net", "--dev-bind", "/", "/"}, args...)
		}
		return exec.Command(args[0], args[1:]...).Run()
	}
	if err := probe(false); err != nil {
		t.Fatalf("control: the listener cannot be reached from outside the namespace: %v", err)
	}
	if err := probe(true); err == nil {
		t.Error("the listener can be reached from inside the service's network namespace")
	}
	g, _ := gearOn(t, lokd.Options{Profile: emptyProfile})
	doc := docxWithImage(t, remote.URL+"/isolated.png")
	res, err := g.ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{{File: doc}}})
	if err != nil || len(res.Results[0].Problems) > 0 {
		t.Fatalf("%v %v", err, res)
	}
	if n := fetched.Load(); n > 0 {
		t.Errorf("the isolated converter sent %d requests", n)
	}
}

// A worker is started again after restart-after conversions, and the files go on converting (./README.md, 基础服务).
func TestRestartAfter(t *testing.T) {
	g, svc := gearOn(t, lokd.Options{Workers: 1, RestartAfter: 2, Profile: service.Profile})
	seen := map[int]bool{}
	for i := range 5 {
		res, err := g.ToOoxml(context.Background(), &gen.ConvertRequest{Files: gen.Sources{{File: []byte(`{\rtf1\ansi file ` + strconv.Itoa(i) + `\par}`)}}})
		if err != nil || len(res.Results[0].Problems) > 0 {
			t.Fatalf("file %d: %v %v", i, err, res)
		}
		for _, pid := range svc.Workers() {
			seen[pid] = true
		}
	}
	if len(seen) < 2 {
		t.Errorf("one worker for five conversions under restart-after 2: %v", seen)
	}
}

// A document's Basic macro bound to its load event never runs (contract/openapi.yaml, info.description). Its library
// is in LibreOffice's own form, with the DOCTYPE LibreOffice writes, which the Gear lets through.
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

// Deeply nested input ends as a result, not a hang, and the converter goes on converting (./README.md, 不可信的输入).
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

func problemsOf(body map[string]any) string {
	results, _ := body["results"].([]any)
	if len(results) != 1 {
		return fmt.Sprint(body)
	}
	r, _ := results[0].(map[string]any)
	return fmt.Sprint(r["problems"])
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
// too_slow; the converter then converts again (contract/openapi.yaml, info.description).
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
	if code != http.StatusOK || problemsOf(body) != "[too_slow]" {
		t.Errorf("over the 1 s limit: %d %v", code, body)
	}
	code, body = postGear(t, s, "/ooxml", "", map[string]any{"files": []any{map[string]any{"file": []byte(`{\rtf1\ansi after\par}`)}}})
	if code != http.StatusOK || problemsOf(body) != "[]" {
		t.Errorf("after the timeouts: %d %v", code, body)
	}
}

// A converter killed while it converts gives that file crashed; it is started again, and in between the Gear
// answers a retryable unavailable, never a hang (./README.md, 基础服务).
// busy waits until a worker of the service has used a second of CPU: it is converting.
func busy(t *testing.T, svc *lokd.Service) {
	t.Helper()
	for range 600 {
		for _, pid := range svc.Workers() {
			// https://man7.org/linux/man-pages/man5/proc_pid_stat.5.html: utime and stime are fields 14 and 15, in
			// clock ticks (100 a second on Linux x86-64).
			b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
			if f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:])); len(f) > 13 {
				u, _ := strconv.Atoi(f[11])
				k, _ := strconv.Atoi(f[12])
				if u+k > 100 {
					return
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("no worker started converting within 60 s")
}

// A worker that dies while it waits for a file is replaced: the next file converts (./README.md, 基础服务).
func TestRecoversIdleWorkerDeath(t *testing.T) {
	g, svc := gearOn(t, lokd.Options{Workers: 1, RestartAfter: 100, Profile: service.Profile})
	workers := svc.Workers()
	if len(workers) != 1 {
		t.Fatalf("workers %v", workers)
	}
	if err := syscall.Kill(workers[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	res, err := g.ToOoxml(context.Background(), &gen.ConvertRequest{Files: gen.Sources{{File: []byte(`{\rtf1\ansi after\par}`)}}})
	if err != nil || len(res.Results[0].Problems) > 0 {
		t.Errorf("after an idle worker died: %v %v", err, res)
	}
}

func TestRecoversAfterKill(t *testing.T) {
	g, svc := gearOn(t, lokd.Options{Workers: 1, RestartAfter: 100, Timeout: time.Minute, Profile: service.Profile})
	h, err := Handler(g)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	slow := slowSheet(t, 60000)
	done := make(chan map[string]any)
	go func() {
		_, body := postGear(t, s, "/pdf", "", map[string]any{"files": []any{map[string]any{"file": slow}}})
		done <- body
	}()
	busy(t, svc)
	workers := svc.Workers()
	if len(workers) != 1 {
		t.Fatalf("workers %v", workers)
	}
	if err := syscall.Kill(workers[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case body := <-done:
		if problemsOf(body) != "[crashed]" {
			t.Errorf("the file being converted when LibreOffice was killed: %v", body)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no answer 30 s after LibreOffice was killed")
	}
	start := time.Now()
	code, body := postGear(t, s, "/ooxml", "60000", map[string]any{"files": []any{map[string]any{"file": []byte(`{\rtf1\ansi after\par}`)}}})
	if code != http.StatusOK || problemsOf(body) != "[]" {
		t.Errorf("after the kill: %d %v", code, body)
	}
	t.Logf("the next file waited %s for the new worker", time.Since(start))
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
