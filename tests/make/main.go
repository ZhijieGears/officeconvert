// Command make writes the cases of tests/cases and the texts of the documents it builds (tests/sources/generated.json):
// go run ./tests/make <dir>. The public files of tests/files go into the cases as they are; the expected values of a
// case come from outside the converter: the file's own record of what it is (the producing application's format,
// Word's page count in the summary information), the document this generator builds (reference), or the outputs of
// the references in tests/sources (reference).
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type m = map[string]any

// A public file of tests/files: where it comes from (its licence is that of its repository, below), and what each
// operation gives for it, without the file (./README.md, 测试).
type public struct {
	file, url, password string
	ooxml               m
	pdf                 m
	note                string
}

// lokOptions says LibreOfficeKit opens encrypted ODF and OOXML files with a password, and no other: gotenberg/lok
// v0.0.16's comment on BuildLoadOptions.
const lokOptions = "https://github.com/gotenberg/lok/blob/v0.0.16/pkg/lok/options.go#L552"

const (
	poi  = "https://github.com/apache/poi/blob/e34e5aa20f91862c692afa6f5da86c5f1f32083f/test-data/"
	tika = "https://github.com/apache/tika/blob/76c7d9be1a9de4572ffd4217d8ce699a8b43064e/tika-parsers/tika-parsers-standard/tika-parsers-standard-modules/tika-parser-microsoft-module/src/test/resources/test-documents/"
	lo   = "https://github.com/LibreOffice/core/blob/029cc0bcbdef1d93e8b50956ad1e5e07a09db851/"
)

// encrypted-secret.docx is LibreOffice 26.2.6.3's export (filter MS Word 2007 XML, password secret) of the ODF text
// document odt() builds, so its expected values come from that document (url reference).
//
// Licences: Apache POI's and Apache Tika's test files are under the Apache License 2.0 of their repositories
// (https://github.com/apache/poi/blob/trunk/LICENSE, https://github.com/apache/tika/blob/main/LICENSE.txt);
// LibreOffice's under the Mozilla Public License 2.0 of its repository (https://github.com/LibreOffice/core/blob/master/COPYING.MPL).
var files = []public{
	{
		file: "SampleDoc.doc", url: poi + "document/SampleDoc.doc", note: "Word 2007 saving a Word 97–2003 document; its summary information says 2 pages",
		ooxml: m{"from": "doc", "to": "docx", "problems": []any{}}, pdf: m{"from": "doc", "pages": 2, "problems": []any{}},
	},
	{
		file: "HeaderFooterUnicode.doc", url: poi + "document/HeaderFooterUnicode.doc", note: "Word document with Unicode text in the body, headers and footers; 2 pages",
		ooxml: m{"from": "doc", "to": "docx", "problems": []any{}}, pdf: m{"from": "doc", "pages": 2, "problems": []any{}},
	},
	{
		file: "SimpleMacro.doc", url: poi + "document/SimpleMacro.doc", note: "Word document with a VBA macro project",
		ooxml: m{"from": "doc", "to": "docx", "problems": []any{}},
	},
	{
		file: "password_password_cryptoapi.doc", url: lokOptions, password: "password",
		note:  "Word document encrypted with CryptoAPI RC4, with its password: LibreOfficeKit opens encrypted ODF and OOXML only (gotenberg/lok v0.0.16)",
		ooxml: m{"from": "doc", "problems": []any{"encrypted"}},
	},
	{
		file: "password_password_cryptoapi.doc", url: poi + "document/password_password_cryptoapi.doc",
		note:  "Word document encrypted with CryptoAPI RC4, without its password",
		ooxml: m{"from": "doc", "problems": []any{"encrypted"}},
	},
	{
		file: "password_password_cryptoapi.doc", url: poi + "document/password_password_cryptoapi.doc", password: "wrong",
		note:  "Word document encrypted with CryptoAPI RC4, with a wrong password",
		ooxml: m{"from": "doc", "problems": []any{"encrypted"}},
	},
	{
		file: "SampleSS.xls", url: poi + "spreadsheet/SampleSS.xls", note: "Excel 2007 saving an Excel 97–2003 workbook",
		ooxml: m{"from": "xls", "to": "xlsx", "problems": []any{}},
	},
	{
		file: "chinese-provinces.xls", url: poi + "spreadsheet/chinese-provinces.xls", note: "Excel workbook with Chinese text",
		ooxml: m{"from": "xls", "to": "xlsx", "problems": []any{}},
	},
	{
		file: "password.xls", url: lokOptions, password: "password",
		note:  "Excel workbook encrypted with RC4, with its password: LibreOfficeKit opens encrypted ODF and OOXML only (gotenberg/lok v0.0.16)",
		ooxml: m{"from": "xls", "problems": []any{"encrypted"}},
	},
	{
		file: "testWPSAttachment.xls", url: tika + "testWPSAttachment.xls", note: "WPS Spreadsheets (WPS Office 11) workbook with embedded files",
		ooxml: m{"from": "xls", "to": "xlsx", "problems": []any{}},
	},
	{
		file: "basic_test_ppt_file.ppt", url: poi + "slideshow/basic_test_ppt_file.ppt", note: "PowerPoint 97–2003 presentation",
		ooxml: m{"from": "ppt", "to": "pptx", "problems": []any{}},
	},
	{
		file: "Password_Protected-hello.ppt", url: poi + "slideshow/Password_Protected-hello.ppt",
		note:  "PowerPoint presentation encrypted with CryptoAPI, without its password",
		ooxml: m{"from": "ppt", "problems": []any{"encrypted"}},
	},
	{
		file: "lo-redline-1.doc", url: lo + "sw/qa/core/data/ww8/fail/redline-1.doc", note: "LibreOffice's fuzzing failure: a compound file whose DIFAT points past the file",
		ooxml: m{"problems": []any{"malformed"}},
	},
	{
		file: "lo-hang-2.doc", url: lo + "sw/qa/core/data/ww8/fail/hang-2.doc",
		note:  "LibreOffice's fuzzing failure that once hung its Word import: its 1Table stream declares 2147420703 bytes in a file of 10 KiB (olefile 0.47 reports it)",
		ooxml: m{"problems": []any{"malformed"}},
	},
	{
		file: "rtl.docx", url: poi + "document/rtl.docx", note: "Word document with right-to-left text; its app.xml says 1 page",
		ooxml: m{"from": "docx", "problems": []any{"format"}}, pdf: m{"from": "docx", "pages": 1, "problems": []any{}},
	},
	{
		file: "with_japanese.pptx", url: poi + "slideshow/with_japanese.pptx", note: "PowerPoint presentation with Japanese text; its app.xml says 1 slide",
		pdf: m{"from": "pptx", "pages": 1, "problems": []any{}},
	},
	{
		file: "unicodeSheetName.xlsx", url: poi + "spreadsheet/unicodeSheetName.xlsx", note: "Excel workbook with Unicode sheet names",
		pdf: m{"from": "xlsx", "pages": "soffice", "problems": []any{}},
	},
	{
		file: "chartTitle_withTitle.xlsx", url: poi + "spreadsheet/chartTitle_withTitle.xlsx", note: "Excel workbook with a titled chart",
		pdf: m{"from": "xlsx", "pages": "soffice", "problems": []any{}},
	},
	{
		file: "protected_agile.docx", url: poi + "poifs/protected_agile.docx",
		note:  "Word document encrypted with ECMA-376 agile encryption under the default password VelvetSweatshop, which opens without one; the app.xml in it says 1 page",
		ooxml: m{"problems": []any{"format"}}, pdf: m{"pages": 1, "problems": []any{}},
	},
	{
		file: "encrypted-secret.docx", url: "reference", password: "secret",
		note: "LibreOffice 26.2.6.3's agile encryption of the generated three-page ODF text document under the password secret",
		pdf:  m{"pages": 3, "problems": []any{}},
	},
	{
		file: "encrypted-secret.docx", url: "reference",
		note: "the same encrypted Word document without its password",
		pdf:  m{"problems": []any{"encrypted"}},
	},
	{
		file: "encrypted-secret.docx", url: "reference", password: "wrong",
		note: "the same encrypted Word document with a wrong password",
		pdf:  m{"problems": []any{"encrypted"}},
	},
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./tests/make <dir>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dir string) error {
	pages, err := sofficePages()
	if err != nil {
		return err
	}
	var ooxml, pdf []m
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join("tests", "files", f.file))
		if err != nil {
			return err
		}
		add := func(to *[]m, want m, params m) {
			c := m{"note": f.note, "source": f.url, "input": base64.StdEncoding.EncodeToString(b)}
			if f.password != "" {
				c["password"] = f.password
			}
			if params != nil {
				c["params"] = params
			}
			for k, v := range want {
				if v == "soffice" {
					// No outside source gives this count: the reference's run in tests/sources/soffice.json does.
					n, ok := pages[f.note]
					if !ok {
						panic("tests/sources/soffice.json has no pages for " + f.note)
					}
					v, c["source"] = n, "reference"
				}
				c[k] = v
			}
			*to = append(*to, c)
		}
		if f.ooxml != nil {
			add(&ooxml, f.ooxml, nil)
		}
		if f.pdf != nil {
			add(&pdf, f.pdf, nil)
		}
	}
	var texts []m
	for _, g := range generated() {
		c := m{"note": g.note, "source": "reference", "input": base64.StdEncoding.EncodeToString(g.data)}
		if g.ooxml != nil {
			c2 := clone(c)
			for k, v := range g.ooxml {
				c2[k] = v
			}
			ooxml = append(ooxml, c2)
		}
		if g.pdf != nil {
			c2 := clone(c)
			for k, v := range g.pdf {
				c2[k] = v
			}
			pdf = append(pdf, c2)
		}
		if len(g.texts) > 0 {
			texts = append(texts, m{"note": g.note, "texts": g.texts})
		}
	}
	out := map[string]any{
		"cases/to-ooxml.json":    m{"operation": "toOoxml", "echo": []string{"file"}, "cases": ooxml},
		"cases/to-pdf.json":      m{"operation": "toPdf", "echo": []string{"file"}, "cases": pdf},
		"sources/generated.json": m{"entries": texts},
	}
	for name, v := range out {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		e.SetIndent("", " ")
		if err := e.Encode(v); err != nil {
			return err
		}
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func clone(c m) m {
	out := m{}
	for k, v := range c {
		out[k] = v
	}
	return out
}

// sofficePages reads the page counts of tests/sources/soffice.json, the reference's PDFs of the cases no outside
// source counts the pages of.
func sofficePages() (map[string]int, error) {
	b, err := os.ReadFile(filepath.Join("tests", "sources", "soffice.json"))
	if err != nil {
		return nil, err
	}
	var s struct {
		Entries []struct {
			Note  string `json:"note"`
			Pages int    `json:"pages"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, e := range s.Entries {
		out[e.Note] = e.Pages
	}
	return out, nil
}
