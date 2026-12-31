package hostsys

import (
	"testing"
	"time"
)

func TestSettledDefaultAppWaitsForALateChange(t *testing.T) {
	reads := 0
	info, err := settledDefaultApp("md", func(ext string) (FileAssociationInfo, error) {
		reads++
		return FileAssociationInfo{Extension: ext, DefaultAppName: "Other", IsKongDefault: reads == 3}, nil
	}, time.Minute, time.Millisecond)
	if err != nil || !info.IsKongDefault || reads != 3 {
		t.Fatalf("info=%+v err=%v reads=%d, want Kong on the third reading", info, err, reads)
	}
}

func TestSettledDefaultAppReportsTheAppThatStayed(t *testing.T) {
	info, err := settledDefaultApp("md", func(ext string) (FileAssociationInfo, error) {
		return FileAssociationInfo{Extension: ext, DefaultAppName: "Other"}, nil
	}, 5*time.Millisecond, time.Millisecond)
	if err != nil || info.IsKongDefault || info.DefaultAppName != "Other" {
		t.Fatalf("info=%+v err=%v, want the other app and no error", info, err)
	}
}
