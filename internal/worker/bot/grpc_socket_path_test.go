package bot

import (
	"strings"
	"testing"
)

func TestGrpcSocketPathShardIsolation(t *testing.T) {
	a := grpcSocketPath(1000, 0, 1)
	b := grpcSocketPath(1000, 1, 1)
	if a == b {
		t.Fatalf("不同分片 socket 路径碰撞: %s", a)
	}
	c := grpcSocketPath(1000, 0, 2)
	if a == c {
		t.Fatalf("不同世代 socket 路径碰撞: %s", a)
	}
	if !strings.Contains(a, "jm-bw-1000-0-1.sock") {
		t.Fatalf("路径形态不符: %s", a)
	}
}
