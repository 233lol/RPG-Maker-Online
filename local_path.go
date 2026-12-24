package main

import "rpgmaker-online/internal/localpath"

// Thin aliases kept for the existing call sites and tests.
var (
	normalizeLocalPathInput = localpath.NormalizeInput
	normalizeWindowsUNCPath = localpath.NormalizeWindowsUNCPath
	isSMBLocalPath          = localpath.IsSMBLocalPath
)
