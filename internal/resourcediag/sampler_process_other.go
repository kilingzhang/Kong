//go:build !darwin || ios

package resourcediag

func SampleProcess(_ int) Process { return Process{} }
