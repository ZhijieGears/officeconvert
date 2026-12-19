package ops

import "github.com/ZhijieGears/officeconvert/gen"

// The values of the extensible enums FileProblem and Format in contract/openapi.yaml; ogen generates no constants for
// them, and a test checks these lists against the contract.
const (
	ProblemFormat       gen.FileProblem = "format"
	ProblemTooLarge     gen.FileProblem = "too_large"
	ProblemTooManyParts gen.FileProblem = "too_many_parts"
	ProblemRatio        gen.FileProblem = "ratio"
	ProblemDTD          gen.FileProblem = "dtd"
	ProblemMalformed    gen.FileProblem = "malformed"
	ProblemEncrypted    gen.FileProblem = "encrypted"
	ProblemUnreadable   gen.FileProblem = "unreadable"
	ProblemTooManyPages gen.FileProblem = "too_many_pages"
	ProblemTooSlow      gen.FileProblem = "too_slow"
	ProblemCrashed      gen.FileProblem = "crashed"
)

var Problems = []gen.FileProblem{
	ProblemFormat, ProblemTooLarge, ProblemTooManyParts, ProblemRatio, ProblemDTD, ProblemMalformed,
	ProblemEncrypted, ProblemUnreadable, ProblemTooManyPages, ProblemTooSlow, ProblemCrashed,
}

const (
	FormatDoc  gen.Format = "doc"
	FormatXls  gen.Format = "xls"
	FormatPpt  gen.Format = "ppt"
	FormatOdt  gen.Format = "odt"
	FormatOds  gen.Format = "ods"
	FormatOdp  gen.Format = "odp"
	FormatRtf  gen.Format = "rtf"
	FormatDocx gen.Format = "docx"
	FormatXlsx gen.Format = "xlsx"
	FormatPptx gen.Format = "pptx"
)

var Formats = []gen.Format{
	FormatDoc, FormatXls, FormatPpt, FormatOdt, FormatOds, FormatOdp, FormatRtf, FormatDocx, FormatXlsx, FormatPptx,
}

// Kind is what a document is to the converter: it decides the Office Open XML format it becomes (contract/openapi.yaml,
// toOoxml).
type Kind int

const (
	KindNone Kind = iota
	KindText
	KindSheet
	KindSlides
)
