//go:build !ios && !android

package agentsvc

// Temporary until groups 2 to 6 land. Delete this file when they do.

import (
	"context"
	"kong/internal/agentproto"
)

type botAlertRecord struct{}

const chiefOfStaffInstructions = ""

func (s *Service) archiveInterruptedDecisionChats()                {}
func (s *Service) createChiefOfStaffRoutines(agentproto.Bot) error { return nil }
func (s *Service) cancelBotDecisions(string)                       {}
func (s *Service) dropBotAlerts(context.Context, string)           {}
func (s *Service) botAlertsAvailable() bool                        { return false }
