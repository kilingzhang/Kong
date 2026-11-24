package main

import "kong/internal/previewfmt"

func isJSONLPreviewExt(path string) bool    { return previewfmt.IsJSONLExt(path) }
func isNotebookPreviewExt(path string) bool { return previewfmt.IsNotebookExt(path) }
func isPatchPreviewExt(path string) bool    { return previewfmt.IsPatchExt(path) }
func isSQLitePreviewPath(path string) bool  { return previewfmt.IsSQLitePath(path) }
func isPlistPreviewPath(path string) bool   { return previewfmt.IsPlistPath(path) }
func isConfigPreviewExt(path string) bool   { return previewfmt.IsConfigExt(path) }
func isEnvPreviewPath(path string) bool     { return previewfmt.IsEnvPath(path) }
