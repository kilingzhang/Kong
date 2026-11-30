package chat

import "strings"

// streamedReply keeps room for the most recent assistant item's deltas.
// Text already published to the UI or a cache stays immutable: Builder only
// writes beyond its previous length and Reset does not reuse the old buffer.
// A correction or an interleaved item starts from that item's current text.
type streamedReply struct {
	item *AgentRenderItem
	text strings.Builder
}

func (r *streamedReply) append(item *AgentRenderItem, delta string) {
	if delta == "" {
		return
	}
	if r.item != item || r.text.String() != item.Text {
		r.release()
		r.item = item
		r.text.Grow(len(item.Text) + len(delta))
		r.text.WriteString(item.Text)
	}
	r.text.WriteString(delta)
	item.Text = r.text.String()
}

func (r *streamedReply) release() {
	r.item = nil
	r.text.Reset()
}
