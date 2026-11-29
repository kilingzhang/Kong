//go:build (!darwin || ios) && !windows

package resourcediag

func sampleTracked(_ map[int]string, _ map[int]Process) (SampleData, error) {
	return SampleData{Pressure: PressureUnknown}, errSamplerUnavailable
}

func WatchPressure(_ func()) (func(), error) {
	return nil, errSamplerUnavailable
}

func sampleOwned(_ samplingRequest) (SampleData, error) {
	return SampleData{Pressure: PressureUnknown}, errSamplerUnavailable
}

func ProcessIdentity(_ int) (Identity, error) { return Identity{}, errSamplerUnavailable }

func WatchPressureEvents(_ func(PressureEvent)) (func(), error) {
	return nil, errSamplerUnavailable
}
