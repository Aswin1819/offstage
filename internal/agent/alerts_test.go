package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTriage(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"content":[{"type":"text","text":"` + "```json\\n" + `[{\"name\":\"ElevenLabs balance\",\"since\":\"2026-12-17T09:42:00+05:30\",\"fix\":\"Top up the balance.\"}]\n` + "```" + `"}]}`))
	}))
	defer srv.Close()
	now := time.Date(2026, 12, 17, 10, 30, 0, 0, time.FixedZone("IST", 19800))
	alerts, err := Triage(context.Background(), Options{Model: "haiku", BaseURL: srv.URL}, "Workflows 9:42 AM ElevenLabs balance check failing", now)
	if err != nil || len(alerts) != 1 || alerts[0].Name != "ElevenLabs balance" || now.Sub(alerts[0].Since) != 48*time.Minute {
		t.Fatalf("alerts %+v err %v", alerts, err)
	}
	if got["model"] != "claude-haiku-5-5" || !strings.Contains(got["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string), "Now: 2026-12-17T10:30:00+05:30") {
		t.Fatalf("request %v", got)
	}
}
