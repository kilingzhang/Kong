package workflows

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/locales"
)

// Auto picks the Workflow for what the user writes (docs/specs/workflows.md
// 4.7): a model says which of those that count in the project fits, and why.
// The user sees both before the message goes, and can pick another.

// autoPick is what Auto makes of what stands in one message box.
type autoPick struct {
	reading
	at agentchat.FlowPlace
	// asked are the Workflows that the model was given, by their place.
	asked []agentchat.FlowPick
	// got is what it picked last, which stays while the user writes on.
	got agentchat.FlowPick
}

// auto is the offer to have the words of the message pick. There is none where
// no model can choose, or nothing to choose from.
func (ctl *Controller) auto(tx locales.Messages, at agentchat.FlowPlace) (agentchat.FlowOffer, bool) {
	if !ctl.flows().CanChoose(ctl.models(at.ServerID)) || len(ctl.offersAt(tx, at)) < 2 {
		return agentchat.FlowOffer{}, false
	}
	return agentchat.FlowOffer{Name: tx.FlowAuto(), About: tx.FlowAutoAbout()}, true
}

// FlowFit is the Workflow that Auto picks for the words in the message box of a
// pane.
func (ctl *Controller) FlowFit(c *ui.Context, tx locales.Messages, pane string, at agentchat.FlowPlace, text string) agentchat.FlowFit {
	a, now := ctl.autoAt(pane, at), ctl.now()
	a.write(text, now)
	ctl.pickFor(c, tx, a, now)
	if a.unread == a.text {
		a.sent = false // nobody chose: the user sees what stands in, and sends it again
	}
	fit := ctl.fitOf(tx, a)
	fit.Go = a.sent && fit.Known
	return fit
}

// FlowFitNow is the same for a message that is sent. The one that is not known
// yet is picked at once, and the message goes when it is.
func (ctl *Controller) FlowFitNow(tx locales.Messages, pane string, at agentchat.FlowPlace, text string) agentchat.FlowFit {
	a, now := ctl.autoAt(pane, at), ctl.now()
	a.write(text, now)
	fit := ctl.fitOf(tx, a)
	if !fit.Known {
		a.sent = true
		ctl.pickFor(nil, tx, a, now)
		if fit = ctl.fitOf(tx, a); !fit.Known {
			return fit
		}
	}
	a.sent = false
	return fit
}

func (ctl *Controller) autoAt(pane string, at agentchat.FlowPlace) *autoPick {
	a := ctl.autos[pane]
	if a == nil || a.at != at {
		if ctl.autos == nil {
			ctl.autos = map[string]*autoPick{}
		}
		a = &autoPick{at: at}
		ctl.autos[pane] = a
	}
	return a
}

// pickFor has a model pick for the words, once they stand still.
func (ctl *Controller) pickFor(c *ui.Context, tx locales.Messages, a *autoPick, now time.Time) {
	ctl.have(c, now, &a.reading, ctl.models(a.at.ServerID), func() agentproto.FlowChoose {
		in := agentproto.FlowChoose{For: agentproto.FlowChooseWorkflow}
		a.asked = a.asked[:0:0]
		for _, o := range ctl.offersAt(tx, a.at) {
			if o.Broken != "" {
				continue
			}
			a.asked = append(a.asked, o.FlowPick)
			steps := make([]string, len(o.Steps))
			for i, s := range o.Steps {
				steps[i] = s.Name
			}
			in.Options = append(in.Options, agentproto.FlowChoice{
				Key: strconv.Itoa(len(a.asked)), Name: o.Name, About: strings.TrimSpace(o.About + " (" + strings.Join(steps, " > ") + ")"),
			})
		}
		return in
	})
}

// fitOf is what is picked for the words of a now.
func (ctl *Controller) fitOf(tx locales.Messages, a *autoPick) agentchat.FlowFit {
	switch {
	case a.text == "" || a.unread == a.text:
		// Nothing to go by, as with a picture alone, or nobody could say.
		o, ok := ctl.pickOffer(tx, a.at, agentchat.FlowPick{})
		return agentchat.FlowFit{FlowOffer: o.FlowOffer, Known: ok}
	case a.read == a.text:
		if i, err := strconv.Atoi(a.key); err == nil && i > 0 && i <= len(a.asked) {
			a.got = a.asked[i-1]
		}
	}
	if a.got.ID == "" {
		return agentchat.FlowFit{}
	}
	o, ok := ctl.pickOffer(tx, a.at, a.got)
	if !ok || o.FlowPick != a.got {
		return agentchat.FlowFit{} // it was taken away meanwhile
	}
	return agentchat.FlowFit{FlowOffer: o.FlowOffer, Why: a.why, Known: a.read == a.text}
}
