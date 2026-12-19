// Package service holds what the Office-conversion base service needs from this Gear (./README.md, "基础服务").
package service

import _ "embed"

// Profile is service/registrymodifications.xcu: the LibreOffice profile settings every instance runs with.
//
//go:embed registrymodifications.xcu
var Profile []byte
