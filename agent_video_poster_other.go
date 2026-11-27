//go:build !darwin && !windows

package main

import "github.com/egoist/mygo/ui"

func loadAgentToolVideoPoster(string) ui.ImageSource { return nil }
