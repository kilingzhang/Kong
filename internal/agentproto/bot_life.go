package agentproto

import "slices"

// How awake a bot is.
const (
	BotAwake  = "awake"
	BotTired  = "tired"
	BotSleepy = "sleepy"
	BotAsleep = "asleep"
)

// What agent.bots.rest has a bot do.
const (
	BotRestSleep = "sleep"
	BotRestWake  = "wake"
	BotRestFull  = "rest"
	BotRestHome  = "home" // come home from its trip
)

// BotRestInput has a bot sleep, wake up, rest until it is wide awake, or come
// home from a trip.
type BotRestInput struct {
	ID string `json:"id"`
	Do string `json:"do"`
}

// BotPatInput is a double tap on a bot's face. AtMs is when, 0 for now.
type BotPatInput struct {
	ID   string `json:"id"`
	AtMs int64  `json:"at_ms,omitempty"`
}

const (
	maxBotPats = 40   // older ones scroll out of reach long before this
	botPatGap  = 3000 // milliseconds; taps closer than this are one pat
)

// AddBotPat is pats with one more, and false when it is one of them already.
func AddBotPat(pats []int64, atMs int64) ([]int64, bool) {
	for _, p := range pats {
		if max(p-atMs, atMs-p) < botPatGap {
			return pats, false
		}
	}
	out := append(slices.Clone(pats), atMs)
	slices.Sort(out)
	return out[max(0, len(out)-maxBotPats):], true
}

// BotFeeling is a mood. Energy and Valence go from 0 to 10.
type BotFeeling struct {
	Mood    string `json:"mood"` // one of the words of bot_life
	Energy  int    `json:"energy"`
	Valence int    `json:"valence"`
	Why     string `json:"why,omitempty"`
}

// BotDiaryDay is a day in a bot's diary.
type BotDiaryDay struct {
	Day  string `json:"day"`            // YYYY-MM-DD
	File string `json:"file"`           // in the bot's folder
	Line string `json:"line,omitempty"` // its first words
}

// BotTrait is something a bot has grown into.
type BotTrait struct {
	Day  string `json:"day"`
	Text string `json:"text"`
}

// BotTripMoney is the made-up money a trip begins with.
const BotTripMoney = 1000

// BotTrip is a trip of a bot. File is its journal in the bot's folder, "" while
// it has none.
type BotTrip struct {
	Destination  string `json:"destination"`
	DepartedAtMs int64  `json:"departed_at_ms"`
	ReturnedAtMs int64  `json:"returned_at_ms,omitempty"` // 0 while it is away
	Days         int    `json:"days"`                     // lived there so far
	MoneyLeft    int    `json:"money_left,omitempty"`     // made up, of 1000
	Line         string `json:"line,omitempty"`           // what happened last
	File         string `json:"file,omitempty"`
}

// BotPhoto is a picture in a bot's album.
type BotPhoto struct {
	File string `json:"file"` // in the bot's folder
	AtMs int64  `json:"at_ms"`
}

// BotAlbumInput puts a photo of a bot into its album, or takes one out. The
// next pictures of it go by the ones in there.
type BotAlbumInput struct {
	ID   string `json:"id"`
	File string `json:"file"` // in the bot's folder
	Out  bool   `json:"out,omitempty"`
}

// BotLife is the inner life of a bot: the agent.bots.life result. A bot that
// is no companion only grows.
type BotLife struct {
	Companion bool          `json:"companion,omitempty"`
	Feeling   *BotFeeling   `json:"feeling,omitempty"`
	Awake     string        `json:"awake,omitempty"`     // one of the levels
	Tiredness int           `json:"tiredness,omitempty"` // 0 to 100
	Diary     []BotDiaryDay `json:"diary,omitempty"`     // newest first
	Traits    []BotTrait    `json:"traits,omitempty"`    // newest first
	Trip      *BotTrip      `json:"trip,omitempty"`      // the one it is on
	Trips     []BotTrip     `json:"trips,omitempty"`     // past ones, newest first
	Album     []BotPhoto    `json:"album,omitempty"`     // newest first
}
