package agent

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestShellRisky(t *testing.T) {
	for _, c := range []string{"rm -rf /tmp/x", "ls && rm a", "echo hi > out.txt", "echo hi >> ~/.bashrc", "cat a >/etc/x", "sudo pacman -Syu",
		"git push", "systemctl --user restart foo", "kill 12", "rbw get x", "chmod +x ~/.local/bin/a", "tee f", "x=$(rm a)", "sed -i s/a/b/ f", "tg-notify done hi"} {
		if !shellRisky(c) {
			t.Errorf("%q should wait for the human", c)
		}
	}
	for _, c := range []string{"wpctl set-volume @DEFAULT_AUDIO_SINK@ 40%", "nmcli radio wifi", "ls -la ~ 2>&1", "grep x f >/dev/null", "cat a > /dev/null 2>&1",
		"systemctl --user status foo", "git status", "hyprctl clients -j", "date", "df -h | sort"} {
		if shellRisky(c) {
			t.Errorf("%q should run at once", c)
		}
	}
}

func TestRunShell(t *testing.T) {
	out, err := runShell(context.Background(), "echo hi; echo err >&2", 5*time.Second)
	if err != nil || !strings.Contains(out, "hi") || !strings.Contains(out, "err") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if _, err := runShell(context.Background(), "sleep 5", 200*time.Millisecond); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("want a timeout, got %v", err)
	}
	if _, err := runShell(context.Background(), "exit 3", time.Second); err == nil {
		t.Fatal("want the exit status")
	}
}
