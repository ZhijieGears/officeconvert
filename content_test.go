package officeconvert

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"

	gearkit "github.com/ZhijieGears/gearkit/go"
	"github.com/ZhijieGears/gearkit/go/datapack"
	"github.com/ZhijieGears/office"
	officegen "github.com/ZhijieGears/office/gen"
	"github.com/ZhijieGears/pdf"
	pdfgen "github.com/ZhijieGears/pdf/gen"

	"github.com/ZhijieGears/officeconvert/gen"
	"github.com/ZhijieGears/officeconvert/ops"
)

// The converted files are read back by other Gears than this one: Office Open XML by the office Gear, PDF by the
// pdf Gear. What they read must hold the texts the input has, as Apache POI reads them (tests/sources/poi.json),
// as tests/make wrote them (tests/sources/generated.json), or as the office Gear reads an Office Open XML input.

var readers = sync.OnceValues(func() (*office.Gear, error) {
	g, _, err := office.New("", gearkit.Config{})
	return g, err
})

var pdfReader = sync.OnceValues(func() (*pdf.Gear, error) {
	dir, err := os.MkdirTemp("", "officeconvert-pdf-data-")
	if err == nil {
		err = datapack.Install(dir, pdf.Manifest)
	}
	if err != nil {
		return nil, err
	}
	g, _, err := pdf.New(dir, gearkit.Config{})
	return g, err
})

func testGear(t *testing.T, limits ...string) *Gear {
	t.Helper()
	g, _, err := New("", withConverter(gearkit.Config{}, limits...))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func strs(t *testing.T, v any, keys ...string) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var x any
	if err := json.Unmarshal(b, &x); err != nil {
		t.Fatal(err)
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for k, e := range v {
				if _, ok := e.(string); ok && len(keys) > 0 && !slices.Contains(keys, k) || k == "defined_names" || k == "notes" {
					continue
				}
				walk(e)
			}
		}
	}
	walk(x)
	return strings.Join(out, "\n")
}

func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '\u200f' || r == '\u200e' {
			return -1
		}
		return r
	}, s)
}

// contains: a PDF's text of a right-to-left script may come in visual order, so a reversed snippet counts, word by
// word in a line mixing directions; in a script shaped into ligatures and reordered glyphs (Arabic, Devanagari,
// Thai) a glyph's Unicode comes back in drawing order, so there each of the snippet's characters must be in the text
// (as poppler-utils 26.01 reads LibreOffice 26.2.6's PDFs).
func contains(text, snippet string) bool {
	text = squeeze(text)
	in := func(s string) bool {
		s = squeeze(s)
		r := []rune(s)
		slices.Reverse(r)
		return strings.Contains(text, s) || strings.Contains(text, string(r))
	}
	if in(snippet) {
		return true
	}
	words := strings.Fields(snippet)
	if len(words) > 1 && !slices.ContainsFunc(words, func(w string) bool { return !in(w) }) {
		return true
	}
	if strings.ContainsFunc(snippet, func(r rune) bool { return unicode.In(r, unicode.Arabic, unicode.Devanagari, unicode.Thai) }) {
		for _, r := range squeeze(snippet) {
			if !strings.ContainsRune(text, r) {
				return false
			}
		}
		return true
	}
	return false
}

type texts struct {
	poi       map[string][]string
	generated map[string][]string
	files     map[string]string
}

func expectedTexts(t *testing.T) texts {
	t.Helper()
	out := texts{poi: map[string][]string{}, generated: map[string][]string{}, files: map[string]string{}}
	var poi struct {
		Entries []struct {
			File  string   `json:"file"`
			Texts []string `json:"texts"`
		} `json:"entries"`
	}
	var generated struct {
		Entries []struct {
			Note  string   `json:"note"`
			Texts []string `json:"texts"`
		} `json:"entries"`
	}
	for name, v := range map[string]any{"poi.json": &poi, "generated.json": &generated} {
		b, err := os.ReadFile(filepath.Join("tests", "sources", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range poi.Entries {
		out.poi[e.File] = e.Texts
	}
	for _, e := range generated.Entries {
		out.generated[e.Note] = e.Texts
	}
	names, _ := filepath.Glob(filepath.Join("tests", "files", "*"))
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		out.files[base64.StdEncoding.EncodeToString(b)] = filepath.Base(n)
	}
	return out
}

func (x texts) of(c map[string]any) []string {
	if s, ok := x.generated[c["note"].(string)]; ok {
		return s
	}
	in, _ := c["input"].(string)
	return x.poi[x.files[in]]
}

func sourceOf(c map[string]any) gen.Source {
	in, _ := c["input"].(string)
	b, _ := base64.StdEncoding.DecodeString(in)
	s := gen.Source{File: b}
	if p, ok := c["password"].(string); ok {
		s.Password = gen.NewOptString(p)
	}
	return s
}

func readOOXML(t *testing.T, to gen.OoxmlResultTo, file []byte, keys ...string) string {
	t.Helper()
	g, err := readers()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	files := officegen.Files{officegen.File(base64.StdEncoding.EncodeToString(file))}
	var res any
	switch to {
	case gen.OoxmlResultToDocx:
		res, err = g.ReadDocx(ctx, &officegen.ReadDocxRequest{Files: files})
	case gen.OoxmlResultToXlsx:
		res, err = g.ReadXlsx(ctx, &officegen.ReadXlsxRequest{Files: files})
	case gen.OoxmlResultToPptx:
		res, err = g.ReadPptx(ctx, &officegen.ReadPptxRequest{Files: files})
	}
	if err != nil {
		t.Fatal(err)
	}
	return strs(t, res, keys...)
}

func readPDF(t *testing.T, file []byte) pdfgen.TextResult {
	t.Helper()
	g, err := pdfReader()
	if err != nil {
		t.Fatal(err)
	}
	res, err := g.ExtractText(context.Background(), &pdfgen.TextRequest{Files: []pdfgen.Input{{File: file}}})
	if err != nil {
		t.Fatal(err)
	}
	return res.Results[0]
}

// pdfText is a PDF's text as poppler-utils' pdftotext reads it (a test tool, as README.md says): the pdf Gear v0.2.0
// drops some glyphs of LibreOffice's PDFs from its text (the k of "Black" in SampleDoc.doc's), which poppler reads.
func pdfText(t *testing.T, file []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "out.pdf")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("pdftotext", "-enc", "UTF-8", path, "-").Output()
	if err != nil {
		t.Fatalf("pdftotext (poppler-utils): %v", err)
	}
	return string(out)
}

func cases(t *testing.T, file string) []map[string]any {
	t.Helper()
	f := readCases(t, filepath.Join("tests", "cases", file))
	return slices.DeleteFunc(f.Cases, func(c map[string]any) bool { p, _ := c["problems"].([]any); return len(p) > 0 })
}

func TestOOXMLHoldsTheTexts(t *testing.T) {
	g, want := testGear(t), expectedTexts(t)
	for _, c := range cases(t, "to-ooxml.json") {
		snippets := want.of(c)
		if len(snippets) == 0 {
			continue
		}
		res, err := g.ToOoxml(context.Background(), &gen.ConvertRequest{Files: gen.Sources{sourceOf(c)}})
		if err != nil {
			t.Fatal(err)
		}
		r := res.Results[0]
		if len(r.Problems) > 0 {
			t.Errorf("%s: %v", c["note"], r.Problems)
			continue
		}
		text := readOOXML(t, r.To.Value, r.File)
		for _, s := range snippets {
			if !contains(text, s) {
				t.Errorf("%s: the %s read back lacks %q", c["note"], r.To.Value, s)
			}
		}
	}
}

func TestPDFHoldsTheTexts(t *testing.T) {
	g, want := testGear(t), expectedTexts(t)
	for _, c := range cases(t, "to-pdf.json") {
		snippets := want.of(c)
		src := sourceOf(c)
		from, _ := c["from"].(string)
		if len(snippets) == 0 && strings.HasSuffix(from, "x") {
			// An Office Open XML input: its paragraphs, sheet names and cell values as the office Gear v0.2.2 reads them.
			for _, line := range strings.Split(readOOXML(t, gen.OoxmlResultTo(from), src.File, "text", "value"), "\n") {
				if len(squeeze(line)) >= 2 {
					snippets = append(snippets, line)
				}
			}
			if from == "pptx" {
				// Text past a slide's edge is not printed (with_japanese.pptx in LibreOffice 26.2.6): the first lines, at the
				// slide's top, always are.
				snippets = snippets[:min(len(snippets), 5)]
			}
		}
		if len(snippets) == 0 {
			continue
		}
		res, err := g.ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{src}})
		if err != nil {
			t.Fatal(err)
		}
		r := res.Results[0]
		if len(r.Problems) > 0 {
			t.Errorf("%s: %v", c["note"], r.Problems)
			continue
		}
		all := pdfText(t, r.File)
		for _, s := range snippets {
			if !contains(all, s) {
				t.Errorf("%s: the PDF's text lacks %q", c["note"], s)
			}
		}
		for _, p := range readPDF(t, r.File).Pages {
			if p.Unmapped > 0 {
				t.Errorf("%s: page %d has %d glyphs without Unicode", c["note"], p.Page, p.Unmapped)
			}
		}
	}
}

// fontFamilies are the fonts of README.md (Fonts) that cover each script, as their names begin in a PDF's BaseFont
// (the pdf Gear gives it without the subset tag). LibreOffice takes DejaVu Sans for Arabic and Hebrew text in a
// document that names no font, by the fontconfig order of Ubuntu 26.04, and LibreOffice 26.8.3 draws Devanagari
// with the Noto Sans it bundles, which covers U+0900 to U+097F (fc-query of share/fonts/truetype/NotoSans-Regular.ttf).
var fontFamilies = map[string][]string{
	"中文段落":   {"NotoSansCJK", "NotoSerifCJK"},
	"日本語":    {"NotoSansCJK", "NotoSerifCJK"},
	"한국어":    {"NotoSansCJK", "NotoSerifCJK"},
	"مرحبا":  {"NotoSansArabic", "NotoNaskhArabic", "NotoKufiArabic", "DejaVuSans"},
	"שלום":   {"NotoSansHebrew", "NotoSerifHebrew", "NotoRashiHebrew", "DejaVuSans"},
	"नमस्ते": {"NotoSansDevanagari", "NotoSerifDevanagari", "NotoSans-"},
	"สวัสดี": {"NotoSansThai", "NotoSerifThai", "NotoSansThaiLooped"},
}

// Every script of the generated Word document is drawn with a font of its script that the deployment carries, not
// with a fallback glyph (./README.md, 字体).
func TestFontsDrawEveryScript(t *testing.T) {
	var c map[string]any
	for _, k := range cases(t, "to-pdf.json") {
		if k["note"] == "Word document of three pages with text in seven scripts" {
			c = k
		}
	}
	res, err := testGear(t).ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{sourceOf(c)}})
	if err != nil || len(res.Results[0].Problems) > 0 {
		t.Fatalf("%v %v", err, res)
	}
	text := readPDF(t, res.Results[0].File)
	var names []string
	for _, f := range text.Fonts {
		names = append(names, f.Name)
		if !f.Embedded {
			t.Errorf("font %s is not embedded", f.Name)
		}
	}
	for script, families := range fontFamilies {
		if !slices.ContainsFunc(names, func(n string) bool {
			return slices.ContainsFunc(families, func(f string) bool { return strings.HasPrefix(n, f) })
		}) {
			t.Errorf("%s: none of the PDF's fonts %v is one of %v", script, names, families)
		}
	}
}

func TestPDFAParts(t *testing.T) {
	c := cases(t, "to-pdf.json")[0]
	g := testGear(t)
	for _, v := range []gen.PdfRequestPdfA{gen.PdfRequestPdfAA1b, gen.PdfRequestPdfAA2b, gen.PdfRequestPdfAA3b} {
		res, err := g.ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{sourceOf(c)}, PdfA: gen.NewOptPdfRequestPdfA(v)})
		if err != nil || len(res.Results[0].Problems) > 0 {
			t.Fatalf("%v %v", err, res)
		}
		// ISO 19005-2:2011 section 6.6.4: the XMP metadata names the part and the conformance level.
		file := string(res.Results[0].File)
		part := string(v[1])
		if !strings.Contains(file, "<pdfaid:part>"+part+"</pdfaid:part>") && !strings.Contains(file, `pdfaid:part="`+part+`"`) {
			t.Errorf("%s: no pdfaid:part %s in the XMP metadata", v, part)
		}
	}
	res, err := g.ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{sourceOf(c)}})
	if err != nil || strings.Contains(string(res.Results[0].File), "pdfaid:part") {
		t.Errorf("a plain PDF claims a PDF/A part: %v", err)
	}
}

func TestPagesLimit(t *testing.T) {
	var c map[string]any
	for _, k := range cases(t, "to-pdf.json") {
		if k["note"] == "Word document of three pages with text in seven scripts" {
			c = k
		}
	}
	res, err := testGear(t, "pages=2").ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{sourceOf(c)}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Results[0]; !slices.Equal(got.Problems, []gen.FileProblem{"too_many_pages"}) || got.File != nil {
		t.Errorf("three pages under a limit of two: %v", got.Problems)
	}
	res, err = testGear(t, "pages=3").ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{sourceOf(c)}})
	if err != nil || len(res.Results[0].Problems) > 0 || res.Results[0].Pages.Value != 3 {
		t.Errorf("three pages under a limit of three: %v %v", err, res)
	}
}

// The enums the Gear defines in code are the contract's (launchpad gears/README.md section 2.2).
func TestEnumsMatchTheContract(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("contract", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	join := func(vs []string) string { return "x-extensible-enum: [" + strings.Join(vs, ", ") + "]" }
	var problems, formats []string
	for _, p := range ops.Problems {
		problems = append(problems, string(p))
	}
	for _, f := range ops.Formats {
		formats = append(formats, string(f))
	}
	for _, want := range []string{join(problems), join(formats)} {
		if !strings.Contains(string(b), want) {
			t.Errorf("contract/openapi.yaml has no %s", want)
		}
	}
}
