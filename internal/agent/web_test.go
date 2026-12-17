package agent

import "testing"

func TestSystemdQuote(t *testing.T) {
	if got := systemdQuote(`echo "50%" $HOME \n`); got != `"echo \"50%%\" $$HOME \\n"` {
		t.Fatal(got)
	}
	if !jobName.MatchString("morning-news") || jobName.MatchString("../x") {
		t.Fatal("jobName")
	}
}
