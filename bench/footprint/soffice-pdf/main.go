package main

import (
	"github.com/ZhijieGears/officeconvert/bench/adapt/soffice"
	"github.com/ZhijieGears/officeconvert/bench/footprint/measure"
)

func main() { measure.Run("转 PDF", soffice.PreparePdf, soffice.RunPdf) }
