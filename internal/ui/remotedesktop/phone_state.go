package remotedesktop

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/remoteview"
)

// rdPhonePanel is what lies over the computer's picture on the phone.
type rdPhonePanel uint8

const (
	rdPhoneNoPanel rdPhonePanel = iota
	// rdPhoneWindows holds pictures of the windows of the icon held on the bar.
	rdPhoneWindows
	rdPhoneMore
	rdPhoneTalk
	// rdPhoneKeyMenu is what a held key of the app offers.
	rdPhoneKeyMenu
)

// rdPhoneState is what the phone's own screen for a computer keeps.
type rdPhoneState struct {
	panel rdPhonePanel
	dock  []rdDockApp
	room  int // how many apps fit on the bar
	// appsFrom is the computer the bar's apps were asked from.
	appsFrom *kongrpc.Client
	hold     rdHoldState
	slide    remoteview.Slide // of a finger on the space bar
	talk     rdTalkState
	cover    rdCoverState
	field    rdFieldState
	keys     rdKeysState
	appKeys  rdAppKeysState

	// upright is set while the phone is held upright, where a whole computer
	// shows as two pictures.
	upright     bool
	lookKey     string
	lookView    ui.Rect
	lookPicking bool
	// lookAtAsking is until when the part at reading size goes to a question
	// open on the computer.
	lookAtAsking time.Time
	// askingSeen is the question that part went to.
	askingSeen uint32

	// screen is the computer's screen to show in place of its apps, or zero
	// for the main one.
	screen uint32
	pageAt ui.Handle // the page of the workspace the screen is in
	// homeLine is the room the system keeps at the bottom while no keyboard
	// is up.
	homeLine float32
	// keysRoom is what the picture will give to the app's keys once an app
	// shows.
	keysRoom float32
	// coveredBottom is how much of the picture Kong's own panels cover.
	coveredBottom float32
}

// rdPhonePicture is a small picture of one window or screen of the computer.
type rdPhonePicture struct {
	bmp *ui.Bitmap
	at  time.Time
	// asked is set while the computer makes a newer one.
	asked bool
}

// rdHoldState follows a finger that holds an icon on the bar and slides to a
// window.
type rdHoldState struct {
	pressed string // the icon under the finger
	at      time.Time
	open    string // the icon whose windows show
	picked  int    // the window under the finger, or -1
	// taken keeps the end of a hold from also counting as a tap.
	taken    bool
	items    []ui.Handle
	pictures map[rdPictureKey]*rdPhonePicture
	// noPicturesFrom is a computer that cannot make them.
	noPicturesFrom *kongrpc.Client
}

// rdPictureKey names a window, or a screen when window is zero.
type rdPictureKey struct {
	window  uint32
	display uint32
}
