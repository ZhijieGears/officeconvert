package ops

import (
	"bytes"
	"context"
	"errors"
	"strconv"

	"github.com/ZhijieGears/officeconvert/gen"
)

type Source struct {
	Data     []byte
	Password string
}

type Converted struct {
	From     gen.Format
	To       gen.Format
	File     []byte
	Pages    int
	Problems []gen.FileProblem
}

func fail(f Found, p gen.FileProblem) Converted {
	return Converted{From: f.Format, Problems: []gen.FileProblem{p}}
}

// ooxmlOut is the Office Open XML export filter (LibreOffice 26.2's filter names, as unoserver v3.7's info lists them)
// and format of each kind.
func ooxmlOut(k Kind) (filter string, format gen.Format) {
	switch k {
	case KindSheet:
		return "Calc MS Excel 2007 XML", FormatXlsx
	case KindSlides:
		return "Impress MS PowerPoint 2007 XML", FormatPptx
	case KindText, KindNone:
	}
	return "MS Word 2007 XML", FormatDocx
}

// pdfVersion is the value of the PDF export's SelectPdfVersion filter data in LibreOffice 26.2: 1, 2 and 3 for
// PDF/A-1b, -2b and -3b, 0 for PDF 1.7 (TestPDFAParts reads the part back from the XMP metadata).
func pdfVersion(a gen.PdfRequestPdfA) (string, bool) {
	switch a {
	case gen.PdfRequestPdfANone:
		return "0", true
	case gen.PdfRequestPdfAA1b:
		return "1", true
	case gen.PdfRequestPdfAA2b:
		return "2", true
	case gen.PdfRequestPdfAA3b:
		return "3", true
	}
	return "", false
}

func (p *Pool) ToOoxml(ctx context.Context, s Source, l Limits) (Converted, error) {
	f, problem := Sniff(s.Data, l)
	if problem != "" {
		return fail(f, problem), nil
	}
	if f.Kind == KindNone || f.Format == FormatDocx || f.Format == FormatXlsx || f.Format == FormatPptx {
		return fail(f, ProblemFormat), nil
	}
	filter, format := ooxmlOut(f.Kind)
	c := call{data: s.Data, convertTo: string(format), exportFilter: filter, importFilter: f.Filter, password: s.Password}
	out, err := p.convert(ctx, c, l.duration())
	if r, done, err := outcome(f, err); done {
		return r, err
	}
	// ISO/IEC 29500-2:2021 annex C: an OPC package is a ZIP archive.
	if !bytes.HasPrefix(out, []byte("PK\x03\x04")) {
		return fail(f, ProblemUnreadable), nil
	}
	return Converted{From: f.Format, To: format, File: out, Problems: []gen.FileProblem{}}, nil
}

func (p *Pool) ToPdf(ctx context.Context, s Source, pdfA gen.PdfRequestPdfA, l Limits) (Converted, error) {
	f, problem := Sniff(s.Data, l)
	if problem != "" {
		return fail(f, problem), nil
	}
	version, ok := pdfVersion(pdfA)
	if !ok {
		return Converted{}, errors.New("unknown pdf_a value " + string(pdfA))
	}
	// LibreOffice 26.2's PDF export filter data: PageRange stops the export one page past the limit, so a document
	// over it is found without laying out more.
	c := call{
		data: s.Data, convertTo: "pdf", importFilter: f.Filter, password: s.Password,
		filterOptions: []string{"SelectPdfVersion=" + version, "PageRange=1-" + strconv.Itoa(l.Pages+1)},
	}
	out, err := p.convert(ctx, c, l.duration())
	if r, done, err := outcome(f, err); done {
		return r, err
	}
	pages := CountPages(out)
	switch {
	case pages < 1:
		return fail(f, ProblemUnreadable), nil
	case pages > l.Pages:
		return fail(f, ProblemTooManyPages), nil
	}
	return Converted{From: f.Format, File: out, Pages: pages, Problems: []gen.FileProblem{}}, nil
}

// outcome maps a failed conversion to the file's problem (contract/openapi.yaml, FileProblem), or to the request's
// error; done is false on success.
func outcome(f Found, err error) (Converted, bool, error) {
	switch {
	case err == nil:
		return Converted{}, false, nil
	case errors.Is(err, errTooSlow) || errors.Is(err, errOverTime):
		return fail(f, ProblemTooSlow), true, nil
	case errors.Is(err, errGone):
		return fail(f, ProblemCrashed), true, nil
	case errors.As(err, new(errFault)):
		if f.Encrypted {
			// No password or a wrong one. Files encrypted under Office's default password (VelvetSweatshop, Apache
			// POI 6.0.1's Decryptor.DEFAULT_PASSWORD) open without one, so every encrypted file is tried.
			return fail(f, ProblemEncrypted), true, nil
		}
		return fail(f, ProblemUnreadable), true, nil
	default:
		return Converted{}, true, err
	}
}

// CountPages counts the page objects of a PDF written by LibreOffice: ISO 32000-1:2008 section 7.7.3.3, a page is
// a dictionary of /Type /Page. LibreOffice 26.2 writes every object outside object streams and compresses only
// stream contents, so each page dictionary is plain text in the file.
func CountPages(pdf []byte) int {
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		return 0
	}
	n := 0
	for rest := pdf; ; {
		i := bytes.Index(rest, []byte("/Type"))
		if i < 0 {
			return n
		}
		rest = bytes.TrimLeft(rest[i+5:], " \t\r\n")
		if after, ok := bytes.CutPrefix(rest, []byte("/Page")); ok && (len(after) == 0 || !isNameChar(after[0])) {
			n++
		}
	}
}

// isNameChar: ISO 32000-1:2008 section 7.2.2, a name ends at white space or a delimiter.
func isNameChar(c byte) bool {
	return !bytes.ContainsRune([]byte(" \t\r\n\f\x00()<>[]{}/%"), rune(c))
}
