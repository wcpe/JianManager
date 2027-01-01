package process

import "testing"

func TestNativeListCount(t *testing.T) {
	p := nativeProbe{make(chan nativeCount, 1)}
	for _, line := range []string{"<player> There are 0/10 players online:", "[2026-01-01 10:10:10:100 INFO] <chat> There are 0/10 players online:", "[2026-01-01 10:10:10:100 INFO] There are 2/1 players online:"} {
		p.observe([]byte(line))
	}
	if len(p.ch) != 0 {
		t.Fatal("untrusted count")
	}
	p.observe([]byte("[2026-01-01 10:10:10:100 INFO] There are 2/10 players online:\n"))
	select {
	case r := <-p.ch:
		if r.online != 2 || r.max != 10 {
			t.Fatal("incorrect count")
		}
	default:
		t.Fatal("missing reply")
	}
}
