//go:build !darwin || ios

package resourcediag

func sampleTracked(_ map[int]string, _ map[int]Process) (SampleData, error) {
	return SampleData{Pressure: PressureUnknown}, errSamplerUnavailable
}

func WatchPressure(_ func()) (func(), error) {
	return nil, errSamplerUnavailable
}
