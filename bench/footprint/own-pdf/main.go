package main

import (
	"github.com/ZhijieGears/officeconvert/bench/adapt/own"
	"github.com/ZhijieGears/officeconvert/bench/footprint/measure"
)

func main() { measure.Run("转 PDF", own.PreparePdf, own.RunPdf) }
