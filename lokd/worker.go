package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"path/filepath"

	"github.com/gotenberg/lok/pkg/lok"
)

// request is one conversion, a line of JSON on the worker's standard input.
type request struct {
	In, Out    string
	To         string // docx, xlsx, pptx or pdf
	Password   string
	PdfVersion int    // LibreOffice's SelectPdfVersion: 0 PDF 1.7, 1 to 3 PDF/A-1b to -3b
	PageRange  string // PDF only: the pages to export
}

// result answers a request, a line of JSON on the worker's standard output. Code is lok v0.0.16's error code
// (README, long-running mode): load_failed, invalid_password, save_failed.
type result struct {
	OK    bool   `json:"ok"`
	Code  string `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
}

// work loads LibreOffice once and converts the requests it reads until its input ends. It answers {"ok":true} first,
// once LibreOffice is up.
func work(args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	program := fs.String("program", "", "LibreOffice's program directory")
	profile := fs.String("profile", "", "the user profile directory, seeded with registrymodifications.xcu")
	if err := fs.Parse(args); err != nil {
		return err
	}
	office, err := lok.InitWithUserProfile(*program, *profile)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	if err := enc.Encode(result{OK: true}); err != nil {
		return err
	}
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64<<10), 1<<20)
	for lines.Scan() {
		var r request
		if err := json.Unmarshal(lines.Bytes(), &r); err != nil {
			return err
		}
		if err := enc.Encode(convert(office, r)); err != nil {
			return err
		}
	}
	return lines.Err()
}

func convert(office *lok.Office, r request) result {
	opts := lok.DefaultOptions()
	opts.Password = r.Password
	options := lok.BuildLoadOptions(opts)
	switch filepath.Ext(r.In) {
	case ".doc", ".xls", ".ppt":
		// LibreOfficeKit 26.8.3 stops the whole process ("Unspecified Application Error") when it asks for the
		// password of an encrypted Word, Excel or PowerPoint 97–2003 file; in batch mode it asks nothing and the
		// load fails instead. Such a file opens only without a password, under Office's default one.
		options = "Batch=true," + options
	}
	doc, err := office.LoadDocumentWithPassword(r.In, options, r.Password)
	if err != nil {
		if errors.Is(err, lok.ErrInvalidPassword) {
			return result{Code: "invalid_password", Error: err.Error()}
		}
		return result{Code: "load_failed", Error: err.Error()}
	}
	defer doc.Close()
	filterOptions := ""
	if r.To == "pdf" {
		opts.PDFVersion, opts.PageRanges = r.PdfVersion, r.PageRange
		filterOptions = lok.BuildFilterOptions(opts)
	}
	// LibreOfficeKit's saveAs takes the target by its extension and picks the export filter of the document's kind:
	// MS Word 2007 XML, Calc MS Excel 2007 XML, Impress MS PowerPoint 2007 XML, or the kind's PDF export (LibreOffice
	// 26.8.3, desktop/source/lib/init.cxx).
	if err := doc.SaveAs(r.Out, r.To, filterOptions); err != nil {
		return result{Code: "save_failed", Error: err.Error()}
	}
	return result{OK: true}
}
