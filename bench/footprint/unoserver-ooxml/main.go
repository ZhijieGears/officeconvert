package main

import (
	"github.com/ZhijieGears/officeconvert/bench/adapt/unoserver"
	"github.com/ZhijieGears/officeconvert/bench/footprint/measure"
)

func main() { measure.Run("转 OOXML", unoserver.PrepareOoxml, unoserver.RunOoxml) }
