package agent

import (
	"os/exec"
	"sync"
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
