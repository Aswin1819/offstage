package agent

import "testing"

func TestNoMarkdown(t *testing.T) {
	in := "Here is your brief:\n- **Teams:** Daliya mentioned you.\n## Gmail\n1. Two mails, see [inbox](https://mail.google.com).\nRun `ls`. 3 - 2 = 1"
	want := "Here is your brief:\nTeams: Daliya mentioned you.\nGmail\nTwo mails, see inbox.\nRun ls. 3 - 2 = 1"
	if got := noMarkdown(in); got != want {
		t.Fatalf("got %q", got)
	}
}
