package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/voice"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile/statefiletest"
)

// A recording saved past a full disk (or cut by a power cut) leaves no
// part of itself in the app's data: before, a torn voice-N.opus stayed.
func TestVoiceCutShortLeavesNothing(t *testing.T) {
	c, _, _ := started(t)
	dir := t.TempDir()
	done := make(chan struct{})
	statefiletest.FailPast(t, 64, func() {
		c.app.Post(func() {
			defer close(done)
			c.app.DataDir = dir
			cv := c.find("zhangsan")
			c.open = cv.id
			c.app.Push(c.chatScreen(cv))
			c.rec = &recorder{cv: cv, s: &sdk.AudioStream{}, pcm: make([]int16, audio.Rate), done: make(chan struct{})}
			c.sendVoice()
		})
		<-done
	})
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("left in the app's data: %v", ents)
	}
}

type logLines chan string

func (l logLines) Write(p []byte) (int, error) {
	l <- string(p)
	return len(p), nil
}

// Playing a message logs its length and whether there is sound in it: the
// selftest's case fails on a message that plays silence.
func TestVoicePlaybackLog(t *testing.T) {
	c, _, _ := started(t)
	lines := make(logLines, 8)
	log.SetOutput(lines)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	take := make([]int16, 1500*audio.Rate/1000)
	var mic audio.Mic
	mic.Next(take)
	for _, tc := range []struct {
		pcm  []int16
		want string
	}{
		{take, "voice message: 1500 ms, peak "},
		{make([]int16, len(take)), "voice message: 1500 ms, silent (peak "},
	} {
		raw, err := voice.Encode(tc.pcm)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "voice-1.opus")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		c.app.Post(func() { c.playVoice(&message{voice: path}) })
		select {
		case l := <-lines:
			if !strings.Contains(l, tc.want) {
				t.Fatalf("logged %q, want %q", l, tc.want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("nothing logged, want %q", tc.want)
		}
	}
}

// A sent recording's bubble and Zhang San's reply give the same length: a
// short one 1 s, never 0:00; longer ones rounded down as before.
func TestVoiceLength(t *testing.T) {
	for _, tc := range []struct {
		ms           int
		bubble, said string
	}{
		{600, "[Voice 0:01]", "Got your voice message (1 s)"},
		{1500, "[Voice 0:01]", "Got your voice message (1 s)"},
		{2400, "[Voice 0:02]", "Got your voice message (2 s)"},
	} {
		t.Run(fmt.Sprintf("%dms", tc.ms), func(t *testing.T) {
			c, _, msgs := started(t)
			dir := t.TempDir()
			c.app.Post(func() {
				c.app.DataDir = dir
				cv := c.find("zhangsan")
				c.open = cv.id
				c.app.Push(c.chatScreen(cv))
				c.rec = &recorder{cv: cv, s: &sdk.AudioStream{}, pcm: make([]int16, tc.ms*audio.Rate/1000), done: make(chan struct{})}
				c.sendVoice()
			})
			end := time.After(10 * time.Second)
			var shown []string
			for !slices.Contains(shown, tc.bubble) || !slices.Contains(shown, tc.said) {
				select {
				case m := <-msgs:
					if m.Screen != nil && m.Screen.ID == "chat:zhangsan" {
						shown = shown[:0]
						for _, n := range m.Screen.Body {
							shown = append(shown, n.Title)
						}
					}
				case <-end:
					t.Fatalf("want %q and %q, the chat shows %q", tc.bubble, tc.said, shown)
				}
			}
		})
	}
}
