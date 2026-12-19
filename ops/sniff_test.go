package ops

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZhijieGears/officeconvert/gen"
)

func pkg(t *testing.T, entries ...[2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		f, err := w.Create(e[0])
		if err == nil {
			_, err = f.Write([]byte(e[1]))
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

const contentTypes = `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
	`<Default Extension="xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/></Types>`

const rels = `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="r" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`

func TestZipLimits(t *testing.T) {
	small := Limits{FileBytes: 1 << 30, UnpackedBytes: 4 << 20, Parts: 4, Ratio: 50, Pages: 1, Seconds: 1}
	base := [][2]string{{"[Content_Types].xml", contentTypes}, {"_rels/.rels", rels}, {"xl/workbook.xml", "<workbook/>"}}
	for _, c := range []struct {
		name  string
		data  []byte
		l     Limits
		found gen.Format
		want  gen.FileProblem
	}{
		{"main part by its Default content type", pkg(t, base...), small, FormatXlsx, ""},
		{"too many entries", pkg(t, append(base, [2]string{"a", ""}, [2]string{"b", ""})...), small, "", ProblemTooManyParts},
		{"entries inflating past unpacked_bytes", pkg(t, append(base, [2]string{"big", strings.Repeat("abcdefghij", 500000)})...), small, "", ProblemTooLarge},
		{"an entry past 1 MiB inflating 50 times over", pkg(t, append(base, [2]string{"zeros", strings.Repeat("\x00", 2<<20)})...), small, "", ProblemRatio},
		{"a DOCTYPE in a part", pkg(t, base[0], base[1], [2]string{"xl/workbook.xml", `<?xml version="1.0"?><!DOCTYPE x [<!ENTITY a "b">]><workbook/>`}), small, "", ProblemDTD},
		{"a package without its main part's relationship", pkg(t, base[0], [2]string{"_rels/.rels", `<Relationships/>`}), small, "", ProblemMalformed},
		{"a binary workbook", pkg(t, [2]string{"[Content_Types].xml", strings.Replace(contentTypes, "spreadsheetml.sheet.main+xml", "ms-excel.sheet.binary.macroEnabled.main", 1)}, base[1]), small, "", ProblemFormat},
		{"larger than file_bytes", pkg(t, base...), Limits{FileBytes: 10}, "", ProblemTooLarge},
	} {
		f, p := Sniff(c.data, c.l)
		if p != c.want || f.Format != c.found {
			t.Errorf("%s: %q %q, want %q %q", c.name, f.Format, p, c.found, c.want)
		}
	}
}

// cfbFile builds an OLE compound file of version 3 ([MS-CFB] section 2.2) with one FAT sector (sector 0), the
// directory in sector 1 and a stream in sectors 2 and on; fat gives the FAT entries after those of the first two.
func cfbFile(name string, stream []byte, fat ...uint32) []byte {
	b := make([]byte, 512*(3+len(stream)/512+1))
	copy(b, cfbMagic)
	le := binary.LittleEndian
	le.PutUint16(b[0x1A:], 3)
	le.PutUint16(b[0x1C:], 0xFFFE)
	le.PutUint16(b[0x1E:], 9)
	le.PutUint16(b[0x20:], 6)
	le.PutUint32(b[0x2C:], 1)
	le.PutUint32(b[0x30:], 1)
	le.PutUint32(b[0x38:], 4096)
	le.PutUint32(b[0x3C:], endOfChain)
	le.PutUint32(b[0x44:], endOfChain)
	for i := range 109 {
		le.PutUint32(b[0x4C+4*i:], 0xFFFFFFFF)
	}
	le.PutUint32(b[0x4C:], 0)
	fatSector := b[512:1024]
	for i := range 128 {
		le.PutUint32(fatSector[4*i:], 0xFFFFFFFF)
	}
	le.PutUint32(fatSector[0:], 0xFFFFFFFD)
	le.PutUint32(fatSector[4:], endOfChain)
	for i, v := range fat {
		le.PutUint32(fatSector[4*(2+i):], v)
	}
	dir := b[1024:1536]
	entry := func(off int, n string, kind byte, child uint32, start uint32, size uint64) {
		e := dir[off : off+128]
		for i, r := range n {
			le.PutUint16(e[2*i:], uint16(r))
		}
		le.PutUint16(e[0x40:], uint16(2*len(n)+2))
		e[0x42] = kind
		le.PutUint32(e[0x44:], 0xFFFFFFFF)
		le.PutUint32(e[0x48:], 0xFFFFFFFF)
		le.PutUint32(e[0x4C:], child)
		le.PutUint32(e[0x74:], start)
		le.PutUint64(e[0x78:], size)
	}
	entry(0, "Root Entry", 5, 1, endOfChain, 0)
	entry(128, name, 2, 0xFFFFFFFF, 2, 4096)
	copy(b[1536:], stream)
	return b
}

func TestCFB(t *testing.T) {
	fib := make([]byte, 4096)
	binary.LittleEndian.PutUint16(fib, 0xA5EC)
	binary.LittleEndian.PutUint16(fib[2:], 0x00C1)
	chain := []uint32{3, 4, 5, 6, 7, 8, 9, endOfChain}
	good := cfbFile("WordDocument", fib, chain...)
	if f, p := Sniff(good, DefaultLimits()); p != "" || f.Format != FormatDoc || f.Filter != "MS Word 97" || f.Encrypted {
		t.Errorf("a Word 97 document: %+v %q", f, p)
	}
	binary.LittleEndian.PutUint16(fib[10:], 0x0100)
	if f, _ := Sniff(cfbFile("WordDocument", fib, chain...), DefaultLimits()); !f.Encrypted {
		t.Error("fEncrypted is not read")
	}
	loop := cfbFile("WordDocument", fib, 3, 2) // [MS-CFB] section 2.3: FAT entry 3 points back to sector 2
	done := make(chan gen.FileProblem)
	go func() { _, p := Sniff(loop, DefaultLimits()); done <- p }()
	select {
	case p := <-done:
		if p != ProblemMalformed {
			t.Errorf("a FAT chain in a loop: %q", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a FAT chain in a loop hangs")
	}
	if _, p := Sniff(cfbFile("Something", fib, chain...), DefaultLimits()); p != ProblemFormat {
		t.Errorf("a compound file of no Office format: %q", p)
	}
	if _, p := Sniff(good[:600], DefaultLimits()); p != ProblemMalformed {
		t.Errorf("a compound file cut short: %q", p)
	}
}

func TestBareBIFF(t *testing.T) {
	// The OpenOffice.org "Microsoft Excel File Format" (2008) section 5.8: a BIFF4 BOF record (0x0409) of 6 bytes.
	b := []byte{0x09, 0x04, 0x06, 0x00, 0x00, 0x00, 0x10, 0x00, 0x00, 0x00, 0x0A, 0x00, 0x00, 0x00}
	if f, p := Sniff(b, DefaultLimits()); p != "" || f.Format != FormatXls || f.Filter != "MS Excel 4.0" {
		t.Errorf("a BIFF4 workbook: %+v %q", f, p)
	}
}

func TestFilesOfTheCases(t *testing.T) {
	for name, want := range map[string]Found{
		"SampleDoc.doc":                   {Format: FormatDoc, Kind: KindText, Filter: "MS Word 97"},
		"password_password_cryptoapi.doc": {Format: FormatDoc, Kind: KindText, Filter: "MS Word 97", Encrypted: true},
		"chinese-provinces.xls":           {Format: FormatXls, Kind: KindSheet, Filter: "MS Excel 97"},
		"password.xls":                    {Format: FormatXls, Kind: KindSheet, Filter: "MS Excel 97", Encrypted: true},
		"testWPSAttachment.xls":           {Format: FormatXls, Kind: KindSheet, Filter: "MS Excel 97"},
		"Password_Protected-hello.ppt":    {Format: FormatPpt, Kind: KindSlides, Filter: "MS PowerPoint 97", Encrypted: true},
		"basic_test_ppt_file.ppt":         {Format: FormatPpt, Kind: KindSlides, Filter: "MS PowerPoint 97"},
		"protected_agile.docx":            {Encrypted: true},
		"with_japanese.pptx":              {Format: FormatPptx, Kind: KindSlides, Filter: "Impress MS PowerPoint 2007 XML"},
	} {
		b, err := os.ReadFile(filepath.Join("..", "tests", "files", name))
		if err != nil {
			t.Fatal(err)
		}
		if f, p := Sniff(b, DefaultLimits()); p != "" || f != want {
			t.Errorf("%s: %+v %q, want %+v", name, f, p, want)
		}
	}
}

func TestCountPages(t *testing.T) {
	for pdf, want := range map[string]int{
		"%PDF-1.7\n1 0 obj <</Type/Pages/Kids[2 0 R 3 0 R]/Count 2>> 2 0 obj <</Type/Page/Parent 1 0 R>> 3 0 obj <</Type /Page /Parent 1 0 R>>": 2,
		"%PDF-1.7\n<</Type/PageLabel>> <</Type/Page>>": 1,
		"not a PDF /Type/Page":                         0,
	} {
		if got := CountPages([]byte(pdf)); got != want {
			t.Errorf("%q: %d pages, want %d", pdf, got, want)
		}
	}
}
