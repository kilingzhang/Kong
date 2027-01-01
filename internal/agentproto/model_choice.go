package agentproto

import (
	"fmt"
	"slices"
	"strings"
)

// ServiceTierFast is the speed of fast mode, and ServiceTierDefault says
// outright that it is off.
const (
	ServiceTierFast    = "fast"
	ServiceTierDefault = "default"
)

// IsFastTier reports whether tier is fast mode.
func IsFastTier(tier string) bool {
	return strings.EqualFold(strings.TrimSpace(tier), ServiceTierFast)
}

// CheckModelChoice refuses a model, effort, or speed of an agent that the list
// of the computer it is to run on does not have, and names what is there. An
// agent that lists no models takes any name.
func CheckModelChoice(agent, computer, model, effort, tier string, models []ModelOption) error {
	if len(models) == 0 {
		return nil
	}
	opt, ok := FindModelOption(models, model)
	if !ok {
		return fmt.Errorf("%s on %s has no model %s; it has %s", agent, computer, model, modelNames(models))
	}
	if effort != "" && len(opt.SupportedEfforts) > 0 && !slices.Contains(opt.SupportedEfforts, effort) {
		return fmt.Errorf("%s on %s takes the efforts %s, not %s", opt.Model, computer, strings.Join(opt.SupportedEfforts, ", "), effort)
	}
	if IsFastTier(tier) && !opt.SupportsFast() {
		return fmt.Errorf("%s on %s has no fast speed", opt.Model, computer)
	}
	return nil
}

// modelNames names models for a refusal, cut so a long list stays readable.
func modelNames(models []ModelOption) string {
	const most = 20
	var names []string
	for _, o := range models {
		if len(names) == most {
			names = append(names, fmt.Sprintf("and %d more", len(models)-most))
			break
		}
		names = append(names, o.Model)
	}
	return strings.Join(names, ", ")
}
