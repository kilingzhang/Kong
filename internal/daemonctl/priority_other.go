//go:build !windows

package daemonctl

// LiftToNormalPriority does nothing here: launchd starts the server as an
// interactive job (LaunchdJob.Plist), which has the priority of an app.
func LiftToNormalPriority() {}
