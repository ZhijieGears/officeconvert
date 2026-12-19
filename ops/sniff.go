package ops

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/ZhijieGears/officeconvert/gen"
)

// Found is what Sniff finds in a file's bytes.
type Found struct {
	Format gen.Format // empty for an encrypted Office Open XML file
	Kind   Kind       // KindNone for an encrypted Office Open XML file
	// Filter is the LibreOffice import filter the converter is told to use (LibreOffice 26.2's filter names, as
	// unoserver 3.7's info lists them); empty only for an encrypted Office Open XML file, whose package LibreOffice
	// opens with the password before it can tell which filter it takes.
	Filter    string
	Encrypted bool
}

// Sniff finds a file's format from its bytes and checks its container against the limits; the problem is empty
// when the file may go to the converter.
func Sniff(b []byte, l Limits) (Found, gen.FileProblem) {
	switch {
	case int64(len(b)) > l.FileBytes:
		return Found{}, ProblemTooLarge
	case bytes.HasPrefix(b, cfbMagic):
		return sniffCFB(b)
	case bytes.HasPrefix(b, []byte("PK\x03\x04")) || bytes.HasPrefix(b, []byte("PK\x05\x06")):
		return sniffZip(b, l)
	case bytes.HasPrefix(b, []byte(`{\rtf`)):
		// RTF 1.9.1 (2008), section "RTF Syntax": a document begins with the group {\rtf<N>.
		return Found{Format: FormatRtf, Kind: KindText, Filter: "Rich Text Format"}, ""
	}
	if f, ok := sniffBIFF(b); ok {
		return f, ""
	}
	if t := bytes.TrimLeft(bytes.TrimPrefix(b, []byte("\xEF\xBB\xBF")), " \t\r\n"); bytes.HasPrefix(t, []byte("<")) {
		return sniffFlatODF(b)
	}
	return Found{}, ProblemFormat
}

func sniffCFB(b []byte) (Found, gen.FileProblem) {
	c, err := openCFB(b)
	if err != nil {
		return Found{}, ProblemMalformed
	}
	streams := c.rootStreams()
	has := func(name string) bool { _, ok := streams[strings.ToUpper(name)]; return ok }
	switch {
	case has("EncryptedPackage"):
		// [MS-OFFCRYPTO] section 2.3.4.4: an encrypted Office Open XML package is the EncryptedPackage stream of an
		// OLE compound file.
		return Found{Encrypted: true}, ""
	case has("WordDocument"):
		// [MS-DOC] section 2.5.2 FibBase: wIdent 0xA5EC (0xA5DC in Word 6 and 95), nFib at offset 2; the flags at
		// offset 10 hold fEncrypted (0x0100).
		fib, _, err := c.stream("WordDocument", 12)
		if err != nil || len(fib) < 12 || (binary.LittleEndian.Uint16(fib) != 0xA5EC && binary.LittleEndian.Uint16(fib) != 0xA5DC) {
			return Found{}, ProblemMalformed
		}
		f := Found{Format: FormatDoc, Kind: KindText, Filter: "MS Word 97",
			Encrypted: binary.LittleEndian.Uint16(fib[10:])&0x0100 != 0}
		// [MS-DOC] section 2.5.2: nFib 0x00C1 is Word 97; smaller values are Word 6 and Word 95, which
		// LibreOffice reads with its Word 95 filter.
		if binary.LittleEndian.Uint16(fib[2:]) < 0x00C1 {
			f.Filter = "MS Word 95"
		}
		return f, ""
	case has("Workbook") || has("Book"):
		name, filter := "Workbook", "MS Excel 97"
		if !has("Workbook") {
			// [MS-XLS] section 2.1.2: BIFF8 keeps the workbook in the Workbook stream; Excel 5 and 95 (BIFF5) in Book.
			name, filter = "Book", "MS Excel 95"
		}
		s, _, err := c.stream(name, 4096)
		if err != nil {
			return Found{}, ProblemMalformed
		}
		enc, ok := filePass(s)
		if !ok {
			return Found{}, ProblemMalformed
		}
		return Found{Format: FormatXls, Kind: KindSheet, Filter: filter, Encrypted: enc}, ""
	case has("PowerPoint Document"):
		// [MS-PPT] section 2.3.2 CurrentUserAtom: headerToken 0xE391C05F for a document that is not encrypted,
		// 0xF3D1C4DF for one that is.
		cu, ok, err := c.stream("Current User", 16)
		if err != nil || !ok || len(cu) < 16 {
			return Found{}, ProblemMalformed
		}
		token := binary.LittleEndian.Uint32(cu[12:])
		if token != 0xE391C05F && token != 0xF3D1C4DF {
			return Found{}, ProblemMalformed
		}
		return Found{Format: FormatPpt, Kind: KindSlides, Filter: "MS PowerPoint 97",
			Encrypted: token == 0xF3D1C4DF || has("EncryptedSummary")}, ""
	}
	return Found{}, ProblemFormat
}

// filePass tells whether a BIFF workbook stream is encrypted: [MS-XLS] section 2.4.117, the FilePass record
// (0x002F) follows the BOF record of the workbook globals. ok is false when the stream does not start with a BOF.
func filePass(s []byte) (enc, ok bool) {
	for i, off := 0, 0; i < 16 && off+4 <= len(s); i++ {
		typ, n := binary.LittleEndian.Uint16(s[off:]), int(binary.LittleEndian.Uint16(s[off+2:]))
		if i == 0 && !isBOF(typ) {
			return false, false
		}
		if typ == 0x002F {
			return true, true
		}
		off += 4 + n
	}
	return false, true
}

// isBOF is the BOF record of every BIFF version: [MS-XLS] section 2.4.21 (BIFF8 0x0809) and the Excel 2 to 4
// record numbers of the OpenOffice.org "Microsoft Excel File Format" (2008), section 5.8 (0x0009, 0x0209, 0x0409).
func isBOF(typ uint16) bool { return typ == 0x0809 || typ == 0x0009 || typ == 0x0209 || typ == 0x0409 }

// sniffBIFF finds an Excel 2 to 4 workbook, a bare BIFF stream outside any compound file.
func sniffBIFF(b []byte) (Found, bool) {
	if len(b) < 8 {
		return Found{}, false
	}
	typ, n := binary.LittleEndian.Uint16(b), binary.LittleEndian.Uint16(b[2:])
	if typ == 0x0809 || !isBOF(typ) || n < 4 || n > 16 {
		return Found{}, false
	}
	enc, _ := filePass(b)
	return Found{Format: FormatXls, Kind: KindSheet, Filter: "MS Excel 4.0", Encrypted: enc}, true
}

// Main document content types of Office Open XML, ECMA-376 Part 1 (2016) sections 11.3.10, 12.3.23 and 13.3.6, and the
// macro-enabled ones of [MS-OFFMACRO2] section 2.1, with the import filter LibreOffice reads each kind with.
var ooxmlMain = []struct {
	suffix string
	found  Found
}{
	{".wordprocessingml.document.main+xml", Found{Format: FormatDocx, Kind: KindText, Filter: "MS Word 2007 XML"}},
	{".wordprocessingml.template.main+xml", Found{Format: FormatDocx, Kind: KindText, Filter: "MS Word 2007 XML"}},
	{"ms-word.document.macroEnabled.main+xml", Found{Format: FormatDocx, Kind: KindText, Filter: "MS Word 2007 XML"}},
	{"ms-word.template.macroEnabledTemplate.main+xml", Found{Format: FormatDocx, Kind: KindText, Filter: "MS Word 2007 XML"}},
	{".spreadsheetml.sheet.main+xml", Found{Format: FormatXlsx, Kind: KindSheet, Filter: "Calc MS Excel 2007 XML"}},
	{".spreadsheetml.template.main+xml", Found{Format: FormatXlsx, Kind: KindSheet, Filter: "Calc MS Excel 2007 XML"}},
	{"ms-excel.sheet.macroEnabled.main+xml", Found{Format: FormatXlsx, Kind: KindSheet, Filter: "Calc MS Excel 2007 XML"}},
	{"ms-excel.template.macroEnabled.main+xml", Found{Format: FormatXlsx, Kind: KindSheet, Filter: "Calc MS Excel 2007 XML"}},
	{".presentationml.presentation.main+xml", Found{Format: FormatPptx, Kind: KindSlides, Filter: "Impress MS PowerPoint 2007 XML"}},
	{".presentationml.template.main+xml", Found{Format: FormatPptx, Kind: KindSlides, Filter: "Impress MS PowerPoint 2007 XML"}},
	{".presentationml.slideshow.main+xml", Found{Format: FormatPptx, Kind: KindSlides, Filter: "Impress MS PowerPoint 2007 XML"}},
	{"ms-powerpoint.presentation.macroEnabled.main+xml", Found{Format: FormatPptx, Kind: KindSlides, Filter: "Impress MS PowerPoint 2007 XML"}},
	{"ms-powerpoint.template.macroEnabled.main+xml", Found{Format: FormatPptx, Kind: KindSlides, Filter: "Impress MS PowerPoint 2007 XML"}},
	{"ms-powerpoint.slideshow.macroEnabled.main+xml", Found{Format: FormatPptx, Kind: KindSlides, Filter: "Impress MS PowerPoint 2007 XML"}},
}

// ODF media types of OpenDocument 1.3 Part 2 (2021) section 3.3 and appendix C, with LibreOffice's import filters for
// the packaged (first) and flat XML (second) forms.
var odfTypes = map[string]struct {
	format         gen.Format
	kind           Kind
	package_, flat string
}{
	"application/vnd.oasis.opendocument.text":                  {FormatOdt, KindText, "writer8", "OpenDocument Text Flat XML"},
	"application/vnd.oasis.opendocument.text-template":         {FormatOdt, KindText, "writer8_template", "OpenDocument Text Flat XML"},
	"application/vnd.oasis.opendocument.spreadsheet":           {FormatOds, KindSheet, "calc8", "OpenDocument Spreadsheet Flat XML"},
	"application/vnd.oasis.opendocument.spreadsheet-template":  {FormatOds, KindSheet, "calc8_template", "OpenDocument Spreadsheet Flat XML"},
	"application/vnd.oasis.opendocument.presentation":          {FormatOdp, KindSlides, "impress8", "OpenDocument Presentation Flat XML"},
	"application/vnd.oasis.opendocument.presentation-template": {FormatOdp, KindSlides, "impress8_template", "OpenDocument Presentation Flat XML"},
}

// errLimit carries the problem of a limit a ZIP package goes past.
type errLimit struct{ p gen.FileProblem }

func (e errLimit) Error() string { return string(e.p) }

func sniffZip(b []byte, l Limits) (Found, gen.FileProblem) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return Found{}, ProblemMalformed
	}
	if len(z.File) > l.Parts {
		return Found{}, ProblemTooManyParts
	}
	var declared uint64
	files := map[string]*zip.File{}
	for _, f := range z.File {
		declared += f.UncompressedSize64
		files[f.Name] = f
	}
	if declared > uint64(l.UnpackedBytes) {
		return Found{}, ProblemTooLarge
	}
	read := func(name string) ([]byte, error) {
		f, ok := files[name]
		if !ok {
			return nil, errors.New("missing")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer func() { _ = rc.Close() }()
		return io.ReadAll(io.LimitReader(rc, min(int64(f.UncompressedSize64), 1<<20)+1))
	}
	var found Found
	encrypted := map[string]bool{}
	if mt, err := read("mimetype"); err == nil {
		// OpenDocument 1.3 Part 2 section 3.3: the media type is the content of the mimetype file.
		t, ok := odfTypes[string(mt)]
		if !ok {
			return Found{}, ProblemFormat
		}
		found = Found{Format: t.format, Kind: t.kind, Filter: t.package_}
		manifest, err := read("META-INF/manifest.xml")
		if err != nil {
			return Found{}, ProblemMalformed
		}
		if found.Encrypted, err = odfEncrypted(manifest, encrypted); err != nil {
			return Found{}, ProblemMalformed
		}
	} else {
		ct, err := read("[Content_Types].xml")
		if err != nil {
			return Found{}, ProblemFormat
		}
		rels, err := read("_rels/.rels")
		if err != nil {
			return Found{}, ProblemMalformed
		}
		t, err := mainContentType(ct, rels)
		if err != nil {
			return Found{}, ProblemMalformed
		}
		i := -1
		for j, m := range ooxmlMain {
			if strings.HasSuffix(t, m.suffix) {
				i = j
			}
		}
		if i < 0 {
			return Found{}, ProblemFormat
		}
		found = ooxmlMain[i].found
	}
	var inflated int64
	for _, f := range z.File {
		n, err := checkEntry(f, l, l.UnpackedBytes-inflated, !encrypted[f.Name])
		if err != nil {
			var e errLimit
			if errors.As(err, &e) {
				return Found{}, e.p
			}
			return Found{}, ProblemMalformed
		}
		inflated += n
	}
	return found, ""
}

// checkEntry inflates one entry, checking its CRC (archive/zip does at the end), the bytes left of unpacked_bytes,
// the ratio once past 1 MiB and, for an XML part, that it has no DOCTYPE.
func checkEntry(f *zip.File, l Limits, left int64, xmlCheck bool) (int64, error) {
	if f.UncompressedSize64 > 1<<20 && f.CompressedSize64 > 0 && f.UncompressedSize64/f.CompressedSize64 > uint64(l.Ratio) {
		return 0, errLimit{ProblemRatio}
	}
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer func() { _ = rc.Close() }()
	r := &countReader{r: rc, left: left, ratio: l.Ratio, compressed: int64(f.CompressedSize64)}
	if xmlCheck && (strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels")) {
		if err := noDTD(r); err != nil {
			return 0, err
		}
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return 0, err
	}
	return r.n, nil
}

type countReader struct {
	r                 io.Reader
	n, left           int64
	ratio, compressed int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	switch {
	case c.n > c.left:
		return n, errLimit{ProblemTooLarge}
	case c.n > 1<<20 && c.n > c.ratio*max(c.compressed, 1):
		return n, errLimit{ProblemRatio}
	}
	return n, err
}

// noDTD reads an XML part up to its root element; a document type declaration is refused (ISO/IEC 29500-2:2021
// section 8.1.4 forbids it in OPC parts; ODF parts have none but LibreOffice's Basic ones), which rules out
// entity declarations and external entities.
func noDTD(r io.Reader) error {
	d := xml.NewDecoder(r)
	for {
		t, err := d.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		switch t := t.(type) {
		case xml.Directive:
			if bytes.HasPrefix(bytes.TrimSpace(t), []byte("DOCTYPE")) && !basicDoctype(t) {
				return errLimit{ProblemDTD}
			}
		case xml.StartElement:
			return nil
		}
	}
}

// basicDoctype is the one document type declaration LibreOffice writes in ODF packages: its Basic libraries and
// dialogs (Basic/, Dialogs/) name OpenOffice.org's public DTD by a file name only, with no internal subset, so no
// entity is declared and nothing is fetched (as LibreOffice 26.2.6 saves a document with a Basic module:
// libraries.dtd, library.dtd, module.dtd; dialog.dtd for its dialogs).
func basicDoctype(d []byte) bool {
	f := strings.Fields(string(d))
	return len(f) == 7 && f[2] == "PUBLIC" && strings.Join(f[3:6], " ") == `"-//OpenOffice.org//DTD OfficeDocument 1.0//EN"` &&
		slices.Contains([]string{`"libraries.dtd"`, `"library.dtd"`, `"module.dtd"`, `"dialog.dtd"`}, f[6])
}

// odfEncrypted tells whether an ODF manifest lists encrypted files (OpenDocument 1.3 Part 2 section 4.8: a
// manifest:file-entry with a manifest:encryption-data child) and records them in names.
func odfEncrypted(manifest []byte, names map[string]bool) (bool, error) {
	if err := noDTD(bytes.NewReader(manifest)); err != nil {
		return false, err
	}
	d := xml.NewDecoder(bytes.NewReader(manifest))
	entry := ""
	some := false
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			return some, nil
		}
		if err != nil {
			return false, err
		}
		if s, ok := t.(xml.StartElement); ok {
			switch s.Name.Local {
			case "file-entry":
				entry = ""
				for _, a := range s.Attr {
					if a.Name.Local == "full-path" {
						entry = a.Value
					}
				}
			case "encryption-data":
				names[entry], some = true, true
			}
		}
	}
}

// mainContentType is the content type of an OPC package's main part: ISO/IEC 29500-2:2021 sections 8.3 and 10.1.2,
// the target of the package relationship of type officeDocument, and its content type from an Override or else
// the Default for its extension.
func mainContentType(ct, rels []byte) (string, error) {
	for _, b := range [][]byte{ct, rels} {
		if err := noDTD(bytes.NewReader(b)); err != nil {
			return "", err
		}
	}
	var r struct {
		Rels []struct {
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := xml.Unmarshal(rels, &r); err != nil {
		return "", err
	}
	target := ""
	for _, x := range r.Rels {
		if strings.HasSuffix(x.Type, "/officeDocument") {
			target = "/" + strings.TrimPrefix(path.Clean("/"+x.Target), "/")
		}
	}
	if target == "" {
		return "", errors.New("no officeDocument relationship")
	}
	var t struct {
		Defaults []struct {
			Extension   string `xml:"Extension,attr"`
			ContentType string `xml:"ContentType,attr"`
		} `xml:"Default"`
		Overrides []struct {
			PartName    string `xml:"PartName,attr"`
			ContentType string `xml:"ContentType,attr"`
		} `xml:"Override"`
	}
	if err := xml.Unmarshal(ct, &t); err != nil {
		return "", err
	}
	for _, o := range t.Overrides {
		if strings.EqualFold(o.PartName, target) {
			return o.ContentType, nil
		}
	}
	ext := strings.TrimPrefix(path.Ext(target), ".")
	for _, d := range t.Defaults {
		if strings.EqualFold(d.Extension, ext) {
			return d.ContentType, nil
		}
	}
	return "", errors.New("no content type for the main part")
}

// sniffFlatODF finds a flat XML OpenDocument file: OpenDocument 1.3 Part 3 (2021) section 2.2.1, a single
// office:document root element whose office:mimetype attribute names the document type.
func sniffFlatODF(b []byte) (Found, gen.FileProblem) {
	d := xml.NewDecoder(bytes.NewReader(b))
	for {
		t, err := d.RawToken()
		if err != nil {
			return Found{}, ProblemFormat
		}
		switch t := t.(type) {
		case xml.Directive:
			if bytes.HasPrefix(bytes.TrimSpace(t), []byte("DOCTYPE")) {
				return Found{}, ProblemDTD
			}
		case xml.StartElement:
			if t.Name.Local != "document" {
				return Found{}, ProblemFormat
			}
			for _, a := range t.Attr {
				if a.Name.Local == "mimetype" {
					if o, ok := odfTypes[a.Value]; ok {
						return Found{Format: o.format, Kind: o.kind, Filter: o.flat}, ""
					}
				}
			}
			return Found{}, ProblemFormat
		}
	}
}
