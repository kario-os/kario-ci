package ui

// Reading aloud (22-developer-api.md §4.16): the app in front has the
// system's speech service, the one the screen reader speaks with, read a
// text aloud: in the system language, at the reader's rate and voice, the
// sender's name first. The app never gets the audio device.
//
// speech.say (no permission; the app in front only) takes SpeechArgs,
// stops what the app had read before and answers a SpeechRes; when the
// reading ends the app gets a "speech" event: SpeechDone when all was
// read, SpeechStopped when it was cut short (Back on the page it was
// started from, the page or the app leaving the front, a call, another
// reading). Nothing is read during a call or while the phone rings
// (ErrSpeechInCall). speech.stop stops the app's reading without an
// event and answers {stopped} (false: nothing of the app's was read).
const (
	CapSpeechSay  = "speech.say"  // const-check: ok (audiod's method of the same name, svc.SpeechSay, is the Shell's)
	CapSpeechStop = "speech.stop" // const-check: ok (as svc.SpeechStop)

	// EventSpeech brings SpeechDone or SpeechStopped.
	EventSpeech = "speech"

	SpeechDone    = "done"
	SpeechStopped = "stopped"

	ErrSpeechEmpty  = "nothing to read aloud"
	ErrSpeechFront  = "reading aloud is for the app in front only"
	ErrSpeechInCall = "nothing is read aloud during a call"
)

// SpeechArgs: From, the sender ("" for none), is read before Text.
type SpeechArgs struct {
	From string `json:"from,omitempty"`
	Text string `json:"text"`
}

// SpeechRes: MS is about how long the reading takes, in milliseconds.
type SpeechRes struct {
	MS int64 `json:"ms"`
}
