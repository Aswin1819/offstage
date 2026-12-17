package agent

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const speakPrompt = `
You can talk out loud with speak. Use it when the human asks to hear something, for a briefing, or to read messages aloud: plain spoken sentences, no lists, symbols or links. Keep it short unless they asked for the full text.`

var speakTool = block{
	"name":        "speak",
	"description": "Say text out loud with a local voice on the human's speakers. It returns at once; a new call stops the last one.",
	"input_schema": block{
		"type":       "object",
		"properties": block{"text": block{"type": "string"}},
		"required":   []string{"text"},
	},
}

// voice is the speech that plays now, if any.
var voice struct {
	sync.Mutex
	cmd *exec.Cmd
}

// sayBin is the speech program; tests replace it.
var sayBin = "offstage-say"

// canSpeak reports whether the speech program is installed.
func canSpeak() bool {
	_, err := exec.LookPath(sayBin)
	return err == nil
}

// speak stops the speech that plays and starts text.
func speak(o Options, args map[string]any) ([]block, bool) {
	text, _ := args["text"].(string)
	logCall(o.Log, "speak", map[string]any{"chars": len(text)})
	StopSpeech()
	cmd := exec.Command(sayBin, text)
	if err := cmd.Start(); err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	voice.Lock()
	voice.cmd = cmd
	voice.Unlock()
	go cmd.Wait()
	return []block{{"type": "text", "text": "Speaking."}}, false
}

// StopSpeech stops the speech that plays, as the Stop button does.
func StopSpeech() {
	voice.Lock()
	defer voice.Unlock()
	if voice.cmd != nil && voice.cmd.Process != nil {
		voice.cmd.Process.Kill()
	}
	voice.cmd = nil
}

const confirmPrompt = `
Before you send anything to another person (a Teams or chat message, a mail, a post), call confirm with who gets it and the exact text, and send only after a clear yes. For Teams, use the Teams tab in Firefox.`

var confirmTool = block{
	"name":        "confirm",
	"description": "Ask the human a yes-or-no question out loud and in the bubble, and wait up to 45 s for their spoken or typed answer.",
	"input_schema": block{
		"type":       "object",
		"properties": block{"question": block{"type": "string", "description": "for a message: who gets it and the exact text, then: send it?"}},
		"required":   []string{"question"},
	},
}

// confirmWait is how long confirm waits for an answer.
var confirmWait = 45 * time.Second

// confirm asks the human and returns their answer. Without speech input it
// asks with the approval card.
func confirm(ctx context.Context, o Options, args map[string]any) ([]block, bool) {
	q, _ := args["question"].(string)
	logCall(o.Log, "confirm", args)
	if o.More == nil {
		if o.Ask != nil && o.Ask(q) {
			return []block{{"type": "text", "text": "The human said yes."}}, false
		}
		return []block{{"type": "text", "text": "The human said no. Do not send it."}}, false
	}
	o.Overlay.Say(q)
	if canSpeak() {
		speak(o, map[string]any{"text": q})
	}
	o.More() // drop what came before the question
	for end := time.Now().Add(confirmWait); time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return []block{{"type": "text", "text": ctx.Err().Error()}}, true
		case <-time.After(200 * time.Millisecond):
		}
		if said := o.More(); len(said) > 0 {
			return []block{{"type": "text", "text": "The human answered: " + strings.Join(said, " ") + "\nSend only if that is a clear yes."}}, false
		}
	}
	return []block{{"type": "text", "text": "No answer in 45 s. Do not send it."}}, false
}
