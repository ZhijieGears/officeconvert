package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A document this generator builds: its bytes, the texts in it (tests/sources/generated.json), and what each
// operation gives for it.
type built struct {
	note       string
	data       []byte
	texts      []string
	ooxml, pdf m
}

// Texts in several scripts: Chinese, Japanese, Korean, Arabic and Hebrew (right to left), Devanagari and Thai
// (complex shaping); the deployment's fonts must draw all of them (./README.md, 字体).
var scripts = []string{
	"中文段落：办公文档格式转换", "日本語の段落です", "한국어 문단입니다",
	"مرحبا بالعالم", "שלום עולם", "नमस्ते दुनिया", "สวัสดีชาวโลก",
}

var stamp = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

type entry struct {
	name   string
	data   string
	stored bool
}

func zipOf(entries ...entry) []byte {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate, Modified: stamp}
		var f io.Writer
		var err error
		if e.stored {
			// OpenDocument 1.3 Part 2 section 3.3: the mimetype entry is stored, with no extra field; written raw, it
			// has its sizes in the local header and no data descriptor after it, which LibreOffice 26.2 requires.
			h.Method = zip.Store
			h.CRC32 = crc32.ChecksumIEEE([]byte(e.data))
			h.CompressedSize64, h.UncompressedSize64 = uint64(len(e.data)), uint64(len(e.data))
			f, err = w.CreateRaw(h)
		} else {
			f, err = w.CreateHeader(h)
		}
		if err != nil {
			panic(err)
		}
		if _, err := f.Write([]byte(e.data)); err != nil {
			panic(err)
		}
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return b.Bytes()
}

const odfNS = `xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" ` +
	`xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" ` +
	`xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" ` +
	`xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0" ` +
	`xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0" ` +
	`xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0" ` +
	`xmlns:svg="urn:oasis:names:tc:opendocument:xmlns:svg-compatible:1.0" ` +
	`xmlns:presentation="urn:oasis:names:tc:opendocument:xmlns:presentation:1.0" ` +
	`xmlns:of="urn:oasis:names:tc:opendocument:xmlns:of:1.2" office:version="1.3"`

// odf packages one ODF document: OpenDocument 1.3 Part 2 section 3, the mimetype file first and stored, then the
// manifest and content.xml.
func odf(mediaType, content string, extra ...entry) []byte {
	manifest := `<?xml version="1.0" encoding="UTF-8"?>
<manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.3">
 <manifest:file-entry manifest:full-path="/" manifest:media-type="` + mediaType + `"/>
 <manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/>
</manifest:manifest>`
	parts := []entry{
		{name: "mimetype", data: mediaType, stored: true},
		{name: "META-INF/manifest.xml", data: manifest},
		{name: "content.xml", data: content},
	}
	return zipOf(append(parts, extra...)...)
}

func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// textBody is a text document of three pages (the second and third paragraphs begin a page, fo:break-before of
// XSL 1.1 (2006)), the scripts, and a two-by-two table.
func textBody(title string) (string, []string) {
	var b strings.Builder
	b.WriteString(`<office:automatic-styles><style:style style:name="P1" style:family="paragraph">` +
		`<style:paragraph-properties fo:break-before="page"/></style:style></office:automatic-styles>`)
	b.WriteString(`<office:body><office:text>`)
	texts := []string{title, "Second page begins here", "Third page begins here"}
	b.WriteString(`<text:p>` + esc(title) + `</text:p>`)
	for _, s := range scripts {
		b.WriteString(`<text:p>` + esc(s) + `</text:p>`)
	}
	b.WriteString(`<table:table table:name="T1"><table:table-column table:number-columns-repeated="2"/>`)
	for _, row := range [][]string{{"Cell A1", "Cell B1"}, {"Cell A2", "单元格 B2"}} {
		b.WriteString(`<table:table-row>`)
		for _, c := range row {
			b.WriteString(`<table:table-cell office:value-type="string"><text:p>` + esc(c) + `</text:p></table:table-cell>`)
			texts = append(texts, c)
		}
		b.WriteString(`</table:table-row>`)
	}
	b.WriteString(`</table:table>`)
	b.WriteString(`<text:p text:style-name="P1">Second page begins here</text:p>`)
	b.WriteString(`<text:p text:style-name="P1">Third page begins here</text:p>`)
	b.WriteString(`</office:text></office:body>`)
	return b.String(), append(texts, scripts...)
}

func odt() built {
	body, texts := textBody("Generated ODF text document")
	return built{
		note:  "ODF text document of three pages with text in seven scripts and a table",
		data:  odf("application/vnd.oasis.opendocument.text", `<?xml version="1.0" encoding="UTF-8"?><office:document-content `+odfNS+`>`+body+`</office:document-content>`),
		texts: texts, ooxml: m{"from": "odt", "to": "docx", "problems": []any{}}, pdf: m{"from": "odt", "pages": 3, "problems": []any{}},
	}
}

func fodt() built {
	body, texts := textBody("Generated flat ODF text document")
	return built{
		note:  "flat XML ODF text document of three pages",
		data:  []byte(`<?xml version="1.0" encoding="UTF-8"?><office:document ` + odfNS + ` office:mimetype="application/vnd.oasis.opendocument.text">` + body + `</office:document>`),
		texts: texts, ooxml: m{"from": "odt", "to": "docx", "problems": []any{}}, pdf: m{"from": "odt", "pages": 3, "problems": []any{}},
	}
}

// ods is a sheet whose formula cell keeps its cached value (84) as the file stores it (OpenDocument 1.3 Part 3
// (2021): office:value beside table:formula).
func ods() built {
	cell := func(attrs, text string) string {
		return `<table:table-cell ` + attrs + `><text:p>` + esc(text) + `</text:p></table:table-cell>`
	}
	content := `<?xml version="1.0" encoding="UTF-8"?><office:document-content ` + odfNS + `><office:body><office:spreadsheet>` +
		`<table:table table:name="数据"><table:table-row>` + cell(`office:value-type="string"`, "Item") + cell(`office:value-type="string"`, "数量") + `</table:table-row>` +
		`<table:table-row>` + cell(`office:value-type="string"`, "Widget") + cell(`office:value-type="float" office:value="42"`, "42") + `</table:table-row>` +
		`<table:table-row>` + cell(`office:value-type="string"`, "Doubled") + cell(`table:formula="of:=[.B2]*2" office:value-type="float" office:value="84"`, "84") + `</table:table-row>` +
		`</table:table></office:spreadsheet></office:body></office:document-content>`
	return built{
		note:  "ODF spreadsheet with a Chinese sheet name, a number and a formula with its cached value",
		data:  odf("application/vnd.oasis.opendocument.spreadsheet", content),
		texts: []string{"数据", "Item", "数量", "Widget", "42", "Doubled", "84"},
		ooxml: m{"from": "ods", "to": "xlsx", "problems": []any{}}, pdf: m{"from": "ods", "pages": 1, "problems": []any{}},
	}
}

func odp() built {
	slide := func(n int, text string) string {
		return fmt.Sprintf(`<draw:page draw:name="page%d"><draw:frame svg:x="2cm" svg:y="2cm" svg:width="20cm" svg:height="3cm">`+
			`<draw:text-box><text:p>%s</text:p></draw:text-box></draw:frame></draw:page>`, n, esc(text))
	}
	content := `<?xml version="1.0" encoding="UTF-8"?><office:document-content ` + odfNS + `><office:body><office:presentation>` +
		slide(1, "Generated slide one") + slide(2, "第二张幻灯片 مرحبا") + `</office:presentation></office:body></office:document-content>`
	return built{
		note:  "ODF presentation of two slides",
		data:  odf("application/vnd.oasis.opendocument.presentation", content),
		texts: []string{"Generated slide one", "第二张幻灯片 مرحبا"},
		ooxml: m{"from": "odp", "to": "pptx", "problems": []any{}}, pdf: m{"from": "odp", "pages": 2, "problems": []any{}},
	}
}

// rtf writes non-ASCII characters as \uN with a ? fallback (RTF 1.9.1, "Unicode RTF"), N the signed 16-bit value of
// each UTF-16 unit, and ends pages with \page.
func rtf() built {
	enc := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if r < 0x80 {
				b.WriteRune(r)
				continue
			}
			units := []rune{r}
			if r > 0xFFFF {
				r -= 0x10000
				units = []rune{0xD800 + r>>10, 0xDC00 + r&0x3FF}
			}
			for _, u := range units {
				fmt.Fprintf(&b, `\u%d?`, int16(u))
			}
		}
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`{\rtf1\ansi\ansicpg1252\deff0{\fonttbl{\f0 Liberation Serif;}}\uc1` + "\n")
	texts := []string{"Generated RTF document", "Second page of the RTF document"}
	b.WriteString(`\pard Generated RTF document\par` + "\n")
	for _, s := range scripts {
		b.WriteString(`\pard ` + enc(s) + `\par` + "\n")
	}
	b.WriteString(`\page\pard Second page of the RTF document\par}`)
	return built{
		note: "RTF document of two pages with text in seven scripts", data: []byte(b.String()),
		texts: append(texts, scripts...),
		ooxml: m{"from": "rtf", "to": "docx", "problems": []any{}}, pdf: m{"from": "rtf", "pages": 2, "problems": []any{}},
	}
}

// docx is a minimal WordprocessingML package (ECMA-376 Part 1 section 11.3.10) of three pages: page breaks
// (section 17.3.3.1, w:br w:type="page") before the second and third.
func docx() built {
	p := func(s string) string { return `<w:p><w:r><w:t xml:space="preserve">` + esc(s) + `</w:t></w:r></w:p>` }
	br := `<w:p><w:r><w:br w:type="page"/></w:r></w:p>`
	var body strings.Builder
	body.WriteString(p("Generated Word document"))
	for _, s := range scripts {
		body.WriteString(p(s))
	}
	body.WriteString(br + p("Second page of the Word document") + br + p("Third page of the Word document"))
	return built{
		note: "Word document of three pages with text in seven scripts",
		data: zipOf(
			entry{name: "[Content_Types].xml", data: `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
				`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
				`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
			entry{name: "_rels/.rels", data: `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
				`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
			entry{name: "word/document.xml", data: `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
				body.String() + `</w:body></w:document>`}),
		texts: append([]string{"Generated Word document", "Second page of the Word document", "Third page of the Word document"}, scripts...),
		ooxml: m{"from": "docx", "problems": []any{"format"}}, pdf: m{"from": "docx", "pages": 3, "problems": []any{}},
	}
}

// hostile are files the Gear refuses before the converter sees them (contract/openapi.yaml, FileProblem).
func hostile() []built {
	both := func(note string, data []byte, from string, problem string) built {
		want := m{"problems": []any{problem}}
		if from != "" {
			want["from"] = from
		}
		return built{note: note, data: data, ooxml: want, pdf: want}
	}
	zeros := strings.Repeat("\x00", 20<<20)
	content := `<?xml version="1.0" encoding="UTF-8"?><office:document-content ` + odfNS + `><office:body><office:text><text:p>x</text:p></office:text></office:body></office:document-content>`
	doctype := `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE lolz [<!ENTITY lol "lol"><!ENTITY lol2 "&lol;&lol;&lol;&lol;">]>` +
		`<office:document-content ` + odfNS + `><office:body><office:text><text:p>&lol2;</text:p></office:text></office:body></office:document-content>`
	sample, err := os.ReadFile(filepath.Join("tests", "files", "SampleDoc.doc"))
	if err != nil {
		panic(err)
	}
	return []built{
		both("ODF package with a 20 MiB entry of zeros: a compression bomb", odf("application/vnd.oasis.opendocument.text", content, entry{name: "bomb.bin", data: zeros}), "", "ratio"),
		both("ODF package whose content.xml declares entities in a DOCTYPE", odf("application/vnd.oasis.opendocument.text", doctype), "", "dtd"),
		both("flat ODF file with a DOCTYPE", []byte(`<?xml version="1.0"?><!DOCTYPE office:document SYSTEM "file:///etc/passwd"><office:document `+odfNS+` office:mimetype="application/vnd.oasis.opendocument.text"/>`), "", "dtd"),
		both("ZIP file cut off in its middle", odf("application/vnd.oasis.opendocument.text", content)[:200], "", "malformed"),
		both("Word document cut off after 4 KiB", sample[:4096], "", "malformed"),
		both("ODF package of a drawing, a kind neither operation takes", odf("application/vnd.oasis.opendocument.graphics", content), "", "format"),
		both("plain text", []byte("Just some text, not an office document.\n"), "", "format"),
		both("empty file", []byte{}, "", "format"),
	}
}

func generated() []built {
	return append([]built{odt(), fodt(), ods(), odp(), rtf(), docx()}, hostile()...)
}
