//go:build !ios && !android

package agentsvc

// Temporary until groups 4 (phone alerts) and 6 (decisions) land. Delete
// this file when they do.

import "context"

type botAlertRecord struct{}

func (s *Service) archiveInterruptedDecisionChats()      {}
func (s *Service) cancelBotDecisions(string)             {}
func (s *Service) dropBotAlerts(context.Context, string) {}
func (s *Service) botAlertsAvailable() bool              { return false }
