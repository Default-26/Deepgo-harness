//go:build !windows

package term

import (
	"strings"
	"testing"
	"time"
)

func TestTerminal(t *testing.T) {
	m := New()
	defer m.Shutdown()
	info, err := m.Create("s", "t1", "", t.TempDir(), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	frames := make(chan M, 1000)
	a, err := m.Attach("s", info.ID, func(v any) { frames <- v.(M) })
	if err != nil {
		t.Fatal(err)
	}
	defer a.Detach()
	a.Input(Command{Type: "resize", Sequence: 1, Cols: 100, Rows: 30})
	a.Input(Command{Type: "write", Sequence: 2, Data: "stty size; echo ma''rk; exit 3\n"})
	var out strings.Builder
	sequence, acked, exit := 0, 0, -1
	deadline := time.After(10 * time.Second)
	for exit < 0 || acked < 2 {
		select {
		case f := <-frames:
			switch f["type"] {
			case "snapshot":
				sequence = f["sequence"].(int)
			case "output":
				if f["sequence"].(int) != sequence+1 {
					t.Fatal("output gap")
				}
				sequence++
				out.WriteString(f["data"].(string))
			case "ack":
				acked = f["sequence"].(int)
			case "state":
				if info := f["info"].(Info); info.State == "exited" {
					exit = *info.ExitCode
				}
			}
		case <-deadline:
			t.Fatal("timed out", out.String())
		}
	}
	if exit != 3 || !strings.Contains(out.String(), "30 100") || !strings.Contains(out.String(), "mark") {
		t.Fatal(exit, out.String())
	}
	m.Close("s", info.ID)
	if len(m.List("s")) != 0 {
		t.Fatal("not closed")
	}
}

func TestComplete(t *testing.T) {
	whole := []byte("aس")
	if complete(whole) != len(whole) || complete(whole[:2]) != 1 {
		t.Fatal(complete(whole), complete(whole[:2]))
	}
}
